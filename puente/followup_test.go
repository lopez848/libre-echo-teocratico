package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWaked is the wake daemon's socket: the same JSON envelope every
// LibreEcho daemon speaks.
type fakeWaked struct {
	path  string
	cmds  chan string
	deny  string // when set, answer ok:false with this error
	calls atomic.Int32
}

func newFakeWaked(t *testing.T) *fakeWaked {
	t.Helper()
	f := &fakeWaked{path: filepath.Join(t.TempDir(), "wakeword.sock"), cmds: make(chan string, 8)}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return
				}
				var req map[string]any
				if json.Unmarshal([]byte(line), &req) != nil {
					return
				}
				f.calls.Add(1)
				cmd, _ := req["cmd"].(string)
				f.cmds <- cmd
				// The real waked refuses anything without an args object:
				// {"cmd":"listen"} alone answers "malformed request"
				// (probed on the device, 2026-11-28). A fake that accepts
				// whatever the client sends proves nothing.
				if _, ok := req["args"].(map[string]any); !ok {
					_, _ = c.Write([]byte(`{"v":1,"id":1,"ok":false,"error":"malformed request"}` + "\n"))
					return
				}
				if v, ok := req["v"].(float64); !ok || v != 1 {
					_, _ = c.Write([]byte(`{"v":1,"id":1,"ok":false,"error":"malformed request"}` + "\n"))
					return
				}
				if f.deny != "" {
					_, _ = c.Write([]byte(`{"v":1,"id":1,"ok":false,"error":"` + f.deny + `"}` + "\n"))
					return
				}
				_, _ = c.Write([]byte(`{"v":1,"id":1,"ok":true,"data":{"listening":true}}` + "\n"))
			}()
		}
	}()
	return f
}

func TestAskToListenSendsTheListenCommand(t *testing.T) {
	dev := newFakeWaked(t)
	if err := askToListen(dev.path); err != nil {
		t.Fatalf("askToListen: %v", err)
	}
	select {
	case cmd := <-dev.cmds:
		if cmd != "listen" {
			t.Fatalf("sent %q, want listen", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the wake daemon got nothing")
	}
}

// A muted microphone is waked's decision, not ours: report it and stop.
func TestAskToListenReportsARefusal(t *testing.T) {
	dev := newFakeWaked(t)
	dev.deny = "microphone is muted"
	if err := askToListen(dev.path); err == nil {
		t.Fatal("a refusal was reported as success")
	}
	if got := dev.calls.Load(); got != 1 {
		t.Fatalf("called the wake daemon %d times, want 1: a refusal is not retried", got)
	}
}

func TestAskToListenFailsWithNoSocket(t *testing.T) {
	if err := askToListen(filepath.Join(t.TempDir(), "missing.sock")); err == nil {
		t.Fatal("asked a daemon that is not there and called it success")
	}
}

// The microphone must not open while the speaker is still talking: it would
// hear the question itself.
func TestFollowUpWaitsForTheSpeechToEnd(t *testing.T) {
	var asked atomic.Int32
	var speaking atomic.Bool
	speaking.Store(true)
	f := &followUpListener{
		Speaking:  func() (bool, error) { return speaking.Load(), nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      5 * time.Millisecond,
		StartWait: 500 * time.Millisecond,
		Idle:      30 * time.Millisecond,
	}
	done := make(chan error, 1)
	go func() { done <- f.run(context.Background()) }()
	time.Sleep(120 * time.Millisecond)
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times while the speaker was talking", got)
	}
	speaking.Store(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never opened the microphone after the speech ended")
	}
	if got := asked.Load(); got != 1 {
		t.Fatalf("asked %d times, want 1", got)
	}
}

// Opening the microphone for a question that was never spoken is the worst
// case: the device records its own question as the answer. The rest of the
// bridge allows 15 s for agentd's first audio, so silence this long means
// something failed, and then the microphone stays shut.
func TestFollowUpNeverOpensWhatItNeverHeard(t *testing.T) {
	var asked atomic.Int32
	f := &followUpListener{
		Speaking:  func() (bool, error) { return false, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      5 * time.Millisecond,
		StartWait: 40 * time.Millisecond,
		Idle:      30 * time.Millisecond,
	}
	if err := f.run(context.Background()); err == nil {
		t.Fatal("run reported success for a question that was never spoken")
	}
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times without hearing the question", got)
	}
}

// A status file that cannot be read is not proof of silence: waitSilence in
// longreply.go has always aborted on that error, and opening the microphone
// while the question still plays is exactly what it protects against.
func TestFollowUpDoesNotTakeAReadErrorForSilence(t *testing.T) {
	var asked atomic.Int32
	var looks atomic.Int32
	f := &followUpListener{
		Speaking: func() (bool, error) {
			if looks.Add(1) <= 2 {
				return true, nil // the question is playing
			}
			return false, errors.New("status.json: no such file")
		},
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      5 * time.Millisecond,
		StartWait: 200 * time.Millisecond,
		Idle:      20 * time.Millisecond,
	}
	if err := f.run(context.Background()); err == nil {
		t.Fatal("a mixer that could not be read was reported as silence")
	}
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times without knowing if the speaker was quiet", got)
	}
}

// Speech that never ends must not keep a listener alive: the reading resumes
// right after a question and speaks for minutes, with 700 ms pauses that
// never reach the idle threshold.
func TestFollowUpGivesUpOnSpeechThatNeverEnds(t *testing.T) {
	var asked atomic.Int32
	f := &followUpListener{
		Speaking:  func() (bool, error) { return true, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      2 * time.Millisecond,
		StartWait: 50 * time.Millisecond,
		Idle:      20 * time.Millisecond,
		Limit:     80 * time.Millisecond,
	}
	start := time.Now()
	if err := f.run(context.Background()); err == nil {
		t.Fatal("waited forever on a speaker that never stops and called it success")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("gave up after %v, want about its limit", took)
	}
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times after giving up", got)
	}
}

// A silence between two sentences is not the end of the reply.
func TestFollowUpIgnoresTheGapBetweenSentences(t *testing.T) {
	var asked atomic.Int32
	var looks atomic.Int32
	f := &followUpListener{
		// talking, a 1-poll gap, talking again, then quiet for good
		Speaking: func() (bool, error) {
			n := looks.Add(1)
			switch {
			case n <= 2:
				return true, nil
			case n == 3:
				return false, nil
			case n <= 6:
				return true, nil
			}
			return false, nil
		},
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      5 * time.Millisecond,
		StartWait: 200 * time.Millisecond,
		Idle:      30 * time.Millisecond,
	}
	if err := f.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := looks.Load(); got < 12 {
		t.Fatalf("only looked %d times: it took the gap for the end", got)
	}
	if got := asked.Load(); got != 1 {
		t.Fatalf("asked %d times, want 1", got)
	}
}

func TestFollowUpStopsWithItsContext(t *testing.T) {
	var asked atomic.Int32
	f := &followUpListener{
		Speaking:  func() (bool, error) { return true, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      5 * time.Millisecond,
		StartWait: time.Second,
		Idle:      30 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := f.run(ctx); err == nil {
		t.Fatal("run ignored its context and reported success")
	}
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times after giving up", got)
	}
}

// The question the owner actually hit does not end in "?": the Spanish
// opening mark puts it at the front ("¿En cuál TV? Tengo configurado…"), so
// a rule that looks at the last character would miss the very case reported.
func TestIsQuestionCatchesTheBridgesOwnQuestions(t *testing.T) {
	asks := []string{
		"¿En cuál TV? Tengo configurado la sala y niños.",
		"No tengo el enlace de disney para el TV de niños. ¿Cuál es?",
		"¿Cuál quiero?",
	}
	for _, s := range asks {
		if !isQuestion(s) {
			t.Errorf("isQuestion(%q) = false: the microphone would stay shut", s)
		}
	}
	plain := []string{
		"Listo.",
		"Abriendo youtube en el TV de niños.",
		"No sé enviar esa tecla.",
		"",
		"   ",
	}
	for _, s := range plain {
		if isQuestion(s) {
			t.Errorf("isQuestion(%q) = true: the microphone would open for nothing", s)
		}
	}
}

// The exchange is NOT consumed by reading it: a clarification can take three
// turns and the conversation has to survive its own middle. What ends it is
// the turn that asks nothing (chat calls clear) or the window going cold.
func TestPendingQuestionKeepsTheExchange(t *testing.T) {
	p := &pendingQuestion{Window: time.Minute}
	p.remember("pon youtube", "¿En cuál TV? Tengo configurado la sala y niños.")
	h := p.history()
	if len(h) != 2 || h[0].Role != "user" || h[0].Content != "pon youtube" || h[1].Role != "assistant" {
		t.Fatalf("history() = %+v", h)
	}
	if again := p.history(); len(again) != 2 {
		t.Fatalf("reading it consumed it: %+v", again)
	}
	p.clear()
	if h := p.history(); len(h) != 0 {
		t.Fatalf("clear() left %+v", h)
	}
}

// Each exchange is added, oldest first, and the cap drops the oldest.
func TestPendingQuestionCapsTheConversation(t *testing.T) {
	p := &pendingQuestion{Window: time.Minute}
	for i := 0; i < followUpMaxTurns+2; i++ {
		p.remember(fmt.Sprintf("pregunta %d", i), fmt.Sprintf("¿respuesta %d?", i))
	}
	h := p.history()
	if len(h) != followUpMaxTurns*2 {
		t.Fatalf("kept %d messages, want %d", len(h), followUpMaxTurns*2)
	}
	if !strings.Contains(h[0].Content, "pregunta 2") {
		t.Errorf("oldest kept is %q, want the oldest inside the cap", h[0].Content)
	}
}

// An answer that arrives much later belongs to no question: the owner walked
// away and came back with something else.
func TestPendingQuestionExpires(t *testing.T) {
	now := time.Now()
	p := &pendingQuestion{Window: 30 * time.Second, Now: func() time.Time { return now }}
	p.remember("pon youtube", "¿En cuál TV?")
	now = now.Add(31 * time.Second)
	if h := p.history(); len(h) != 0 {
		t.Fatalf("a question from 31 seconds ago was still waiting: %+v", h)
	}
}

func TestPendingQuestionStartsEmpty(t *testing.T) {
	p := &pendingQuestion{Window: time.Minute}
	if h := p.history(); len(h) != 0 {
		t.Fatalf("found a conversation nobody had: %+v", h)
	}
}

// A long question can take longer to speak than the whole window: the owner
// is answering the moment the microphone opens, so that is when the clock
// starts, not when the reply was written.
func TestPendingWindowStartsWhenTheMicrophoneOpens(t *testing.T) {
	now := time.Now()
	p := &pendingQuestion{Window: 30 * time.Second, Now: func() time.Time { return now }}
	p.remember("pon youtube", "¿En cuál TV? Tengo configurado la sala y niños.")
	now = now.Add(40 * time.Second) // a long reply, spoken past the window
	p.arm()
	now = now.Add(5 * time.Second) // the owner answers
	if h := p.history(); len(h) == 0 {
		t.Fatal("the answer was refused: the window expired while the question was still being spoken")
	}
}

// Armed or not, a question that nobody answered in time is gone.
func TestPendingQuestionExpiresAfterTheMicrophoneOpened(t *testing.T) {
	now := time.Now()
	p := &pendingQuestion{Window: 30 * time.Second, Now: func() time.Time { return now }}
	p.remember("pon youtube", "¿En cuál TV?")
	p.arm()
	now = now.Add(31 * time.Second)
	if h := p.history(); len(h) != 0 {
		t.Fatalf("answered 31 seconds after the microphone opened: %+v", h)
	}
}

// capturingUpstream answers with each reply in turn and keeps every request
// body, so a test can see the conversation the bridge actually sent.
type capturingUpstream struct {
	mu      sync.Mutex
	bodies  []string
	replies []string
	n       int
}

func (c *capturingUpstream) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, string(b))
		reply := "Listo."
		if c.n < len(c.replies) {
			reply = c.replies[c.n]
		}
		c.n++
		c.mu.Unlock()
		j, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":` + string(j) + `}}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (c *capturingUpstream) body(i int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i >= len(c.bodies) {
		return ""
	}
	return c.bodies[i]
}

// count is how many times the model was asked anything.
func (c *capturingUpstream) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

func voiceTurn(t *testing.T, s *server, text string) string {
	t.Helper()
	b, _ := json.Marshal(text)
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":`+string(b)+`}]}`))
	req.Header.Set("Authorization", "Bearer k")
	rec := httptest.NewRecorder()
	s.chat(rec, req)
	return rec.Body.String()
}

// followServer wires the bridge with a microphone that counts, and no waiting.
func followServer(t *testing.T, up *capturingUpstream) (*server, *atomic.Int32) {
	t.Helper()
	srv := up.serve(t)
	var asked atomic.Int32
	var looks atomic.Int32
	s := &server{upstream: srv.URL, api: &fakeAPI{}, client: srv.Client(),
		pending: &pendingQuestion{Window: time.Minute}}
	s.follow = &followUpListener{
		// Speech comes in bursts: every reply plays for a look or two and
		// then the room is quiet. A counter that only talks once would let
		// the first turn through and starve every later one.
		Speaking:  func() (bool, error) { return looks.Add(1)%8 < 2, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      time.Millisecond,
		StartWait: 200 * time.Millisecond,
		Idle:      3 * time.Millisecond,
		Limit:     5 * time.Second,
	}
	return s, &asked
}

func TestChatOpensTheMicrophoneAfterAQuestion(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿En cuál TV? Tengo configurado la sala y niños."}}
	s, asked := followServer(t, up)
	voiceTurn(t, s, "pon youtube")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if asked.Load() == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the bridge asked a question and left the microphone shut")
}

// The owner says "para" right after a question. That turn ends the
// conversation, so the microphone must not open seconds later.
func TestChatStopsTheListenerOfThePreviousTurn(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿En cuál TV? Tengo configurado la sala y niños.", "Listo."}}
	srv := up.serve(t)
	var asked atomic.Int32
	s := &server{upstream: srv.URL, api: &fakeAPI{}, client: srv.Client(),
		pending: &pendingQuestion{Window: time.Minute}}
	s.follow = &followUpListener{
		// Still talking: the listener stays in its quiet loop until something
		// cancels it.
		Speaking:  func() (bool, error) { return true, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      time.Millisecond,
		StartWait: 50 * time.Millisecond,
		Idle:      5 * time.Millisecond,
		Limit:     10 * time.Second,
	}
	voiceTurn(t, s, "pon youtube")
	voiceTurn(t, s, "para")
	time.Sleep(80 * time.Millisecond)
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times after the owner moved on", got)
	}
}

func TestChatLeavesTheMicrophoneAloneForAPlainAnswer(t *testing.T) {
	up := &capturingUpstream{replies: []string{"Listo."}}
	s, asked := followServer(t, up)
	voiceTurn(t, s, "sube el volumen")
	time.Sleep(60 * time.Millisecond)
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times for an answer that asked nothing", got)
	}
	if h := s.pending.history(); len(h) != 0 {
		t.Fatalf("remembered a conversation that never happened: %+v", h)
	}
}

// The answer must reach the model together with the question it answers, or
// "el de los niños" means nothing.
func TestChatSendsTheQuestionAsHistory(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿En cuál TV? Tengo configurado la sala y niños.", "Listo."}}
	s, _ := followServer(t, up)
	voiceTurn(t, s, "pon youtube")
	voiceTurn(t, s, "el de los niños")

	var sent struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(up.body(1)), &sent); err != nil {
		t.Fatalf("second request: %v (body %q)", err, up.body(1))
	}
	if len(sent.Messages) != 4 {
		t.Fatalf("sent %d messages, want system + the pair + the answer: %+v", len(sent.Messages), sent.Messages)
	}
	if sent.Messages[1].Role != "user" || !strings.Contains(sent.Messages[1].Content, "youtube") {
		t.Errorf("message 1 = %+v, want the owner's first turn", sent.Messages[1])
	}
	if sent.Messages[2].Role != "assistant" || !strings.Contains(sent.Messages[2].Content, "cuál TV") {
		t.Errorf("message 2 = %+v, want the question the bridge asked", sent.Messages[2])
	}
	if sent.Messages[3].Role != "user" || !strings.Contains(sent.Messages[3].Content, "niños") {
		t.Errorf("message 3 = %+v, want the answer", sent.Messages[3])
	}
}

// One turn is all a question gets: a later unrelated command must not drag
// the old question along.
func TestChatUsesThePendingQuestionOnlyOnce(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿En cuál TV? Tengo configurado la sala y niños.", "Listo.", "Listo."}}
	s, _ := followServer(t, up)
	voiceTurn(t, s, "pon youtube")
	voiceTurn(t, s, "el de los niños")
	voiceTurn(t, s, "qué hora es")

	var sent struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(up.body(2)), &sent); err != nil {
		t.Fatalf("third request: %v", err)
	}
	if len(sent.Messages) != 2 {
		t.Fatalf("sent %d messages, want system + the turn: %+v", len(sent.Messages), sent.Messages)
	}
}

// The remote path (ntfy) has no microphone and no conversation: it must not
// open one or borrow a pending question.
func TestRemoteTurnNeverOpensTheMicrophone(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿En cuál TV? Tengo configurado la sala y niños."}}
	s, asked := followServer(t, up)
	s.answer(context.Background(), inbound{Model: "m",
		Messages: []chatMessage{{Role: "user", Content: "pon youtube"}}}, "Bearer k")
	time.Sleep(60 * time.Millisecond)
	if got := asked.Load(); got != 0 {
		t.Fatalf("a remote command opened the microphone %d times", got)
	}
}

// Saying it did not understand is an invitation to repeat, so it must keep
// listening even though those replies carry no question mark.
func TestAsksToRepeatRecognizesTheBridgesOwnWords(t *testing.T) {
	repeat := []string{
		"No te escuché bien.",
		"No entendí bien la orden, ¿me la repites?",
		"No entendí qué hacer con la música.",
		"No entendí la fecha del texto.",
	}
	for _, s := range repeat {
		if !asksToRepeat(s) {
			t.Errorf("asksToRepeat(%q) = false: the owner would have to say Alexa again", s)
		}
	}
	plain := []string{"Listo.", "Abriendo youtube en el TV de Sala.", "Son las ocho.", ""}
	for _, s := range plain {
		if asksToRepeat(s) {
			t.Errorf("asksToRepeat(%q) = true", s)
		}
	}
}

// A turn with nothing heard (the recognizer writes ".") answers "No te
// escuché bien." without ever reaching the model.
func TestChatListensAgainWhenItDidNotUnderstand(t *testing.T) {
	up := &capturingUpstream{}
	s, asked := followServer(t, up)
	voiceTurn(t, s, ".")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if asked.Load() == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the bridge said it did not understand and shut the microphone")
}

// Not understanding must not destroy the question being answered: the owner
// repeats the answer, not the whole conversation.
func TestChatKeepsTheQuestionWhenItDidNotUnderstand(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿En cuál TV? Tengo configurado Sala y niños.", "Listo."}}
	s, _ := followServer(t, up)
	voiceTurn(t, s, "pon youtube")
	voiceTurn(t, s, ".")    // nothing heard: answered without the model
	voiceTurn(t, s, "sala") // the owner repeats the answer

	var sent struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(up.body(1)), &sent); err != nil {
		t.Fatalf("second upstream request: %v (body %q)", err, up.body(1))
	}
	if len(sent.Messages) != 4 {
		t.Fatalf("sent %d messages, want system + the original pair + the answer: %+v", len(sent.Messages), sent.Messages)
	}
	if !strings.Contains(sent.Messages[2].Content, "cuál TV") {
		t.Errorf("message 2 = %+v, want the question that survived the misheard turn", sent.Messages[2])
	}
}

// A noisy room must not keep the microphone opening forever.
func TestChatStopsListeningAfterTooManyMisses(t *testing.T) {
	up := &capturingUpstream{}
	s, asked := followServer(t, up)
	for i := 0; i < followUpMaxMisses+2; i++ {
		voiceTurn(t, s, ".")
		time.Sleep(40 * time.Millisecond)
	}
	if got := int(asked.Load()); got != followUpMaxMisses {
		t.Fatalf("opened the microphone %d times for %d misheard turns, want %d",
			got, followUpMaxMisses+2, followUpMaxMisses)
	}
}

// Being understood again clears the count, so the next bad turn still gets
// its chances.
func TestChatForgivesTheMissesOnceItUnderstands(t *testing.T) {
	up := &capturingUpstream{replies: []string{"Listo."}}
	s, asked := followServer(t, up)
	for i := 0; i < followUpMaxMisses; i++ {
		voiceTurn(t, s, ".")
		time.Sleep(40 * time.Millisecond)
	}
	voiceTurn(t, s, "sube el volumen") // understood: the count resets
	time.Sleep(40 * time.Millisecond)
	voiceTurn(t, s, ".")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if int(asked.Load()) == followUpMaxMisses+1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("after being understood the count was not cleared: %d openings", asked.Load())
}

// The model writes questions without the marks Spanish requires. These two
// came from the device's own log (2026-11-28) and left the microphone shut,
// which is the bug the owner reported: "no quedo escuchando".
func TestIsQuestionCatchesQuestionsWithoutMarks(t *testing.T) {
	asks := []string{
		"dime qué artículo quieres escuchar y de qué fuente",
		"quieres escuchar el estudio de La Atalaya o el estudio bíblico",
		"cuál de los dos pongo",
		"dime cuál",
		"prefieres el de la sala",
		"me dices en qué TV",
	}
	for _, s := range asks {
		if !isQuestion(s) {
			t.Errorf("isQuestion(%q) = false: the owner would be talking to a shut microphone", s)
		}
	}
	plain := []string{
		"Listo.",
		"Abriendo youtube en el TV de Sala.",
		"Son las ocho y media.",
		"No sé enviar esa tecla.",
		"Ya quedó apagada la luz del cuarto.",
		"",
	}
	for _, s := range plain {
		if isQuestion(s) {
			t.Errorf("isQuestion(%q) = true: the microphone would open for nothing", s)
		}
	}
}

// The bridge announces a reading with the article's own title, and that title
// can be a question: "Voy a leer ¿Qué tal si sale a predicar los domingos?,
// de Ministerio del Reino 2011". Opening the microphone there made agentd
// start listening, which cut the reading off two seconds after it began
// (device log, 2026-11-28). What settles it is not the text but the state:
// the bridge is already speaking something of its own.
func TestShouldFollowUpNotWhileReading(t *testing.T) {
	announce := "Voy a leer ¿Qué tal si sale a predicar los domingos?, de Ministerio del Reino 2011."
	if shouldFollowUp(announce, true) {
		t.Error("armed the microphone while a reading was starting: it would cut it off")
	}
	// The same text with nothing playing still counts as a question: the
	// signal is the state, not the words.
	if !shouldFollowUp(announce, false) {
		t.Error("shouldFollowUp should fall back to the text when nothing is playing")
	}
	if shouldFollowUp("Listo.", false) {
		t.Error("armed for an answer that asked nothing")
	}
	if !shouldFollowUp("¿En cuál TV? Tengo configurado Sala y niños.", false) {
		t.Error("a real question must still arm")
	}
	if !shouldFollowUp("No te escuché bien.", false) {
		t.Error("not understanding must still arm")
	}
	if shouldFollowUp("No te escuché bien.", true) {
		t.Error("nothing arms while the bridge is speaking its own content")
	}
}

// From the device log, four times in one night: "No encontré nada en jw.org
// con ese nombre. Dímelo de otra forma o dime la publicación y el año." asks
// the owner for something and the microphone stayed shut, because the asking
// word is in the SECOND sentence and the opener check only looked at the
// start of the whole reply.
func TestIsQuestionCatchesAnAskInALaterSentence(t *testing.T) {
	asks := []string{
		"No encontré nada en jw.org con ese nombre. Dímelo de otra forma o dime la publicación y el año.",
		"Ya quedó. Dime cuál sigue.",
		"Hay dos. Cuál pongo",
	}
	for _, s := range asks {
		if !isQuestion(s) {
			t.Errorf("isQuestion(%q) = false: it asks for something and would be ignored", s)
		}
	}
	// A farewell is not a question, even though it starts with "que".
	plain := []string{
		"Son las ocho y media. Que descanses.",
		"Listo. Que lo disfrutes.",
		"Abriendo youtube en el TV de Sala.",
		"Pongo el audio del estudio de La Atalaya de esta semana: El amor nunca falla.",
	}
	for _, s := range plain {
		if isQuestion(s) {
			t.Errorf("isQuestion(%q) = true: the microphone would open for nothing", s)
		}
	}
}

// The owner asked, the bridge asked back, he answered, and the bridge asked
// the very same question four times in a row without ever searching (device
// log, 2026-11-29). Only one exchange was kept, so by the third turn the
// title he said at the start was gone. A short conversation has to survive
// while it lasts.
func TestChatKeepsTheWholeShortConversation(t *testing.T) {
	up := &capturingUpstream{replies: []string{
		"¿cuál es el título exacto del artículo?",
		"¿de qué publicación es?",
		"Listo.",
	}}
	s, _ := followServer(t, up)
	voiceTurn(t, s, "léeme el artículo de paz y seguridad")
	voiceTurn(t, s, "paz y seguridad")
	voiceTurn(t, s, "de La Atalaya")

	var sent struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(up.body(2)), &sent); err != nil {
		t.Fatalf("third request: %v", err)
	}
	// system + two exchanges + this turn
	if len(sent.Messages) != 6 {
		t.Fatalf("sent %d messages, want the whole conversation: %+v", len(sent.Messages), sent.Messages)
	}
	if !strings.Contains(sent.Messages[1].Content, "paz y seguridad") {
		t.Errorf("message 1 = %+v, want his first words", sent.Messages[1])
	}
	if !strings.Contains(sent.Messages[4].Content, "publicación") {
		t.Errorf("message 4 = %+v, want the second question", sent.Messages[4])
	}
}

// It must not grow forever: a long back and forth keeps only the last few
// exchanges.
func TestChatCapsTheConversationItKeeps(t *testing.T) {
	up := &capturingUpstream{replies: []string{
		"¿cuál?", "¿cuál?", "¿cuál?", "¿cuál?", "¿cuál?", "Listo.",
	}}
	s, _ := followServer(t, up)
	for i := 0; i < 6; i++ {
		voiceTurn(t, s, "otra vez")
	}
	var sent struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(up.body(5)), &sent); err != nil {
		t.Fatalf("sixth request: %v", err)
	}
	if len(sent.Messages) > 8 {
		t.Fatalf("sent %d messages: the conversation kept growing", len(sent.Messages))
	}
}

// And a turn that ends the conversation clears it.
func TestChatForgetsTheConversationWhenItEnds(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿cuál es el título?", "Listo.", "Listo."}}
	s, _ := followServer(t, up)
	voiceTurn(t, s, "léeme algo")
	voiceTurn(t, s, "el de paz")   // answered, reply asks nothing
	voiceTurn(t, s, "qué hora es") // unrelated
	var sent struct {
		Messages []chatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(up.body(2)), &sent); err != nil {
		t.Fatalf("third request: %v", err)
	}
	if len(sent.Messages) != 2 {
		t.Fatalf("sent %d messages, want system + the turn: %+v", len(sent.Messages), sent.Messages)
	}
}

// A yes to an offered article must be answered by the bridge itself. Asking
// the model again is what produced "¿Qué quieres hacer con ese artículo?" and
// then the tool call spoken out loud (device log, 2026-11-29).
func TestYesToAnOfferNeverReachesTheModel(t *testing.T) {
	up := &capturingUpstream{replies: []string{"¿Qué quieres hacer con ese artículo?"}}
	s, _ := followServer(t, up)
	jwReadingServer(t, fakeWOLSite(t, nil))
	jwOffer.remember(wolHit{
		Title: "¿Qué tal si sale a predicar los domingos?",
		Doc:   202011166,
		Ref:   "km 5/11 pág. 2 - Ministerio del Reino 2011",
	})
	body := voiceTurn(t, s, "sí")
	if !strings.Contains(body, "predicar los domingos") {
		t.Fatalf("answer %q does not read the article it offered", body)
	}
	if n := up.count(); n != 0 {
		t.Errorf("the model was asked %d times for a plain yes", n)
	}
}
