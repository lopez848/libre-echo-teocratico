package main

// Driving a TV over the Android TV Remote protocol instead of ADB.
//
// What changes for the owner: keys, volume and power work the same, but an
// app is opened by its link, because this protocol never learns what is
// installed. Listing and stopping apps do not exist here, and the spoken
// answers say so rather than failing quietly.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// atvAppLinks are the links known to open an app on Android TV.
//
// Deliberately short: a link that does not resolve sends the TV to the store
// instead of the app, so only the canonical addresses these two apps publish
// are built in. Anything else belongs in the TV's own "links" in the config,
// where it can be checked against the real device once.
var atvAppLinks = map[string]string{
	"youtube": "https://www.youtube.com",
	"netflix": "https://www.netflix.com",
}

// appLink resolves a spoken app name to a link, the owner's configuration
// first.
func (tv TV) appLink(app string) (string, bool) {
	q := fold(app)
	if link, ok := tv.Links[q]; ok && link != "" {
		return link, true
	}
	link, ok := atvAppLinks[q]
	return link, ok
}

// remoteAddr is the TV's address on the Remote protocol's command port.
func (tv TV) remoteAddr() string { return atvAddr(tv.Host, atvRemotePort) }

// session returns the live session for this TV, opening one when there is
// none or the TV dropped the last one.
func (t *TVs) session(tv TV) (*atvSession, error) {
	if t.KeyDir == "" {
		return nil, errors.New("tv: no key directory")
	}
	addr := tv.remoteAddr()

	t.mu.Lock()
	kept := t.sessions[addr]
	t.mu.Unlock()
	if kept != nil && kept.alive() {
		return kept, nil
	}

	cert, err := atvLoadCert(t.KeyDir, atvClientName)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	s, err := atvConnect(ctx, addr, cert)
	if err != nil {
		return nil, err
	}

	t.mu.Lock()
	if t.sessions == nil {
		t.sessions = map[string]*atvSession{}
	}
	if old := t.sessions[addr]; old != nil && old != s {
		old.Close()
	}
	t.sessions[addr] = s
	t.mu.Unlock()
	return s, nil
}

// atvClientName is the name the TV shows while pairing and remembers
// afterwards.
const atvClientName = "LibreEcho"

// remoteKey presses one key n times, holding the TV's lock so the presses
// keep their order.
func (t *TVs) remoteKey(tv TV, name string, times int) error {
	if times < 1 {
		times = 1
	}
	lock := t.tvLock(tv.remoteAddr())
	lock.Lock()
	defer lock.Unlock()

	s, err := t.session(tv)
	if err != nil {
		return err
	}
	for i := 0; i < times; i++ {
		if err := s.sendKey(name); err != nil {
			return err
		}
	}
	return nil
}

// remoteLaunch asks the TV to open a link.
func (t *TVs) remoteLaunch(tv TV, link string) error {
	lock := t.tvLock(tv.remoteAddr())
	lock.Lock()
	defer lock.Unlock()

	s, err := t.session(tv)
	if err != nil {
		return err
	}
	return s.launch(link)
}

// tvControlRemote answers the spoken command for a TV on this protocol.
func tvControlRemote(tv TV, action, app, key, volume string, steps int) string {
	switch fold(action) {
	case "abrir":
		link, ok := tv.appLink(app)
		if !ok {
			return "No tengo el enlace de " + app + " para el TV de " + tv.Name +
				". Dime cuál es y lo guardo."
		}
		if err := svc.TVs.remoteLaunch(tv, link); err != nil {
			return spokenRemote(err, tv.Name)
		}
		return "Abriendo " + app + " en el TV de " + tv.Name + "."

	case "cerrar":
		// The protocol hands the device a link and the device decides; it
		// never learns what is running, so there is nothing to stop.
		return "En el TV de " + tv.Name + " no puedo cerrar apps, solo abrirlas. " +
			"Prueba con el botón de inicio."

	case "tecla":
		code, ok := tvKeys[fold(key)]
		if !ok {
			return "No sé enviar esa tecla."
		}
		if err := svc.TVs.remoteKey(tv, code, 1); err != nil {
			return spokenRemote(err, tv.Name)
		}
		return "Listo."

	case "volumen":
		var code string
		switch fold(volume) {
		case "subir":
			code = "KEYCODE_VOLUME_UP"
		case "bajar":
			code = "KEYCODE_VOLUME_DOWN"
		case "silenciar":
			code, steps = "KEYCODE_VOLUME_MUTE", 1
		default:
			return "No sé hacer ese movimiento de volumen."
		}
		if err := svc.TVs.remoteKey(tv, code, steps); err != nil {
			return spokenRemote(err, tv.Name)
		}
		return "Listo."

	default:
		return "Todavía no sé hacer eso con el TV."
	}
}

// spokenRemote explains a failure on this transport. Not being paired is its
// own answer: nothing works until someone reads the code off the screen, and
// the owner cannot guess that from "no alcanzo el TV".
func spokenRemote(err error, name string) string {
	logf("tv %s (remoto): %v", name, err)
	switch {
	case strings.Contains(err.Error(), "no key directory"):
		return "Todavía no tengo la clave para hablar con los TV."
	case strings.Contains(err.Error(), "no acepta") ||
		strings.Contains(err.Error(), "no me deja"):
		return "El TV de " + name + " " + strings.TrimPrefix(err.Error(), "este aparato ") + "."
	default:
		return "No alcanzo el TV de " + name + "."
	}
}

// atvWaitForCode watches a file for the code the TV is showing.
//
// Pairing needs a person in front of the screen, and the session has to stay
// open while they read it. A file is how that person answers when the bridge
// is driven over ADB instead of a terminal: whoever reads the screen writes
// the six characters there and this returns them.
func atvWaitForCode(path string, timeout time.Duration) (string, error) {
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		// Only a code written after this call counts. The TV shows a new one
		// every session, so a code an earlier attempt left behind can only
		// fail, and failing on a code nobody typed is impossible to explain.
		if info, err := os.Stat(path); err == nil && info.ModTime().After(start) {
			if raw, err := os.ReadFile(path); err == nil {
				if code := strings.TrimSpace(string(raw)); len(code) == atvCodeLength {
					return code, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("nadie escribió el código en %s", path)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// runTVPair pairs with one TV and exits. It is the only step of this feature
// that needs a person: the device shows a code and will not talk to anyone
// who cannot repeat it.
func runTVPair(host, keyDir, codeFile string) error {
	if keyDir == "" {
		return errors.New("falta el directorio de claves (-tv-keys)")
	}
	cert, err := atvLoadCert(keyDir, atvClientName)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	p, err := atvStartPairing(ctx, host, cert, atvClientName)
	if err != nil {
		return err
	}
	defer p.Close()

	fmt.Fprintf(os.Stderr, "El TV %s muestra un código de %d caracteres.\n", host, atvCodeLength)
	var code string
	if codeFile != "" {
		fmt.Fprintf(os.Stderr, "Escríbelo en %s.\n", codeFile)
		code, err = atvWaitForCode(codeFile, 5*time.Minute)
	} else {
		fmt.Fprint(os.Stderr, "Escríbelo aquí y pulsa enter: ")
		code, err = bufio.NewReader(os.Stdin).ReadString('\n')
		code = strings.TrimSpace(code)
	}
	if err != nil {
		return err
	}
	if err := p.finish(code); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Emparejado con %s. La clave quedó en %s y vale para siempre.\n", host, keyDir)
	return nil
}
