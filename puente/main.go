// Command puente is an OpenAI-compatible proxy for LibreEcho agentd.
// It adds Spanish tool calling (timers, alarms, volume, radio...) on top of
// an upstream chat model and executes actions through the device web API.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "time/tzdata"

	"golang.org/x/text/unicode/norm"
)

const systemPrompt = `Eres Mia, la asistente de voz de un parlante en casa; hablas en femenino (por ejemplo "estoy lista"). Respondes siempre en español latino neutro, natural y breve (una o dos frases cortas), sin markdown, listas, enlaces ni emojis, porque tu respuesta se lee en voz alta. Cuando te falte un dato para actuar, pregúntalo en una sola frase corta y escríbela con el signo de apertura al principio y el de cierre al final, porque el parlante abre el micrófono al oír una pregunta.
Cuando el usuario pida una acción del equipo (temporizador, alarma, recordatorio, volumen, parar, radio, música, no molestar, sonidos para dormir), llama a la herramienta correspondiente; no describas la acción en texto. Para recordatorios relativos ("en 20 minutos") usa set_timer con la etiqueta. Si piden canciones o música de jw.org o de una de sus secciones (Música internacional, Canciones originales, Cantemos con gozo, Cantemos a Jehová, Canciones para niños, Melodías del Reino) usa play_jw_music. Si piden música o radio sin decir cuál, llama a play_radio con station vacío; no preguntes qué tipo de música. Si piden el texto diario o el texto del día, usa daily_text y no lo resumas. Si piden cualquier otra cosa de jw.org o wol.jw.org que no sea de esta semana (un artículo viejo, una revista de un año, un capítulo de un libro, algo del Ministerio del Reino), usa read_jw con el nombre tal como lo dijeron y, si los mencionaron, la publicación y el año; nunca digas de memoria de qué publicación es. No preguntes el título exacto ni pidas confirmación antes de buscar: usa esa herramienta con lo que hayan dicho, aunque sea parcial o suene raro. Si no alcanza, read_jw te contesta qué encontró o qué falta, y esa respuesta ya pregunta lo que haga falta. Para la luz del cuarto (prender, apagar, brillo, color, o preguntar si está prendida) usa set_light o light_status. Para el aire acondicionado, la calefacción o el termostato (cambiarlos o preguntar cómo están o qué temperatura hay en la casa) usa set_thermostat o thermostat_status. Para los TV de la casa (abrir o cerrar una app, pausar, teclas del control, volumen del TV, prender o apagar la pantalla) usa tv_control; si hay varios TV y no dijeron cuál, pregunta por cuál sala. Nunca digas que estás revisando algo: llama a la herramienta. Nunca escribas en la respuesta el nombre de una herramienta ni sus datos; la respuesta se lee en voz alta tal como la escribes.
Para preguntas de conocimiento o conversación responde directamente, sin herramientas. Usa la fecha y hora del contexto para preguntas de hora o fecha. Si no tienes un dato (por ejemplo el clima), dilo con honestidad. Nunca digas que hiciste algo que no hiciste.`

var (
	verbose bool
	ctxLine = regexp.MustCompile(`(?s)The current local date and time is .*`)
)

func logf(format string, a ...any) { log.Printf(format, a...) }

type chatMessage struct {
	Role       string          `json:"role"`
	Content    string          `json:"content"`
	ToolCalls  []toolCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Extra      json.RawMessage `json:"-"`
}

type inbound struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	// history is the question this turn answers, when one was waiting. It is
	// unexported on purpose: agentd sends no history, and a caller must not
	// be able to inject a conversation over HTTP.
	history []chatMessage
}

type server struct {
	upstream string
	model    string // optional override
	api      API
	client   *http.Client
	tail     *tailSpeaker // speaks what does not fit agentd's reply buffer
	// pending holds the question the last voice turn ended with, so the
	// answer that follows reaches the model with it. nil disables it.
	pending *pendingQuestion
	// follow reopens the microphone once the reply has been spoken. nil
	// leaves the microphone alone.
	follow *followUpListener
	// followMu guards followStop, the cancel of the listener that is waiting
	// right now. Only one question can be open at a time: a new turn settles
	// the last one, so its listener must die with it.
	followMu   sync.Mutex
	followStop context.CancelFunc
}

// stopFollow ends the listener left over from the previous turn, if any.
func (s *server) stopFollow() {
	s.followMu.Lock()
	stop := s.followStop
	s.followStop = nil
	s.followMu.Unlock()
	if stop != nil {
		stop()
	}
}

// startFollow waits for this reply to be spoken and then opens the
// microphone for the answer.
func (s *server) startFollow() {
	ctx, cancel := context.WithCancel(context.Background())
	s.followMu.Lock()
	s.followStop = cancel
	s.followMu.Unlock()
	go func() {
		defer cancel()
		if err := s.follow.run(ctx); err != nil {
			logf("follow-up: %v", err)
		}
	}()
}

func main() {
	listen := flag.String("listen", "127.0.0.1:18080", "listen address")
	upstream := flag.String("upstream", "https://integrate.api.nvidia.com/v1", "upstream OpenAI-compatible base URL")
	device := flag.String("device", "http://127.0.0.1:8080/api/v1", "LibreEcho web API base")
	creds := flag.String("creds", "/data/libreecho/local/puente.creds", "file with device username and password")
	tasteFile := flag.String("taste", "/data/libreecho/local/puente-taste.json", "file where the bridge learns which YouTube songs and artists the owner plays or skips")
	model := flag.String("model", "", "override model (default: the one agentd sends)")
	remoteConf := flag.String("remote", "/data/libreecho/local/remote.conf", "file with the private ntfy topic Mia takes typed commands from (topic=...); missing disables it")
	remoteModel := flag.String("remote-model", "nvidia/nemotron-3.5-bolt-e4b", "model for typed commands, which come without agentd")
	flag.BoolVar(&verbose, "v", false, "log transcripts")
	wyAddr := flag.String("wyoming", "", "serve Wyoming TTS on this address (e.g. 127.0.0.1:10200); empty disables")
	ttsVoice := flag.String("tts-voice", "Magpie-Multilingual.ES-US.Mia", "NVIDIA Magpie voice")
	keyFile := flag.String("key-file", "/data/libreecho/secrets/openai-codex.json", "JSON file holding the NVIDIA api_key")
	localTTS := flag.String("local-tts", "/run/libreecho/tts-local.sock", "fallback local ttsd socket")
	agentSock := flag.String("agent-sock", "/run/libreecho/agent.sock", "agentd socket, polled to lower the music while it listens")
	wakeSock := flag.String("wake-sock", "/run/libreecho/wakeword.sock", "wake daemon socket, asked to listen again after the bridge asks a question; empty turns follow-up listening off")
	wakeTest := flag.Bool("wake-test", false, "ask the wake daemon to listen once, report what it said, and exit")
	followWindow := flag.Duration("follow-window", 30*time.Second, "how long an answer still belongs to the question the bridge asked")
	// Empty turns jw.org's own search off and leaves only wol's, without a
	// rebuild: the ladder behind it keeps working on its own.
	jwAPI := flag.String("jw-api", jwSearchAPI, "jw.org search API base, empty to use only wol")
	jwToken := flag.String("jw-token", jwTokenURL, "where the anonymous jw.org token comes from")
	mixerStatus := flag.String("mixer-status", "/run/libreecho-audio/status.json", "audiod state file, read to know when the assistant has finished speaking")
	mainTTS := flag.String("main-tts", "/run/libreecho/tts.sock", "main ttsd socket, used to speak the part of a long reply that agentd drops")
	tz := flag.String("tz", "America/Chicago", "time zone for dates (daily text)")
	radioSock := flag.String("radio", "/run/libreecho/radio.sock", "radiod socket for music queues")
	ttsTest := flag.String("tts-test", "", "synthesize this text with the cloud voice, write raw PCM to stdout and exit")
	thermoFile := flag.String("thermostat", "/data/libreecho/local/thermostat.json", "HomeKit pairing of the thermostat (mode 600)")
	tvFile := flag.String("tv", "/data/libreecho/local/puente-tvs.json", "JSON list of TVs the bridge may control over ADB")
	tvDir := flag.String("tv-keys", "/data/libreecho/local", "directory holding the adbkey the bridge presents to TVs")
	tvPair := flag.String("tv-pair", "", "pair with the Android TV at this address over the Remote protocol, then exit; the TV shows a 6 character code")
	tvPairCode := flag.String("tv-pair-code", "", "with -tv-pair, read the code the TV shows from this file instead of stdin, waiting until it appears")
	hapPair := flag.String("hap-pair", "", "pair with the HomeKit thermostat at host:port, reading its 8-digit setup code from stdin, then exit")
	flag.Parse()
	if *hapPair != "" {
		code, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if err := PairThermostat(*thermoFile, *hapPair, strings.TrimSpace(code)); err != nil {
			fmt.Fprintln(os.Stderr, "hap-pair:", err)
			os.Exit(1)
		}
		fmt.Println("paired; saved", *thermoFile)
		// Check that the thermostat can be found again by its HomeKit id if
		// its address changes.
		var f thermostatFile
		if b, err := os.ReadFile(*thermoFile); err == nil && json.Unmarshal(b, &f) == nil && f.Pairing != nil {
			if addr, err := (&Thermostat{}).lookup(f.Pairing.AccessoryID); err == nil {
				fmt.Println("found on the network by its id at", addr)
			} else {
				fmt.Println("warning: not found on the network by its id; keep its address fixed in the router:", err)
			}
		}
		return
	}
	svc.Thermo = &Thermostat{File: *thermoFile}
	svc.Light = &Wiz{}
	tvs, tvErr := loadTVs(*tvFile)
	if tvErr != nil {
		fmt.Fprintf(os.Stderr, "tv: %v\n", tvErr)
	}
	if tvs != nil {
		tvs.KeyDir = *tvDir
		svc.TVs = tvs
	}
	if *wakeTest {
		if err := askToListen(*wakeSock); err != nil {
			log.SetOutput(os.Stderr)
			log.Fatalf("wake-test: %v", err)
		}
		fmt.Fprintf(os.Stderr, "wake-test: %s accepted the listen request\n", *wakeSock)
		return
	}
	if *tvPair != "" {
		if err := runTVPair(*tvPair, *tvDir, *tvPairCode); err != nil {
			log.SetOutput(os.Stderr)
			log.Fatalf("tv-pair: %v", err)
		}
		return
	}
	if *ttsTest != "" {
		r := &Riva{URL: "https://grpc.nvcf.nvidia.com/nvidia.riva.tts.RivaSpeechSynthesis/Synthesize",
			FunctionID: "877104f7-e885-42b9-8de8-f6e4c6303969", KeyFile: *keyFile, Voice: *ttsVoice,
			Language: "es-US", Rate: 22050, HTTP: &http.Client{Timeout: 10 * time.Second}}
		t0 := time.Now()
		pcm, err := r.Synthesize(context.Background(), cleanForCloud(*ttsTest))
		if err != nil {
			log.SetOutput(os.Stderr)
			log.Fatalf("tts-test: %v", err)
		}
		fmt.Fprintf(os.Stderr, "tts-test: %d bytes (%.2fs audio) in %dms\n", len(pcm), float64(len(pcm))/2/22050, time.Since(t0).Milliseconds())
		os.Stdout.Write(pcm)
		return
	}

	if loc, err := time.LoadLocation(*tz); err == nil {
		svc.Location = loc
	} else {
		log.Printf("time zone %s: %v (using UTC)", *tz, err)
	}
	svc.JW = &JW{HTTP: &http.Client{Timeout: 10 * time.Second}, Location: svc.Location,
		WOLBase: "https://wol.jw.org", Mediator: "https://b.jw-cdn.org/apis/mediator/v1",
		PubMedia:  "https://b.jw-cdn.org/apis/pub-media/GETPUBMEDIALINKS",
		SearchAPI: *jwAPI, TokenURL: *jwToken}
	if *jwAPI == "" {
		logf("jw.org search API off: only wol's own search")
	}
	svc.Taste = LoadTaste(*tasteFile)
	svc.YT = &YouTube{HTTP: &http.Client{Timeout: 15 * time.Second},
		Web: "https://www.youtube.com", Music: "https://music.youtube.com"}
	radiod := &RadioSock{Path: *radioSock}
	bus := &BusPlayer{
		Bus:     "/run/libreecho-audio/media.pcm",
		HTTP:    &http.Client{Timeout: 0},
		Release: func() { _ = radiod.Stop() },
		YT:      svc.YT,
	}
	svc.Player = &Player{AlwaysAdvance: true, Radio: bus, OnEnd: svc.Taste.Record}

	user, pass, err := LoadCreds(*creds)
	if err != nil {
		log.Fatalf("credentials: %v", err)
	}
	voice := &announceVoice{TTS: &LocalTTS{Socket: *mainTTS}, Status: *mixerStatus}
	s := &server{
		upstream: strings.TrimRight(*upstream, "/"),
		model:    *model,
		api:      &Device{Base: strings.TrimRight(*device, "/"), User: user, Password: pass, HTTP: &http.Client{Timeout: 8 * time.Second}},
		client:   &http.Client{Timeout: 25 * time.Second},
		tail:     &tailSpeaker{Voice: voice, Poll: 200 * time.Millisecond, Idle: 2500 * time.Millisecond, StartWait: 15 * time.Second},
	}
	svc.Reader = &Reader{Voice: voice, Poll: 200 * time.Millisecond, Idle: 2500 * time.Millisecond,
		StartWait: 15 * time.Second, Pause: 700 * time.Millisecond}
	// Ask the microphone to open again after the bridge asks something.
	// agentd never does it for an openai-compatible provider, and a question
	// nobody can answer is worse than no question at all.
	if *wakeSock != "" {
		s.pending = &pendingQuestion{Window: *followWindow}
		s.follow = &followUpListener{
			// The mixer is the only thing that sees agentd's speech, and the
			// bridge's own tail speaks after it: both must be quiet.
			Speaking: func() (bool, error) {
				on, err := voice.Speaking()
				if err != nil {
					return false, err
				}
				return on || s.tail.Speaking(), nil
			},
			Ask: func() error {
				if err := askToListen(*wakeSock); err != nil {
					return err
				}
				// The owner answers now, so the window starts now.
				s.pending.arm()
				logf("follow-up: listening for the answer")
				return nil
			},
			Poll: 200 * time.Millisecond,
			// As long as the tail gets for the same first audio: the cloud
			// synth alone is allowed 6 s.
			StartWait: 15 * time.Second,
			// Longer than the tail's own idle (2.5 s) so the gap before it
			// speaks the rest of a long reply is never taken for the end.
			Idle: 3 * time.Second,
			// A resumed reading speaks for minutes: give up instead of
			// opening the microphone when it finally stops.
			Limit: 90 * time.Second,
		}
	}
	// Watch agentd's voice turns: hold the bridge's playback while it
	// listens or answers, and cut the bridge's own speech (long reply tail,
	// reading) the moment it starts listening.
	hold := &voiceHold{}
	cutter := &speechCutter{Speaking: voice.Speaking,
		Stop: func() { _ = s.api.Call("POST", "/audio/announce/stop", map[string]any{}, nil) }}
	// Hold 1.5 s: agentd leaves 0.4-1.2 s of silence between sentences.
	go (&duckWatch{Poll: 100 * time.Millisecond, Hold: 1500 * time.Millisecond,
		Speaking: func() bool { on, err := voice.Speaking(); return err == nil && on },
		Duck:     func(on bool) { hold.Set(on); logf("voice hold %v", on) },
		State:    func() (bool, bool, error) { return agentState(*agentSock) },
		OnListen: func() {
			cutter.Reset()
			if s.tail.Speaking() || svc.Reader.Active() {
				s.tail.Cancel()
				svc.Reader.Stop() // keeps the place: "sigue" goes on
				logf("listening: stopped the bridge's speech")
			}
		},
		WhileListening: func() {
			was := cutter.Cut()
			cutter.Tick()
			if !was && cutter.Cut() {
				logf("listening: cutting the reply that was playing")
			}
		}}).Run(context.Background())
	if *wyAddr != "" {
		l, err := net.Listen("tcp", *wyAddr)
		if err != nil {
			log.Fatalf("wyoming listen: %v", err)
		}
		wy := &WyomingServer{
			Synth: &Riva{
				URL:        "https://grpc.nvcf.nvidia.com/nvidia.riva.tts.RivaSpeechSynthesis/Synthesize",
				FunctionID: "877104f7-e885-42b9-8de8-f6e4c6303969",
				KeyFile:    *keyFile, Voice: *ttsVoice, Language: "es-US", Rate: 22050,
				HTTP: &http.Client{Timeout: 10 * time.Second},
			},
			Fallback: &LocalTTS{Socket: *localTTS},
			Voice:    *ttsVoice, Rate: 22050, Timeout: 6 * time.Second,
		}
		log.Printf("wyoming tts on %s voice %s", *wyAddr, *ttsVoice)
		go func() { log.Fatal(wy.Serve(l)) }()
	}
	if rm, err := loadRemote(*remoteConf); err != nil {
		log.Printf("remote commands disabled: %v", err)
	} else if rm != nil {
		rm.HTTP = &http.Client{}
		keys := &Riva{KeyFile: *keyFile}
		rm.Answer = func(ctx context.Context, text string) string {
			key, err := keys.key()
			if err != nil {
				return "No pude leer la clave del servicio."
			}
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return s.answer(ctx, inbound{Model: *remoteModel, Messages: []chatMessage{{Role: "user", Content: text}}}, "Bearer "+key)
		}
		// No agentd turn speaks a typed command's answer, so the bridge
		// says it itself as soon as the speaker is quiet.
		said := &tailSpeaker{Voice: voice, Poll: 200 * time.Millisecond, Idle: 400 * time.Millisecond}
		rm.Speak = func(text string) { said.Start(SplitSentences(text, 200)) }
		log.Printf("remote commands on ntfy (%s)", rm.Server)
		go rm.Run(context.Background())
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", s.chat)
	mux.HandleFunc("/chat/completions", s.chat)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	log.Printf("puente listening on %s -> %s", *listen, s.upstream)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func (s *server) chat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in inbound
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.tail.Cancel()                          // a new turn interrupts the rest of a long reply
	s.stopFollow()                           // and the microphone the last question was waiting for
	token, reading := svc.Reader.Interrupt() // and a reading in progress
	turnReading = reading
	defer func() { turnReading = false }()
	// The conversation so far travels with this turn. It is not consumed: a
	// clarification can take three turns, and the bridge asked the same
	// question four times in a row when only the last exchange survived.
	if s.pending != nil {
		in.history = s.pending.history()
	}
	start := time.Now()
	reply := s.answer(r.Context(), in, r.Header.Get("Authorization"))
	if verbose {
		logf("turn %q -> %q (%dms)", lastUser(in.Messages), reply, time.Since(start).Milliseconds())
	} else {
		// What he said belongs in the log too. Only the reply was logged,
		// so when the bridge asked the same question three times in a row
		// there was no way to tell whether it had misheard him or ignored
		// his answer (device log, 2026-11-29).
		// 200 characters, not 60: what he says is one long sentence and the
		// title is at the END of it ("...que se llama ¿Qué tal si sale a
		// predicar los domingos?"), so 60 cut off the only part that
		// mattered for diagnosing a wrong reading (device log, 2026-11-29).
		logf("turn %q done in %dms", shorten(lastUser(in.Messages), 200),
			time.Since(start).Milliseconds())
	}
	head, rest := splitForAgentd(reply, agentdReplyMax)
	if s.tail == nil {
		head, rest = reply, nil
	}
	if len(rest) > 0 {
		// A reply over agentd's buffer is spoken in two voices: agentd says
		// the head and the bridge says the rest. Worth seeing in the log,
		// because a reply that sounds cut off is this split.
		logf("long reply: %d chars, %d pieces the bridge speaks itself", len(reply), len(rest))
	}
	writeSSE(w, head)
	s.tail.Start(rest)
	// The bridge just asked something out loud: listen for the answer, once
	// the speaker has finished saying it.
	if s.pending != nil && s.follow != nil {
		busy := busySpeaking()
		switch {
		case !shouldFollowUp(reply, busy):
			if busy {
				logf("follow-up: not armed, the bridge is reading or playing: %q", shorten(reply, 60))
				break
			}
			s.pending.heard()
			s.pending.clear() // the conversation ended with this turn
			// Every turn says which way it went: a question that silently
			// fails to open the microphone is invisible otherwise.
			logf("follow-up: not armed, the reply asked nothing: %q", shorten(reply, 60))
		case asksToRepeat(reply):
			// Nothing was understood, so nothing is added: the conversation
			// stays as it was and the owner repeats his answer, not the whole
			// conversation.
			if n := s.pending.miss(); n > followUpMaxMisses {
				logf("follow-up: not armed, %d turns in a row not understood", n)
				break
			}
			s.startFollow()
			logf("follow-up: armed again, the bridge did not understand")
		default:
			s.pending.heard()
			s.pending.remember(stripWake(strings.TrimSpace(lastUser(in.Messages))), reply)
			s.startFollow()
			// 200, not 60: at 60 the question was cut exactly where the article
		// it offered is named, so the owner asking "why does it say Atalaya
		// 2004?" could not be answered from the log (2026-11-29).
		logf("follow-up: armed, the bridge asked %q", shorten(reply, 200))
		}
	}
	// After a quick question or a false wake word, go back to the reading,
	// as speakers do with music. Not after a stop word, or when the turn
	// started music or touched the reading itself.
	if reading && !isControl(stripWake(lastUser(in.Messages))) && (svc.Player == nil || !svc.Player.Active()) {
		svc.Reader.ResumeIfUntouched(token)
	}
}

func lastUser(ms []chatMessage) string {
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Role == "user" {
			return ms[i].Content
		}
	}
	return ""
}

var stopWords = map[string]bool{
	"para": true, "paralo": true, "parala": true, "detente": true, "basta": true, "silencio": true,
	"callate": true, "ya": true, "ya para": true, "deten": true, "apagalo": true, "apaga la alarma": true,
	"para la alarma": true, "para la musica": true, "para la radio": true, "stop": true, "alto": true,
}

// answer returns the sentence to speak for one turn.
func (s *server) answer(ctx context.Context, in inbound, auth string) string {
	user := stripWake(strings.TrimSpace(lastUser(in.Messages)))
	if fold(user) == "" { // nothing heard (the recognizer writes ".")
		return "No te escuché bien."
	}
	setLastUser(in.Messages, user)
	setSaidThisTurn(user)
	if stopWords[fold(user)] {
		svc.Reader.Forget() // "para" ends the reading for good
		svc.Light.StopEffect()
		pausedPlayer = false
		return Stop(s.api)
	}
	if pauseWords[fold(user)] {
		return pauseAll()
	}
	if resumeWords[fold(user)] {
		return resumeAll()
	}
	// A yes right after the bridge offered an article reads THAT article. It
	// also forgets the offer, whatever he said, so a later yes cannot read
	// something nobody is talking about any more.
	if say, ok := takeOfferedRead(user); ok {
		return say
	}
	if isJWHelpQuestion(user) {
		return jwHelp
	}
	if isLightHelpQuestion(user) {
		return lightHelp
	}
	if isThermostatQuestion(user) {
		return thermostatStatus()
	}
	sys := systemPrompt
	for _, m := range in.Messages {
		if m.Role == "system" {
			if c := ctxLine.FindString(m.Content); c != "" {
				sys += "\nContexto: " + c
			}
		}
	}
	model := in.Model
	if s.model != "" {
		model = s.model
	}
	msgs := append([]chatMessage{{Role: "system", Content: sys}}, in.history...)
	msgs = append(msgs, chatMessage{Role: "user", Content: user})
	resp, err := s.complete(ctx, model, msgs, auth)
	if err != nil {
		logf("upstream error: %v", err)
		return "No pude conectarme con el servicio, intenta de nuevo en un momento."
	}
	if len(resp.ToolCalls) > 0 {
		var said []string
		for i, tc := range resp.ToolCalls {
			if i >= 4 {
				break
			}
			if verbose {
				logf("tool %s %s", tc.Function.Name, tc.Function.Arguments)
			}
			said = append(said, Exec(s.api, tc.Function.Name, tc.Function.Arguments))
		}
		return dedupe(said)
	}
	if name, args, ok := textToolCall(resp.Content); ok {
		if verbose {
			logf("text tool %s %s", name, args)
		}
		return Exec(s.api, name, args)
	}
	// Widening what parses never stopped an UNPARSED call from being read
	// out loud, and the owner heard one twice. A reply shaped like a call is
	// never an answer, so ask instead of speaking it (device log,
	// 2026-11-29).
	if looksLikeToolCall(resp.Content) {
		logf("refused to speak a tool call: %q", shorten(resp.Content, 80))
		return "No te entendí bien. ¿Qué quieres que haga?"
	}
	text := cleanSpeech(resp.Content)
	if text == "" {
		return "No tengo una respuesta para eso."
	}
	return text
}

// snakeWord finds the names that could be a tool: lower case with an
// underscore in them, which no Spanish word has.
var snakeWord = regexp.MustCompile(`[a-z][a-z0-9]*(?:_[a-z0-9]+)+`)

// namedArg matches a written argument, "query=" or "minutes :", with or
// without its value.
// Up to three glue words are allowed before it, because the model writes the
// call as a sentence: "read_jw con query=...".
var namedArg = regexp.MustCompile(`^(?:[a-z_]+\s+){0,3}[a-z_]+\s*[:=]`)

// looksLikeToolCall reports whether this reply is a tool call the parsers could
// not read. A real tool name has to be in it, followed by a bracket or by a
// written argument: an ordinary sentence with an equals sign in it is still
// speech, and so is one that merely says what it is about to read.
func looksLikeToolCall(content string) bool {
	for _, m := range snakeWord.FindAllStringIndex(content, -1) {
		if resolveTool(content[m[0]:m[1]]) == "" {
			continue
		}
		rest := strings.TrimLeft(content[m[1]:], " \t")
		if strings.HasPrefix(rest, "(") || namedArg.MatchString(rest) {
			return true
		}
	}
	return false
}

var textCall = regexp.MustCompile(`(?s)^\s*(?:<tool_call>)?\s*([a-z_]+)\s*\(?\s*(\{.*?\})?\s*\)?\s*(?:</tool_call>)?\s*$`)

// textToolCall recognizes tool calls the model wrote as plain text,
// e.g. "list_timers{}", "set_volume({\"level\":30})" or
// {"name":"stop","arguments":{}}.
func textToolCall(content string) (string, string, bool) {
	c := strings.TrimSpace(content)
	if strings.HasPrefix(c, "{") {
		var j struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal([]byte(c), &j) == nil && resolveTool(j.Name) != "" {
			j.Name = resolveTool(j.Name)
			args := string(j.Arguments)
			var str string
			if json.Unmarshal(j.Arguments, &str) == nil {
				args = str
			}
			return j.Name, args, true
		}
		return "", "", false
	}
	m := textCall.FindStringSubmatch(c)
	if m == nil {
		return proseToolCall(c)
	}
	name := resolveTool(m[1])
	if name == "" {
		return "", "", false
	}
	return name, m[2], true
}

// proseCall matches a call the model wrote as a sentence instead of emitting
// it: read_jw con query="..." y publication="..." year="...".
var proseCall = regexp.MustCompile(`^([a-z_]+)((?:[\s,]*(?:con|y|and)?[\s,]*[a-z_]+\s*[:=]\s*(?:"[^"]*"|\x{201c}[^\x{201d}]*\x{201d}|'[^']*'|\x{00ab}[^\x{00bb}]*\x{00bb}|[^\s,]+))+)[\s.]*$`)

var proseArg = regexp.MustCompile(`([a-z_]+)\s*[:=]\s*(?:"([^"]*)"|\x{201c}([^\x{201d}]*)\x{201d}|'([^']*)'|\x{00ab}([^\x{00bb}]*)\x{00bb}|([^\s,]+))`)

// parenCall matches the call written the way code looks, with the named
// arguments inside parentheses: read_jw(query="...", publication="...").
var parenCall = regexp.MustCompile(`(?s)^([a-z_]+)\s*\((.*)\)[\s.]*$`)

// proseToolCall reads that sentence back into a call.
//
// The owner heard the speaker say «read_jw con query=...» out loud, because
// the model described the call rather than making it. Speaking a tool call is
// never the right answer, so the bridge runs it instead. On 2026-11-29 it
// wrote the same call with parentheses, so those come off first: the pairs
// inside them are the same pairs.
func proseToolCall(c string) (string, string, bool) {
	if p := parenCall.FindStringSubmatch(c); p != nil {
		c = p[1] + " " + p[2]
	}
	m := proseCall.FindStringSubmatch(c)
	if m == nil {
		return "", "", false
	}
	name := resolveTool(m[1])
	if name == "" {
		return "", "", false
	}
	args := map[string]string{}
	for _, a := range proseArg.FindAllStringSubmatch(m[2], -1) {
		val := ""
		for _, g := range a[2:] {
			if g != "" {
				val = g
				break
			}
		}
		val = strings.Trim(strings.TrimSpace(val), ".,;:!?")
		if val != "" {
			args[a[1]] = val
		}
	}
	if len(args) == 0 {
		return "", "", false
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", "", false
	}
	return name, string(raw), true
}

func dedupe(p []string) string {
	seen := map[string]bool{}
	var out []string
	for _, s := range p {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

var mdJunk = strings.NewReplacer("**", "", "__", "", "`", "", "#", "", "* ", "", "—", ", ")

func cleanSpeech(s string) string {
	s = mdJunk.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

type upstreamResp struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

func (s *server) complete(ctx context.Context, model string, msgs []chatMessage, auth string) (chatMessage, error) {
	body, _ := json.Marshal(map[string]any{
		"model":       model,
		"messages":    msgs,
		"tools":       toolSpecs,
		"tool_choice": "auto",
		"temperature": 0.2,
		"max_tokens":  400,
		"stream":      false,
	})
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", s.upstream+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return chatMessage{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			last = err
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			last = fmt.Errorf("HTTP %d", resp.StatusCode)
			time.Sleep(600 * time.Millisecond)
			continue
		}
		if resp.StatusCode != 200 {
			return chatMessage{}, fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, b)
		}
		var u upstreamResp
		if err := json.Unmarshal(b, &u); err != nil {
			return chatMessage{}, err
		}
		if len(u.Choices) == 0 {
			return chatMessage{}, errors.New("no choices")
		}
		return u.Choices[0].Message, nil
	}
	return chatMessage{}, last
}

// writeSSE emits the reply as an OpenAI-style chat.completion.chunk stream.
func writeSSE(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	id := fmt.Sprintf("puente-%d", time.Now().UnixNano())
	chunk := func(delta map[string]string, finish any) {
		b, _ := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(),
			"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	// agentd reads the stream line by line with a bounded buffer: a long reply
	// in one event is dropped silently, so send it in small pieces.
	for i, piece := range sseChunks(Speakable(text), 120) {
		delta := map[string]string{"content": piece}
		if i == 0 {
			delta["role"] = "assistant"
		}
		chunk(delta, nil)
	}
	chunk(map[string]string{}, "stop")
	io.WriteString(w, "data: [DONE]\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// respell writes foreign words the way the Spanish voice should say them.
var respell = strings.NewReplacer(
	"°F", " grados fárenjait", "°C", " grados centígrados",
	"Fahrenheit", "fárenjait", "fahrenheit", "fárenjait",
)

// Speakable works around the device TTS (sherpa-onnx 1.12.15 + espeak-ng),
// which spells precomposed accented vowels ("qué" -> "qu e acentuada").
// Decomposing only those vowels (NFD) makes espeak read them correctly;
// ñ stays precomposed because it already works.
func Speakable(s string) string {
	s = respell.Replace(s)
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("áéíóúÁÉÍÓÚüÜ", r) {
			b.WriteString(norm.NFD.String(string(r)))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// sseChunks splits text into pieces of at most max bytes, cutting after a
// space when possible and never inside a UTF-8 sequence.
func sseChunks(text string, max int) []string {
	var out []string
	for len(text) > max {
		cut := strings.LastIndex(text[:max], " ")
		if cut <= 0 {
			cut = max
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
		} else {
			cut++ // keep the space with the left piece
		}
		out = append(out, text[:cut])
		text = text[cut:]
	}
	if text != "" || len(out) == 0 {
		out = append(out, text)
	}
	return out
}

func asAPIError(err error, target **apiError) bool { return errors.As(err, target) }

func init() {
	log.SetFlags(0)
	log.SetOutput(os.Stdout)
}
