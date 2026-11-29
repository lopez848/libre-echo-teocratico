package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeATVSession is the command half of an Android TV: unlike the pairing
// port, this one talks first and keeps talking, so the client has to listen
// the whole time instead of only after sending something.
type fakeATVSession struct {
	ln net.Listener

	keys  chan []byte // key_inject bodies received
	links chan string // app links received
	pongs chan uint64 // ping responses received

	opened     atomic.Int32 // sessions this device accepted
	features   uint64       // what this device claims to support
	skipStart  bool         // never say the session is ready
	dropOnPing bool         // hang up instead of being answered
	noPing     bool         // go silent after the handshake, like a TV off Wi-Fi
}

func newFakeATVSession(t *testing.T) *fakeATVSession {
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
	f := &fakeATVSession{
		ln:       ln,
		keys:     make(chan []byte, 8),
		links:    make(chan string, 8),
		pongs:    make(chan uint64, 8),
		features: atvFeaturePing | atvFeatureKey | atvFeaturePower | atvFeatureVolume | atvFeatureAppLink,
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c.(*tls.Conn))
		}
	}()
	return f
}

func (f *fakeATVSession) addr() string { return f.ln.Addr().String() }

func (f *fakeATVSession) handle(c *tls.Conn) {
	defer c.Close()
	f.opened.Add(1)
	if err := c.Handshake(); err != nil {
		return
	}
	// The device opens the conversation with its own configuration.
	info := pbString(1, "Chromecast")
	info = append(info, pbString(2, "Google")...)
	info = append(info, pbString(6, "1.2.3")...)
	cfg := pbInt(1, f.features)
	cfg = append(cfg, pbBytes(2, info)...)
	if err := atvSend(c, pbBytes(1, cfg)); err != nil {
		return
	}

	r := bufio.NewReader(c)
	for {
		msg, err := atvRecv(r)
		if err != nil {
			return
		}
		switch {
		case pbHas(msg, 1): // our remote_configure: ask it to go active
			if err := atvSend(c, pbBytes(2, pbInt(1, f.features))); err != nil {
				return
			}
		case pbHas(msg, 2): // our remote_set_active: the session is ready
			if f.skipStart {
				continue
			}
			if err := atvSend(c, pbBytes(40, pbInt(1, 1))); err != nil {
				return
			}
			// A real device pings and drops a client that stays quiet.
			if f.noPing {
				continue
			}
			if err := atvSend(c, pbBytes(8, append(pbInt(1, 77), pbInt(2, 1)...))); err != nil {
				return
			}
			if f.dropOnPing {
				return
			}
		case pbHas(msg, 9): // ping response
			body, _, _ := pbField(msg, 9)
			_, val, _ := pbField(body, 1)
			f.pongs <- val
		case pbHas(msg, 10): // key inject
			body, _, _ := pbField(msg, 10)
			f.keys <- body
		case pbHas(msg, 90): // app link
			body, _, _ := pbField(msg, 90)
			link, _, _ := pbField(body, 1)
			f.links <- string(link)
		}
	}
}

func dialFakeSession(t *testing.T, f *fakeATVSession) *atvSession {
	t.Helper()
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := atvConnect(ctx, f.addr(), cert)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestATVSessionCompletesHandshake(t *testing.T) {
	dev := newFakeATVSession(t)
	s := dialFakeSession(t, dev)
	if got := s.model(); got != "Chromecast" {
		t.Fatalf("model %q, want Chromecast", got)
	}
}

// A device that is not answered stops answering: the ping has to be replied
// to with the same number, by the session itself, with nobody asking.
func TestATVSessionAnswersPingByItself(t *testing.T) {
	dev := newFakeATVSession(t)
	dialFakeSession(t, dev)
	select {
	case val := <-dev.pongs:
		if val != 77 {
			t.Fatalf("answered the ping with %d, want 77", val)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session never answered the ping")
	}
}

func TestATVSessionSendsKey(t *testing.T) {
	dev := newFakeATVSession(t)
	s := dialFakeSession(t, dev)
	if err := s.sendKey("KEYCODE_DPAD_UP"); err != nil {
		t.Fatalf("sendKey: %v", err)
	}
	select {
	case body := <-dev.keys:
		_, code, ok := pbField(body, 1)
		if !ok || code != 19 {
			t.Fatalf("key code %d (found %v), want 19", code, ok)
		}
		_, dir, ok := pbField(body, 2)
		if !ok || dir != atvDirectionShort {
			t.Fatalf("direction %d, want %d: a key with no direction does nothing", dir, atvDirectionShort)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device never got the key")
	}
}

func TestATVSessionRejectsUnknownKey(t *testing.T) {
	dev := newFakeATVSession(t)
	s := dialFakeSession(t, dev)
	if err := s.sendKey("KEYCODE_NOT_A_KEY"); err == nil {
		t.Fatal("sendKey accepted a key the protocol has no number for")
	}
}

func TestATVSessionLaunchesAppByLink(t *testing.T) {
	dev := newFakeATVSession(t)
	s := dialFakeSession(t, dev)
	if err := s.launch("https://www.youtube.com"); err != nil {
		t.Fatalf("launch: %v", err)
	}
	select {
	case got := <-dev.links:
		if got != "https://www.youtube.com" {
			t.Fatalf("link %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device never got the link")
	}
}

// Features are the intersection of both sides. A device that cannot open
// links must be told so in words, not left to swallow the command.
func TestATVSessionHonorsFeaturesTheDeviceLacks(t *testing.T) {
	dev := newFakeATVSession(t)
	dev.features = atvFeaturePing | atvFeatureKey
	s := dialFakeSession(t, dev)
	err := s.launch("https://www.youtube.com")
	if err == nil {
		t.Fatal("launch pretended to work on a device that does not support app links")
	}
	if !strings.Contains(err.Error(), "abrir") {
		t.Fatalf("error %q should say what it cannot do", err)
	}
	select {
	case got := <-dev.links:
		t.Fatalf("the link was sent anyway: %q", got)
	case <-time.After(300 * time.Millisecond):
	}
}

// A TV that went to sleep drops the socket without saying anything, so a
// command afterwards must fail instead of looking like it worked.
func TestATVSessionFailsAfterTheDeviceHangsUp(t *testing.T) {
	dev := newFakeATVSession(t)
	dev.dropOnPing = true
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := atvConnect(ctx, dev.addr(), cert)
	if err != nil {
		// Hanging up during the handshake is also a correct failure.
		return
	}
	defer s.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := s.sendKey("KEYCODE_HOME"); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("commands kept succeeding after the device hung up")
}

// A device that never reports the session as started must not leave the
// bridge waiting forever.
func TestATVSessionTimesOutWhenNeverReady(t *testing.T) {
	dev := newFakeATVSession(t)
	dev.skipStart = true
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := atvConnect(ctx, dev.addr(), cert); err == nil {
		t.Fatal("connect reported a session that never started")
	}
	if waited := time.Since(start); waited > 8*time.Second {
		t.Fatalf("waited %v for a device that never answers", waited)
	}
}

// Every Spanish key name the TV tools accept must have a number here, or
// that key would work over ADB and fail on the Chromecast.
func TestATVKeyCodesCoverEverySpokenKey(t *testing.T) {
	for spoken, name := range tvKeys {
		if _, ok := atvKeyCodes[name]; !ok {
			t.Errorf("the key %q (%s) has no number for the remote protocol", spoken, name)
		}
	}
	for _, name := range []string{"KEYCODE_VOLUME_UP", "KEYCODE_VOLUME_DOWN", "KEYCODE_VOLUME_MUTE"} {
		if _, ok := atvKeyCodes[name]; !ok {
			t.Errorf("%s has no number, so volume would not work", name)
		}
	}
}

// A TV that loses Wi-Fi sends no FIN and no reset: the socket stays open for
// hours while writes land in the kernel buffer and look like success. The
// device pings every 5 seconds, so silence is the only way to notice, and a
// session that goes quiet must die instead of answering "Listo." forever.
func TestATVSessionDiesWhenTheTVGoesSilent(t *testing.T) {
	dev := newFakeATVSession(t)
	dev.noPing = true
	old := atvSilence
	atvSilence = 500 * time.Millisecond
	t.Cleanup(func() { atvSilence = old })

	s := dialFakeSession(t, dev)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !s.alive() {
			if err := s.sendKey("KEYCODE_HOME"); err == nil {
				t.Fatal("a dead session still accepted a command")
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the session stayed alive after the TV went silent")
}

// A device that keeps replaying the same handshake step must not keep the
// pairing process running forever: -tv-pair promises to pair and exit.
func TestATVPairingStopsWhenTheContextEnds(t *testing.T) {
	dev := newFakeATV(t)
	dev.replay = true
	cert, err := atvLoadCert(t.TempDir(), "LibreEcho")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := atvStartPairing(ctx, dev.addr(), cert, "LibreEcho")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("pairing returned success against a device that only replays")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("pairing never gave up on a device that only replays")
	}
}
