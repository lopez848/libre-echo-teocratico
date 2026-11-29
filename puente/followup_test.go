package main

import (
	"bufio"
	"context"
	"encoding/json"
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

// A short question ("¿En qué TV?") can be spoken and finished before the
// first look, so never hearing speech must not swallow the follow-up.
func TestFollowUpAsksWhenNoSpeechWasSeen(t *testing.T) {
	var asked atomic.Int32
	f := &followUpListener{
		Speaking:  func() (bool, error) { return false, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      5 * time.Millisecond,
		StartWait: 40 * time.Millisecond,
		Idle:      30 * time.Millisecond,
	}
	if err := f.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := asked.Load(); got != 1 {
		t.Fatalf("asked %d times, want 1", got)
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

func TestPendingQuestionIsUsedOnceAndThenGone(t *testing.T) {
	p := &pendingQuestion{Window: time.Minute}
	p.remember("pon youtube", "¿En cuál TV? Tengo configurado la sala y niños.")
	asked, reply, ok := p.take()
	if !ok || asked != "pon youtube" || reply == "" {
		t.Fatalf("take() = %q, %q, %v", asked, reply, ok)
	}
	if _, _, ok := p.take(); ok {
		t.Fatal("the same question was answered twice")
	}
}

// An answer that arrives much later belongs to no question: the owner walked
// away and came back with something else.
func TestPendingQuestionExpires(t *testing.T) {
	now := time.Now()
	p := &pendingQuestion{Window: 30 * time.Second, Now: func() time.Time { return now }}
	p.remember("pon youtube", "¿En cuál TV?")
	now = now.Add(31 * time.Second)
	if _, _, ok := p.take(); ok {
		t.Fatal("a question from 31 seconds ago was still waiting for an answer")
	}
}

func TestPendingQuestionStartsEmpty(t *testing.T) {
	p := &pendingQuestion{Window: time.Minute}
	if _, _, ok := p.take(); ok {
		t.Fatal("found a pending question nobody asked")
	}
}

func TestPendingQuestionForgetsOnDemand(t *testing.T) {
	p := &pendingQuestion{Window: time.Minute}
	p.remember("pon youtube", "¿En cuál TV?")
	p.clear()
	if _, _, ok := p.take(); ok {
		t.Fatal("clear() left the question behind")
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
	s := &server{upstream: srv.URL, api: &fakeAPI{}, client: srv.Client(),
		pending: &pendingQuestion{Window: time.Minute}}
	s.follow = &followUpListener{
		Speaking:  func() (bool, error) { return false, nil },
		Ask:       func() error { asked.Add(1); return nil },
		Poll:      time.Millisecond,
		StartWait: 3 * time.Millisecond,
		Idle:      2 * time.Millisecond,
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

func TestChatLeavesTheMicrophoneAloneForAPlainAnswer(t *testing.T) {
	up := &capturingUpstream{replies: []string{"Listo."}}
	s, asked := followServer(t, up)
	voiceTurn(t, s, "sube el volumen")
	time.Sleep(60 * time.Millisecond)
	if got := asked.Load(); got != 0 {
		t.Fatalf("opened the microphone %d times for an answer that asked nothing", got)
	}
	if _, _, ok := s.pending.take(); ok {
		t.Fatal("remembered a question that was never asked")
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
