package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// A fake device in a test agrees with whatever this client assumes, so none of
// the other tests can prove the protocol was read correctly. This one talks to
// a real Android TV and is skipped unless ATV_LIVE_HOST and ATV_LIVE_KEYS name
// one that is already paired.
//
//	ATV_LIVE_HOST=192.168.1.233 ATV_LIVE_KEYS=/path/to/keys go test -run TestATVLive -v
//
// Set ATV_LIVE_KEY to also press one key (for example KEYCODE_HOME) and
// ATV_LIVE_LINK to open one app link, which is the only way to see the device
// obey from across the room.
func TestATVLiveSession(t *testing.T) {
	host := os.Getenv("ATV_LIVE_HOST")
	keys := os.Getenv("ATV_LIVE_KEYS")
	if host == "" || keys == "" {
		t.Skip("no real TV: set ATV_LIVE_HOST and ATV_LIVE_KEYS")
	}
	cert, err := atvLoadCert(keys, atvClientName)
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	s, err := atvConnect(ctx, atvAddr(host, atvRemotePort), cert)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer s.Close()
	t.Logf("model=%q features=%b", s.model(), s.agreed())

	if key := os.Getenv("ATV_LIVE_KEY"); key != "" {
		if err := s.sendKey(key); err != nil {
			t.Fatalf("sendKey %s: %v", key, err)
		}
		t.Logf("sent %s", key)
	}
	if link := os.Getenv("ATV_LIVE_LINK"); link != "" {
		if err := s.launch(link); err != nil {
			t.Fatalf("launch %s: %v", link, err)
		}
		t.Logf("sent %s", link)
	}
	// The device pings every 5 seconds; staying alive past one ping proves the
	// session is a real conversation and not a socket nobody is reading.
	time.Sleep(7 * time.Second)
	if !s.alive() {
		t.Fatal("the session died while idle")
	}
}
