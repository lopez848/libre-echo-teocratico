package main

// The command half of the Android TV Remote protocol, port 6466.
//
// Unlike ADB, this is not request and response: the device opens the
// conversation, asks for configuration, says when it is ready, and then pings
// for the rest of the session. A client that does not answer those pings gets
// dropped, so a session owns a goroutine that listens the whole time, and
// commands are written onto that same live connection.

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Features both sides declare. They are a bit set, and what the session may
// actually do is the intersection: a device that does not claim app links
// silently ignores one, so asking is the only way to tell the owner why
// nothing happened.
const (
	atvFeaturePing    = 1 << 0
	atvFeatureKey     = 1 << 1
	atvFeatureIME     = 1 << 2
	atvFeatureVoice   = 1 << 3
	atvFeaturePower   = 1 << 5
	atvFeatureVolume  = 1 << 6
	atvFeatureAppLink = 1 << 9

	// atvWant is what the bridge asks for. The on screen keyboard and the
	// voice channel are left out: the Echo has its own microphone, and the
	// keyboard feature makes some devices show "use the keyboard on your
	// phone" on the TV.
	atvWant = atvFeaturePing | atvFeatureKey | atvFeaturePower | atvFeatureVolume | atvFeatureAppLink
)

// atvDirectionShort is a plain press. A key sent without a direction is
// accepted and does nothing, which is the worst possible outcome.
const atvDirectionShort = 3

// atvSilence is how long a session tolerates hearing nothing.
//
// A TV that loses Wi-Fi sends no reset: the socket stays open for hours and
// writes keep landing in the kernel buffer, so every command would be
// answered "Listo." while nothing happens on the TV. The device pings every
// 5 seconds when idle, so silence is the only sign it is gone; the reference
// client gives up after 16 seconds, three missed pings, which is also when
// the device itself drops a client that stops answering. A var, because the
// tests shorten it.
var atvSilence = 16 * time.Second

// atvKeyCodes maps Android key names to the numbers this protocol uses. ADB
// takes the names, so tvKeys keeps the Spanish names in one place and this
// map only translates the result.
var atvKeyCodes = map[string]uint64{
	"KEYCODE_HOME":             3,
	"KEYCODE_BACK":             4,
	"KEYCODE_DPAD_UP":          19,
	"KEYCODE_DPAD_DOWN":        20,
	"KEYCODE_DPAD_LEFT":        21,
	"KEYCODE_DPAD_RIGHT":       22,
	"KEYCODE_DPAD_CENTER":      23,
	"KEYCODE_VOLUME_UP":        24,
	"KEYCODE_VOLUME_DOWN":      25,
	"KEYCODE_POWER":            26,
	"KEYCODE_MENU":             82,
	"KEYCODE_SEARCH":           84,
	"KEYCODE_MEDIA_PLAY_PAUSE": 85,
	"KEYCODE_MEDIA_STOP":       86,
	"KEYCODE_MEDIA_NEXT":       87,
	"KEYCODE_MEDIA_PREVIOUS":   88,
	"KEYCODE_MUTE":             91,
	"KEYCODE_MEDIA_PLAY":       126,
	"KEYCODE_MEDIA_PAUSE":      127,
	"KEYCODE_VOLUME_MUTE":      164,
	"KEYCODE_TV_POWER":         177,
	"KEYCODE_TV_INPUT":         178,
	"KEYCODE_SLEEP":            223,
	"KEYCODE_WAKEUP":           224,
}

// atvSession is a live command session with one Android TV.
type atvSession struct {
	conn *tls.Conn
	r    *bufio.Reader

	ready    chan struct{} // closed once the device reports the session started
	done     chan struct{} // closed once the reader stops
	stopOnce sync.Once

	write sync.Mutex // one command at a time on the socket

	mu        sync.Mutex
	features  uint64
	devModel  string
	devVendor string
	cause     error
}

// atvConnect opens a session and returns once the device says it is ready.
func atvConnect(ctx context.Context, host string, cert tls.Certificate) (*atvSession, error) {
	conn, err := atvDial(ctx, host, atvRemotePort, cert)
	if err != nil {
		return nil, err
	}
	// The dial deadline must not outlive the handshake: this connection then
	// stays idle for minutes at a time waiting for pings.
	_ = conn.SetDeadline(time.Time{})

	s := &atvSession{
		conn:  conn,
		r:     bufio.NewReader(conn),
		ready: make(chan struct{}),
		done:  make(chan struct{}),
	}
	go s.listen()

	select {
	case <-s.ready:
		return s, nil
	case <-s.done:
		return nil, s.failure()
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	case <-time.After(atvStepTimeout):
		s.Close()
		return nil, errors.New("atv: el aparato no abrió la sesión de mandos")
	}
}

// listen answers the device for as long as the connection lives.
func (s *atvSession) listen() {
	defer s.stop(nil)
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(atvSilence))
		msg, err := atvRecv(s.r)
		if err != nil {
			s.stop(err)
			return
		}
		if err := s.handle(msg); err != nil {
			s.stop(err)
			return
		}
	}
}

// handle answers one message from the device.
func (s *atvSession) handle(msg []byte) error {
	switch {
	case pbHas(msg, 1): // remote_configure
		body, _, _ := pbField(msg, 1)
		_, theirs, _ := pbField(body, 1)
		info, _, _ := pbField(body, 2)
		model, _, _ := pbField(info, 1)
		vendor, _, _ := pbField(info, 2)

		s.mu.Lock()
		s.features = atvWant & theirs
		s.devModel = string(model)
		s.devVendor = string(vendor)
		agreed := s.features
		s.mu.Unlock()

		// Our own description. The device shows nothing of this; it is the
		// shape the protocol expects, taken from the reference client.
		ours := pbInt(3, 1)
		ours = append(ours, pbString(4, "1")...)
		ours = append(ours, pbString(5, atvServiceName)...)
		ours = append(ours, pbString(6, "1.0.0")...)
		reply := pbInt(1, agreed)
		reply = append(reply, pbBytes(2, ours)...)
		return s.send(pbBytes(1, reply))

	case pbHas(msg, 2): // remote_set_active
		return s.send(pbBytes(2, pbInt(1, s.agreed())))

	case pbHas(msg, 40): // remote_start: ready for commands
		s.markReady()
		return nil

	case pbHas(msg, 8): // remote_ping_request: answer with the same number
		body, _, _ := pbField(msg, 8)
		_, val, _ := pbField(body, 1)
		return s.send(pbBytes(9, pbInt(1, val)))

	case pbHas(msg, 3): // remote_error
		logf("atv %s: el aparato reportó un error", s.model())
		return nil
	}
	return nil
}

// sendKey presses one Android key by name.
func (s *atvSession) sendKey(name string) error {
	code, ok := atvKeyCodes[name]
	if !ok {
		return fmt.Errorf("atv: no tengo número para la tecla %s", name)
	}
	if !s.can(atvFeatureKey) {
		return errors.New("este aparato no acepta teclas por el control remoto")
	}
	body := pbInt(1, code)
	body = append(body, pbInt(2, atvDirectionShort)...)
	return s.send(pbBytes(10, body))
}

// launch opens whatever app handles the link.
//
// This protocol has no way to list or stop packages: it hands the device a
// link and the device decides. So an app is named by its deep link, not by
// its package.
func (s *atvSession) launch(link string) error {
	if link == "" {
		return errors.New("atv: enlace vacío")
	}
	if !s.can(atvFeatureAppLink) {
		return errors.New("este aparato no me deja abrir apps por enlace")
	}
	return s.send(pbBytes(90, pbString(1, link)))
}

// send writes one message, or reports that the session is gone.
func (s *atvSession) send(msg []byte) error {
	select {
	case <-s.done:
		return s.failure()
	default:
	}
	s.write.Lock()
	defer s.write.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(atvStepTimeout))
	if err := atvSend(s.conn, msg); err != nil {
		s.stop(err)
		return err
	}
	return nil
}

// Close ends the session.
func (s *atvSession) Close() { s.stop(nil) }

// alive reports whether the session can still take commands.
func (s *atvSession) alive() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

func (s *atvSession) stop(err error) {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		if s.cause == nil {
			s.cause = err
		}
		s.mu.Unlock()
		_ = s.conn.Close()
		close(s.done)
	})
}

func (s *atvSession) markReady() {
	select {
	case <-s.ready:
	default:
		close(s.ready)
	}
}

// failure explains why the session ended.
func (s *atvSession) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cause != nil {
		return s.cause
	}
	return errors.New("atv: el aparato cerró la sesión")
}

func (s *atvSession) agreed() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.features
}

func (s *atvSession) can(feature uint64) bool { return s.agreed()&feature != 0 }

func (s *atvSession) model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devModel
}
