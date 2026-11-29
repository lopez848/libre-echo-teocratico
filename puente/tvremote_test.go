package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tvsWithFakeRemote points svc.TVs at a fake Android TV that speaks the
// Remote v2 protocol instead of ADB.
func tvsWithFakeRemote(t *testing.T, f *fakeATVSession, name string) *TVs {
	t.Helper()
	old := svc.TVs
	tvs := &TVs{
		KeyDir: t.TempDir(),
		items:  []TV{{Name: name, Host: f.addr(), Transport: "remote"}},
	}
	svc.TVs = tvs
	t.Cleanup(func() {
		tvs.closeAll()
		svc.TVs = old
	})
	return tvs
}

func TestTVLoadsTransportFromConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tvs.json")
	body := `[{"name":"Sala","host":"192.168.1.247"},
	          {"name":"Habitacion","host":"192.168.1.233","transport":"remote",
	           "links":{"jw":"https://example.test/jw"}}]`
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	tvs, err := loadTVs(file)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	all := tvs.all()
	if len(all) != 2 {
		t.Fatalf("loaded %d TVs", len(all))
	}
	if all[0].usesRemote() {
		t.Error("a TV with no transport must stay on ADB, which is what every TV used before")
	}
	if !all[1].usesRemote() {
		t.Error("transport remote was not honored")
	}
	if got, _ := all[1].appLink("jw"); got != "https://example.test/jw" {
		t.Errorf("configured link = %q", got)
	}
}

func TestTVControlRemoteSendsKey(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	got := tvControl("tecla", "", "", "arriba", "", 0)
	if got != "Listo." {
		t.Fatalf("answer = %q", got)
	}
	select {
	case body := <-dev.keys:
		_, code, _ := pbField(body, 1)
		if code != 19 {
			t.Fatalf("key code %d, want 19 (dpad up)", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the TV never got the key")
	}
}

func TestTVControlRemoteVolumeRepeatsSteps(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	if got := tvControl("volumen", "", "", "", "subir", 3); got != "Listo." {
		t.Fatalf("answer = %q", got)
	}
	for i := 0; i < 3; i++ {
		select {
		case body := <-dev.keys:
			_, code, _ := pbField(body, 1)
			if code != 24 {
				t.Fatalf("key %d of 3 was code %d, want 24 (volume up)", i+1, code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of 3 volume steps arrived", i)
		}
	}
}

func TestTVControlRemoteOpensAppByLink(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	got := tvControl("abrir", "", "youtube", "", "", 0)
	if !strings.Contains(got, "Abriendo youtube en el TV de Habitacion") {
		t.Fatalf("answer = %q", got)
	}
	select {
	case link := <-dev.links:
		if !strings.Contains(link, "youtube.com") {
			t.Fatalf("link = %q", link)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the TV never got the link")
	}
}

// An app with no known link must be said out loud, not turned into a
// pretended success or a confusing failure.
func TestTVControlRemoteSaysWhenItHasNoLinkForTheApp(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	got := tvControl("abrir", "", "una app que no existe", "", "", 0)
	if !strings.Contains(strings.ToLower(got), "enlace") {
		t.Fatalf("answer = %q: it should say it lacks the link", got)
	}
	select {
	case link := <-dev.links:
		t.Fatalf("it sent a link anyway: %q", link)
	case <-time.After(300 * time.Millisecond):
	}
}

// This protocol cannot stop an app: it hands the device a link and the
// device decides. Saying so is the honest answer.
func TestTVControlRemoteCannotCloseApps(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	got := tvControl("cerrar", "", "youtube", "", "", 0)
	if strings.Contains(got, "Cerrando") {
		t.Fatalf("answer = %q: closing is impossible over this protocol", got)
	}
	if !strings.Contains(strings.ToLower(got), "no puedo") {
		t.Fatalf("answer = %q: it should say it cannot", got)
	}
}

func TestTVControlRemoteUnreachable(t *testing.T) {
	old := svc.TVs
	tvs := &TVs{
		KeyDir: t.TempDir(),
		// Port 1 is never listening, so this is a TV that does not answer.
		items: []TV{{Name: "Habitacion", Host: "127.0.0.1:1", Transport: "remote"}},
	}
	svc.TVs = tvs
	t.Cleanup(func() {
		tvs.closeAll()
		svc.TVs = old
	})

	got := tvControl("tecla", "", "", "arriba", "", 0)
	if !strings.Contains(got, "No alcanzo el TV de Habitacion") {
		t.Fatalf("answer = %q", got)
	}
}

// The session handshake costs several round trips, so a second command must
// reuse the open one instead of pairing up a new conversation.
func TestTVRemoteSessionIsReused(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	for i := 0; i < 3; i++ {
		if got := tvControl("tecla", "", "", "ok", "", 0); got != "Listo." {
			t.Fatalf("command %d answered %q", i+1, got)
		}
		<-dev.keys
	}
	if n := dev.opened.Load(); n != 1 {
		t.Fatalf("the bridge opened %d sessions for 3 commands, want 1", n)
	}
}

// A session the TV dropped must be replaced, not reported as a failure: a
// Chromecast that slept closes the socket without saying anything.
func TestTVRemoteSessionIsRemadeAfterTheTVDropsIt(t *testing.T) {
	dev := newFakeATVSession(t)
	tvs := tvsWithFakeRemote(t, dev, "Habitacion")

	if got := tvControl("tecla", "", "", "ok", "", 0); got != "Listo." {
		t.Fatalf("first command answered %q", got)
	}
	<-dev.keys

	// The TV goes to sleep: it drops the connection the bridge is holding.
	tvs.mu.Lock()
	kept := tvs.sessions[tvs.items[0].remoteAddr()]
	tvs.mu.Unlock()
	if kept == nil {
		t.Fatal("no session was kept")
	}
	kept.Close()

	if got := tvControl("tecla", "", "", "ok", "", 0); got != "Listo." {
		t.Fatalf("second command answered %q after the TV dropped the session", got)
	}
	select {
	case <-dev.keys:
	case <-time.After(5 * time.Second):
		t.Fatal("the key never arrived on the new session")
	}
	if n := dev.opened.Load(); n != 2 {
		t.Fatalf("opened %d sessions, want 2", n)
	}
}

// The config is the owner's file, so a link for an app must win over the
// built in table.
func TestTVRemoteConfiguredLinkWins(t *testing.T) {
	tv := TV{Name: "Habitacion", Transport: "remote", Links: map[string]string{
		"youtube": "https://example.test/mine",
	}}
	got, ok := tv.appLink("YouTube")
	if !ok || got != "https://example.test/mine" {
		t.Fatalf("link = %q %v", got, ok)
	}
}

func TestTVRemoteConfigMarshalsRoundTrip(t *testing.T) {
	in := []TV{{Name: "Habitacion", Host: "192.168.1.233", Transport: "remote"}}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out []TV
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out[0].usesRemote() {
		t.Fatalf("transport lost in %s", raw)
	}
}

// The owner's standing rule: the speaker never uses voseo. These are the
// answers this transport can give, so none of them may slip into it.
func TestTVControlRemoteAnswersWithoutVoseo(t *testing.T) {
	dev := newFakeATVSession(t)
	tvsWithFakeRemote(t, dev, "Habitacion")

	answers := []string{
		tvControl("abrir", "", "youtube", "", "", 0),
		tvControl("abrir", "", "una app desconocida", "", "", 0),
		tvControl("cerrar", "", "youtube", "", "", 0),
		tvControl("tecla", "", "", "arriba", "", 0),
		tvControl("tecla", "", "", "no existe", "", 0),
		tvControl("volumen", "", "", "", "subir", 2),
		tvControl("volumen", "", "", "", "girar", 0),
		tvControl("bailar", "", "", "", "", 0),
	}
	voseo := []string{
		"abrí", "cerrá", "pausá", "movete", "subí", "bajá", "prendé",
		"apagá", "poné", "mirá", "tenés", "podés", "decime", "probá",
	}
	for _, answer := range answers {
		low := strings.ToLower(answer)
		for _, bad := range voseo {
			if strings.Contains(low, bad) {
				t.Errorf("the answer %q uses voseo (%q)", answer, bad)
			}
		}
	}
}

func TestATVWaitForCodeReadsTheFileWhenItAppears(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code")
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = os.WriteFile(path, []byte("  a1b2c3\n"), 0o600)
	}()
	got, err := atvWaitForCode(path, 5*time.Second)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got != "a1b2c3" {
		t.Fatalf("code = %q", got)
	}
}

func TestATVWaitForCodeGivesUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "never")
	start := time.Now()
	if _, err := atvWaitForCode(path, 600*time.Millisecond); err == nil {
		t.Fatal("waiting for a code that never comes must end")
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Fatalf("waited %v", waited)
	}
}

// A half written file must not be read as a code: the writer may still be
// typing it.
func TestATVWaitForCodeIgnoresAnIncompleteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code")
	if err := os.WriteFile(path, []byte("a1b"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.WriteFile(path, []byte("a1b2c3"), 0o600)
	}()
	got, err := atvWaitForCode(path, 5*time.Second)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got != "a1b2c3" {
		t.Fatalf("code = %q", got)
	}
}

// A code left behind by an earlier attempt is not an answer: the TV shows a
// new code every session, so the old one can only fail, and failing on a
// code the owner never typed is impossible to understand.
func TestATVWaitForCodeIgnoresACodeWrittenBeforeItStarted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code")
	if err := os.WriteFile(path, []byte("a1b2c3"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if got, err := atvWaitForCode(path, 600*time.Millisecond); err == nil {
		t.Fatalf("it took the stale code %q", got)
	}
}

func TestATVWaitForCodeTakesTheCodeWrittenAfterItStarted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code")
	if err := os.WriteFile(path, []byte("999999"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.WriteFile(path, []byte("a1b2c3"), 0o600)
	}()
	got, err := atvWaitForCode(path, 5*time.Second)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got != "a1b2c3" {
		t.Fatalf("code = %q", got)
	}
}

// The message has to name a flag that exists, or following it wastes the
// owner's time at the one moment they are standing in front of the TV.
func TestTVPairErrorNamesTheRealFlag(t *testing.T) {
	err := runTVPair("192.168.1.233", "", "")
	if err == nil {
		t.Fatal("pairing with no key directory should fail")
	}
	if !strings.Contains(err.Error(), "-tv-keys") {
		t.Fatalf("error %q does not name the -tv-keys flag", err)
	}
}
