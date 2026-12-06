package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeATV is an Android TV that speaks the pairing half of the Remote v2
// protocol. The real device answers every step itself and only the 6 digit
// code needs a human, so a fake server can drive the whole handshake.
type fakeATV struct {
	ln   net.Listener
	cert tls.Certificate

	codes  chan string // the code the device "shows on screen"
	secret chan []byte // the secret the client sent
	fail   chan error

	badStatus  bool // answer the first message with status 400
	wrongDigit bool // show a code whose check digit does not match
	replay     bool // answer every message with the same step, forever
}

func newFakeATV(t *testing.T) *fakeATV {
	t.Helper()
	cert := testCert(t, "fake-atv")
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeATV{
		ln:     ln,
		cert:   cert,
		codes:  make(chan string, 1),
		secret: make(chan []byte, 1),
		fail:   make(chan error, 4),
	}
	t.Cleanup(func() { _ = ln.Close() })
	go f.serve()
	return f
}

func (f *fakeATV) addr() string { return f.ln.Addr().String() }

func (f *fakeATV) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(c.(*tls.Conn))
	}
}

func (f *fakeATV) handle(c *tls.Conn) {
	defer c.Close()
	if err := c.Handshake(); err != nil {
		f.fail <- err
		return
	}
	peer := c.ConnectionState().PeerCertificates
	if len(peer) == 0 {
		f.fail <- errFakeNoClientCert
		return
	}
	r := bufio.NewReader(c)
	for {
		msg, err := atvRecv(r)
		if err != nil {
			return
		}
		reply, done := f.answer(msg, peer[0])
		if reply != nil {
			if err := atvSend(c, reply); err != nil {
				return
			}
		}
		if done {
			return
		}
	}
}

// answer replies to one OuterMessage the way a real device does.
func (f *fakeATV) answer(msg []byte, client *x509.Certificate) (reply []byte, done bool) {
	if f.badStatus {
		return atvOuter(400, nil), true
	}
	if f.replay {
		return atvOuter(200, pbBytes(11, pbString(1, "FakeATV"))), false
	}
	switch {
	case pbHas(msg, 10): // pairing_request
		return atvOuter(200, pbBytes(11, pbString(1, "FakeATV"))), false
	case pbHas(msg, 20): // options
		enc := pbInt(1, 3)                  // hexadecimal
		enc = append(enc, pbInt(2, 6)...)   // six symbols
		opts := pbBytes(1, enc)             // input_encodings
		opts = append(opts, pbInt(3, 1)...) // preferred_role input
		return atvOuter(200, pbBytes(20, opts)), false
	case pbHas(msg, 30): // configuration
		// The device now shows the code: the check byte of the hash, then
		// the nonce, in hex.
		nonce := []byte{0xAB, 0xCD}
		sum := atvPairingHash(client.PublicKey.(*rsa.PublicKey), f.serverKey(), nonce)
		check := sum[0]
		if f.wrongDigit {
			check ^= 0xFF
		}
		f.codes <- hex.EncodeToString([]byte{check}) + hex.EncodeToString(nonce)
		return atvOuter(200, pbBytes(31, nil)), false
	case pbHas(msg, 40): // secret
		body, _, _ := pbField(msg, 40)
		got, _, _ := pbField(body, 1)
		f.secret <- got
		return atvOuter(200, pbBytes(41, pbBytes(1, got))), true
	}
	return atvOuter(400, nil), true
}

func (f *fakeATV) serverKey() *rsa.PublicKey {
	leaf, err := x509.ParseCertificate(f.cert.Certificate[0])
	if err != nil {
		panic(err)
	}
	return leaf.PublicKey.(*rsa.PublicKey)
}

var errFakeNoClientCert = errFake("fake atv: client sent no certificate")

type errFake string

func (e errFake) Error() string { return string(e) }

// testCert builds a throwaway self signed RSA certificate for the fake device.
func testCert(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1000),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestATVPairingSucceeds(t *testing.T) {
	dev := newFakeATV(t)
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	p, err := atvStartPairing(ctx, dev.addr(), cert, "LibreEcho")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer p.Close()

	var code string
	select {
	case code = <-dev.codes:
	case <-time.After(5 * time.Second):
		t.Fatal("the device never showed a code")
	}
	if len(code) != 6 {
		t.Fatalf("code %q: want 6 hex characters", code)
	}
	if err := p.finish(code); err != nil {
		t.Fatalf("finish: %v", err)
	}

	select {
	case got := <-dev.secret:
		if len(got) != sha256.Size {
			t.Fatalf("secret is %d bytes, want %d", len(got), sha256.Size)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device never got the secret")
	}
}

// A code whose check digit does not match means the person read it wrong or
// a stranger is answering: the client must refuse before sending anything,
// because the secret itself proves we saw the screen.
func TestATVPairingRefusesCodeWithWrongCheckDigit(t *testing.T) {
	dev := newFakeATV(t)
	dev.wrongDigit = true
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	p, err := atvStartPairing(ctx, dev.addr(), cert, "LibreEcho")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer p.Close()

	code := <-dev.codes
	err = p.finish(code)
	if err == nil {
		t.Fatal("finish accepted a code with a wrong check digit")
	}
	if !strings.Contains(err.Error(), "código") {
		t.Fatalf("error %q should name the code", err)
	}
	select {
	case got := <-dev.secret:
		t.Fatalf("the client sent a secret anyway: %x", got)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestATVPairingRejectsMalformedCode(t *testing.T) {
	dev := newFakeATV(t)
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := atvStartPairing(ctx, dev.addr(), cert, "LibreEcho")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer p.Close()
	<-dev.codes

	for _, bad := range []string{"", "12345", "1234567", "zzzzzz"} {
		if err := p.finish(bad); err == nil {
			t.Fatalf("finish accepted the code %q", bad)
		}
	}
}

// The device answers a rejected pairing with a status other than 200; the
// client must report that instead of waiting forever.
func TestATVPairingReportsDeviceError(t *testing.T) {
	dev := newFakeATV(t)
	dev.badStatus = true
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := atvStartPairing(ctx, dev.addr(), cert, "LibreEcho"); err == nil {
		t.Fatal("start ignored the device's error status")
	}
}

// Pairing binds to the keypair, so the files must be reused across restarts
// and must not be readable by anyone else.
func TestATVCertificateIsCreatedOnceAndKeptPrivate(t *testing.T) {
	dir := t.TempDir()
	first, err := atvLoadCert(dir, "LibreEcho")
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := atvLoadCert(dir, "LibreEcho")
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if string(first.Certificate[0]) != string(second.Certificate[0]) {
		t.Fatal("the second call replaced the certificate; pairing would be lost")
	}
	for _, name := range []string{"atv-cert.pem", "atv-key.pem"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s is mode %o, want 600", name, info.Mode().Perm())
		}
	}
	leaf, err := x509.ParseCertificate(first.Certificate[0])
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if leaf.Subject.CommonName != "LibreEcho" {
		t.Fatalf("common name %q: the device shows this name while pairing", leaf.Subject.CommonName)
	}
}

// Half a credential is not a credential. Overwriting the surviving half
// would throw away a pairing the TV still remembers, and the only cure is
// pairing again in front of the screen, so this has to be loud.
func TestATVCertificateRefusesToRegenerateOverHalfOfOne(t *testing.T) {
	for _, keep := range []string{"atv-cert.pem", "atv-key.pem"} {
		dir := t.TempDir()
		if _, err := atvLoadCert(dir, "LibreEcho"); err != nil {
			t.Fatalf("first: %v", err)
		}
		gone := "atv-key.pem"
		if keep == "atv-key.pem" {
			gone = "atv-cert.pem"
		}
		before, err := os.ReadFile(filepath.Join(dir, keep))
		if err != nil {
			t.Fatalf("read %s: %v", keep, err)
		}
		if err := os.Remove(filepath.Join(dir, gone)); err != nil {
			t.Fatalf("remove: %v", err)
		}

		if _, err := atvLoadCert(dir, "LibreEcho"); err == nil {
			t.Fatalf("with only %s present, loading silently made a new keypair", keep)
		}
		after, err := os.ReadFile(filepath.Join(dir, keep))
		if err != nil {
			t.Fatalf("reread %s: %v", keep, err)
		}
		if string(before) != string(after) {
			t.Fatalf("%s was overwritten; the pairing stored on the TV is gone", keep)
		}
	}
}
