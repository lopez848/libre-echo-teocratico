package main

// Android TV Remote protocol v2, the door the Chromecast leaves open.
//
// A Chromecast with Google TV on Android 14 refuses network ADB however the
// developer options are set: port 5555 never listens. The same device does
// answer on 6467 (pairing) and 6466 (commands) with the protocol its own
// phone app uses, and that path needs no developer options at all.
//
// Both ports speak length delimited protobuf over TLS where each side holds
// a self signed certificate. Nothing verifies a name or a CA: the pairing
// secret is what proves both sides saw the same code on the screen, and
// afterwards the device remembers our certificate. So the keypair below is
// the credential, and losing it means pairing again in front of the TV.
//
// Protocol reference: polo.proto and remotemessage.proto from
// android.googlesource.com/platform/external/google-tv-pairing-protocol and
// github.com/tronikos/androidtvremote2.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	atvPairPort        = 6467 // pairing: the device shows a code
	atvRemotePort      = 6466 // commands, once paired
	atvProtocolVersion = 2
	atvStatusOK        = 200

	// atvServiceName is the service the device pairs us with. The name is a
	// convention of this protocol, not a free label.
	atvServiceName = "atvremote"

	// atvStepTimeout bounds one step of a handshake. Every step is answered
	// by the device itself, so this never waits on a person; reading the code
	// off the screen happens between two calls, not inside one.
	atvStepTimeout = 10 * time.Second

	// atvMaxMessage caps one protobuf message. The real ones are tiny, and a
	// corrupt length must not make the bridge allocate whatever it says.
	atvMaxMessage = 1 << 20
)

// atvEncodingHex and atvRoleInput are the pairing options we ask for: a six
// character hexadecimal code that the device displays and we type back.
const (
	atvEncodingHex   = 3
	atvCodeLength    = 6
	atvRoleInput     = 1
	atvEncodingField = 1
)

var errATVShortMessage = errors.New("atv: truncated protobuf message")

//
// Protobuf, on top of the encoder riva.go already uses for TTS.
//
// pbVarint, pbString and pbInt live there. Only two things were missing: a
// length delimited field holding raw bytes or a nested message, and a reader,
// since the TTS path only ever had to pull one known field out of a reply.
//

// pbBytes encodes a length delimited field: raw bytes, or a nested message.
// An empty message still has to be written, because the other side reads
// presence, not content.
func pbBytes(field int, b []byte) []byte {
	out := pbVarint(uint64(field<<3 | 2))
	out = append(out, pbVarint(uint64(len(b)))...)
	return append(out, b...)
}

// pbReadVarint reads one varint and returns the rest of the buffer.
func pbReadVarint(b []byte) (uint64, []byte, error) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return v, b[i+1:], nil
		}
	}
	return 0, nil, errATVShortMessage
}

// pbField finds the first occurrence of field in msg. num carries a number
// field's value, data a length delimited field's bytes.
func pbField(msg []byte, field int) (data []byte, num uint64, found bool) {
	b := msg
	for len(b) > 0 {
		key, rest, err := pbReadVarint(b)
		if err != nil {
			return nil, 0, false
		}
		b = rest
		got, wire := int(key>>3), byte(key&7)
		switch wire {
		case 0:
			v, rest, err := pbReadVarint(b)
			if err != nil {
				return nil, 0, false
			}
			b = rest
			if got == field {
				return nil, v, true
			}
		case 2:
			n, rest, err := pbReadVarint(b)
			if err != nil || n > uint64(len(rest)) {
				return nil, 0, false
			}
			if got == field {
				return rest[:n], 0, true
			}
			b = rest[n:]
		case 5:
			if len(b) < 4 {
				return nil, 0, false
			}
			b = b[4:]
		case 1:
			if len(b) < 8 {
				return nil, 0, false
			}
			b = b[8:]
		default:
			return nil, 0, false
		}
	}
	return nil, 0, false
}

// pbHas reports whether msg carries field at all.
func pbHas(msg []byte, field int) bool {
	_, _, found := pbField(msg, field)
	return found
}

// atvSend writes one message with its varint length in front.
func atvSend(w io.Writer, msg []byte) error {
	buf := append(pbVarint(uint64(len(msg))), msg...)
	_, err := w.Write(buf)
	return err
}

// atvRecv reads one length delimited message.
func atvRecv(r *bufio.Reader) ([]byte, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, err
	}
	if n > atvMaxMessage {
		return nil, fmt.Errorf("atv: message of %d bytes is too large", n)
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, err
	}
	return msg, nil
}

// atvOuter wraps a body in the envelope both ports expect: the protocol
// version and a status, then the one field that carries the payload.
func atvOuter(status int, body []byte) []byte {
	msg := pbInt(1, atvProtocolVersion)
	msg = append(msg, pbInt(2, uint64(status))...)
	return append(msg, body...)
}

// atvStatus reads the envelope's status; anything but 200 is a fault the
// device is reporting, and continuing the handshake would hang.
func atvStatus(msg []byte) error {
	_, status, found := pbField(msg, 2)
	if !found {
		return errors.New("atv: respuesta sin estado")
	}
	if status != atvStatusOK {
		return fmt.Errorf("atv: el aparato respondió con el estado %d", status)
	}
	return nil
}

//
// The bridge's own certificate.
//

// atvLoadCert returns the bridge's client certificate, creating it in dir the
// first time. Pairing binds to this keypair: the device stores its public key
// and accepts it afterwards, so these two files are the credential and are
// kept private and reused forever.
func atvLoadCert(dir, name string) (tls.Certificate, error) {
	certFile := filepath.Join(dir, "atv-cert.pem")
	keyFile := filepath.Join(dir, "atv-key.pem")
	_, errCert := os.Stat(certFile)
	_, errKey := os.Stat(keyFile)
	if errCert == nil && errKey == nil {
		return tls.LoadX509KeyPair(certFile, keyFile)
	}
	if errCert != nil && !errors.Is(errCert, os.ErrNotExist) {
		return tls.Certificate{}, errCert
	}
	if errKey != nil && !errors.Is(errKey, os.ErrNotExist) {
		return tls.Certificate{}, errKey
	}
	// Half a credential is not one, and making a new keypair here would
	// overwrite the half that survived. The TV remembers the old public key
	// and would refuse the new one, so this has to be said out loud: the
	// only cure is deleting both and pairing again in front of the screen.
	if errCert == nil || errKey == nil {
		missing, kept := keyFile, certFile
		if errCert != nil {
			missing, kept = certFile, keyFile
		}
		return tls.Certificate{}, fmt.Errorf(
			"atv: falta %s pero %s sigue ahí; el emparejamiento guardado en el TV "+
				"no sirve sin los dos. Borra los dos archivos y vuelve a emparejar",
			missing, kept)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1000),
		Subject:               pkix.Name{CommonName: name},
		DNSNames:              []string{name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	if err := atvWritePrivate(certFile, certPEM); err != nil {
		return tls.Certificate{}, err
	}
	if err := atvWritePrivate(keyFile, keyPEM); err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

// atvWritePrivate writes a credential file readable only by its owner.
func atvWritePrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// atvAddr puts the protocol's port on a bare address, and leaves an address
// that already names a port alone.
func atvAddr(host string, port int) string {
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// atvDial opens the TLS connection both ports use.
//
// InsecureSkipVerify is deliberate and is not a weakened check: the device
// signs its own certificate and there is no authority that could vouch for
// it. What authenticates the device is the pairing secret, which can only be
// computed by someone who read the code off its screen, plus the fact that
// the device stores our public key and refuses any other.
func atvDial(ctx context.Context, host string, port int, cert tls.Certificate) (*tls.Conn, error) {
	d := &net.Dialer{Timeout: atvStepTimeout}
	conn, err := tls.DialWithDialer(d, "tcp", atvAddr(host, port), &tls.Config{
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
	})
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	return conn, nil
}

// atvKeys returns the RSA public keys of both sides, which the pairing hash
// is built from.
func atvKeys(conn *tls.Conn, cert tls.Certificate) (client, server *rsa.PublicKey, err error) {
	if len(cert.Certificate) == 0 {
		return nil, nil, errors.New("atv: sin certificado de cliente")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	ck, ok := leaf.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, nil, errors.New("atv: el certificado del puente no es RSA")
	}
	peers := conn.ConnectionState().PeerCertificates
	if len(peers) == 0 {
		return nil, nil, errors.New("atv: el aparato no presentó certificado")
	}
	sk, ok := peers[0].PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, nil, errors.New("atv: el certificado del aparato no es RSA")
	}
	return ck, sk, nil
}

// atvPairingHash is the secret of the pairing phase: the two public keys and
// the nonce the device showed. Both sides compute it, so matching it proves
// the code was read from that screen.
func atvPairingHash(client, server *rsa.PublicKey, nonce []byte) []byte {
	h := sha256.New()
	h.Write(client.N.Bytes())
	h.Write(big.NewInt(int64(client.E)).Bytes())
	h.Write(server.N.Bytes())
	h.Write(big.NewInt(int64(server.E)).Bytes())
	h.Write(nonce)
	return h.Sum(nil)
}

//
// Pairing.
//

// atvPairing is an open pairing session. It exists between the moment the
// device puts the code on the screen and the moment a person types it back,
// so it is two calls: atvStartPairing then finish.
type atvPairing struct {
	conn      *tls.Conn
	r         *bufio.Reader
	ctx       context.Context
	clientKey *rsa.PublicKey
	serverKey *rsa.PublicKey
}

// atvPairOptions is the encoding we offer and then confirm: six hexadecimal
// characters, with this side as the one that types them in.
func atvPairEncoding() []byte {
	enc := pbInt(1, atvEncodingHex)
	return append(enc, pbInt(2, atvCodeLength)...)
}

// atvStartPairing runs the handshake up to the point where the device shows
// the code. clientName is what the device displays as the name asking to pair.
func atvStartPairing(ctx context.Context, host string, cert tls.Certificate, clientName string) (*atvPairing, error) {
	conn, err := atvDial(ctx, host, atvPairPort, cert)
	if err != nil {
		return nil, err
	}
	clientKey, serverKey, err := atvKeys(conn, cert)
	if err != nil {
		conn.Close()
		return nil, err
	}
	p := &atvPairing{conn: conn, r: bufio.NewReader(conn), ctx: ctx,
		clientKey: clientKey, serverKey: serverKey}

	req := pbString(1, atvServiceName)
	req = append(req, pbString(2, clientName)...)
	if err := p.send(atvOuter(atvStatusOK, pbBytes(10, req))); err != nil {
		conn.Close()
		return nil, err
	}

	for {
		// A device that keeps replaying one step would loop here forever,
		// and -tv-pair promises to pair and exit.
		if err := ctx.Err(); err != nil {
			conn.Close()
			return nil, err
		}
		msg, err := p.recv()
		if err != nil {
			conn.Close()
			return nil, err
		}
		if err := atvStatus(msg); err != nil {
			conn.Close()
			return nil, err
		}
		switch {
		case pbHas(msg, 11): // pairing_request_ack: offer the encoding
			opts := pbBytes(1, atvPairEncoding())          // input_encodings
			opts = append(opts, pbInt(3, atvRoleInput)...) // preferred_role
			err = p.send(atvOuter(atvStatusOK, pbBytes(20, opts)))
		case pbHas(msg, 20): // options: confirm the configuration
			cfg := pbBytes(1, atvPairEncoding())         // encoding
			cfg = append(cfg, pbInt(2, atvRoleInput)...) // client_role
			err = p.send(atvOuter(atvStatusOK, pbBytes(30, cfg)))
		case pbHas(msg, 31): // configuration_ack: the code is on the screen
			return p, nil
		default:
			conn.Close()
			return nil, errors.New("atv: paso inesperado durante el emparejamiento")
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
	}
}

// finish types the code back. The code is the first byte of the hash in hex
// followed by the nonce, so the hash can be checked here: a code that does
// not match is refused without sending anything, because the secret itself
// is the proof that we saw the screen.
func (p *atvPairing) finish(code string) error {
	code = strings.TrimSpace(code)
	if len(code) != atvCodeLength {
		return fmt.Errorf("el código debe tener %d caracteres", atvCodeLength)
	}
	raw, err := hex.DecodeString(code)
	if err != nil {
		return errors.New("el código debe ser hexadecimal, como lo muestra la pantalla")
	}
	sum := atvPairingHash(p.clientKey, p.serverKey, raw[1:])
	if sum[0] != raw[0] {
		return errors.New("el código no coincide con el de la pantalla")
	}
	if err := p.send(atvOuter(atvStatusOK, pbBytes(40, pbBytes(1, sum)))); err != nil {
		return err
	}
	msg, err := p.recv()
	if err != nil {
		return err
	}
	if err := atvStatus(msg); err != nil {
		return err
	}
	if !pbHas(msg, 41) {
		return errors.New("atv: el aparato no confirmó el emparejamiento")
	}
	return nil
}

// Close ends the pairing session.
func (p *atvPairing) Close() error { return p.conn.Close() }

func (p *atvPairing) send(msg []byte) error {
	_ = p.conn.SetWriteDeadline(p.stepDeadline())
	return atvSend(p.conn, msg)
}

func (p *atvPairing) recv() ([]byte, error) {
	_ = p.conn.SetReadDeadline(p.stepDeadline())
	return atvRecv(p.r)
}

// stepDeadline bounds one step, never past the caller's own deadline.
func (p *atvPairing) stepDeadline() time.Time {
	step := time.Now().Add(atvStepTimeout)
	if p.ctx != nil {
		if d, ok := p.ctx.Deadline(); ok && d.Before(step) {
			return d
		}
	}
	return step
}
