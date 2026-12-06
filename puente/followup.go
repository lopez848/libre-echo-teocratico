package main

// Listening again after a question.
//
// A spoken question is useless if the microphone stays shut, and that is what
// happens here: agentd carries the whole follow-up mechanism, but nothing
// asks for it when the provider is an openai-compatible endpoint (this
// bridge), because agentd only reads delta, content and finish_reason from
// the reply. The action button takes the other road, and so does this file:
// it asks the wake daemon to listen as if the wake word had been heard.
//
// Timing is the whole problem. The bridge answers over SSE and agentd speaks
// afterwards, in ttsd child processes, so the only thing that can see the
// speech is the audio mixer. Open the microphone too early and the device
// hears its own question.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// askToListen asks the wake daemon to start listening, the same call the
// action button makes ("buttond: action button started listening").
func askToListen(sock string) error {
	if sock == "" {
		return errors.New("wakeword: no socket")
	}
	id := atomic.AddInt64(&localReqID, 2) & 0x3fffffff
	// args is not optional. waked answers "malformed request" to
	// {"v":1,"id":N,"cmd":"listen"} and accepts it only with an args object,
	// empty or not (probed on the device, 2026-11-28).
	resp, err := (&LocalTTS{Socket: sock}).call(map[string]any{
		"v": 1, "id": id, "cmd": "listen", "args": map[string]any{},
	})
	if err != nil {
		// The envelope carries the daemon's own words; the wrapper's
		// "local ttsd" prefix would name the wrong daemon.
		if msg, _ := resp["error"].(string); msg != "" {
			return fmt.Errorf("wakeword listen: %s", msg)
		}
		return fmt.Errorf("wakeword listen: %w", err)
	}
	// waked answers {"listening":true}. Anything else is not a failure we can
	// act on, so take the envelope's own verdict and only log the body.
	if data, ok := resp["data"].(map[string]any); ok {
		if listening, seen := data["listening"].(bool); seen && !listening {
			return fmt.Errorf("wakeword listen: refused (%v)", data)
		}
	}
	return nil
}

// followUpListener waits for a reply to be spoken and then opens the
// microphone for the answer.
type followUpListener struct {
	Speaking  func() (bool, error) // the audio mixer, not ttsd's own flag
	Ask       func() error         // askToListen, bound to the wake socket
	Poll      time.Duration
	StartWait time.Duration // how long to wait for the speech to begin
	Idle      time.Duration // silence long enough to mean the reply ended
	// Limit caps the whole wait. The reading resumes right after a question
	// and speaks for minutes with pauses too short to count as the end, so
	// without a cap the listener would open the microphone at an arbitrary
	// moment long after anyone was answering.
	Limit time.Duration
}

// run blocks until the speaker is quiet and then asks for the microphone.
func (f *followUpListener) run(ctx context.Context) error {
	if f.Limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, f.Limit)
		defer cancel()
	}
	if err := f.waitQuiet(ctx); err != nil {
		return err
	}
	return f.Ask()
}

func (f *followUpListener) waitQuiet(ctx context.Context) error {
	// Wait for the speech to begin. Hearing it is the only proof the question
	// was asked at all, and the microphone must never open before that: the
	// device would record its own question as the answer. The rest of the
	// bridge allows 15 s for agentd's first audio, so a silence that long
	// means something failed, and a failed question gets no microphone.
	began := false
	deadline := time.Now().Add(f.StartWait)
	for time.Now().Before(deadline) {
		if on, err := f.Speaking(); err == nil && on {
			began = true
			break
		}
		if err := f.sleep(ctx); err != nil {
			return err
		}
	}
	if !began {
		return errors.New("follow-up: the question was never spoken")
	}
	// Then wait for a silence long enough to be the end. agentd leaves about
	// a second between sentences, so a single quiet look proves nothing.
	var quiet time.Duration
	for quiet < f.Idle {
		if err := f.sleep(ctx); err != nil {
			return err
		}
		on, err := f.Speaking()
		if err != nil {
			// A status nobody can read is not proof of silence. waitSilence
			// has always aborted here, and for the microphone the stakes are
			// higher: it would open while the question is still playing.
			return fmt.Errorf("follow-up: voice status: %w", err)
		}
		if on {
			quiet = 0
			continue
		}
		quiet += f.Poll
	}
	return nil
}

func (f *followUpListener) sleep(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(f.Poll):
		return nil
	}
}

// askingOpeners are the ways a reply starts when it wants something from the
// owner. The model writes plenty of questions with no marks at all ("dime
// qué artículo quieres escuchar y de qué fuente"), and the bridge cannot
// make the microphone depend on the model's punctuation.
var askingOpeners = []string{
	"dime", "dinos", "me dices", "me puedes decir", "puedes decirme",
	"quieres", "quisieras", "deseas", "prefieres", "te gustaria",
	"cual", "cuales", "cuanto", "cuanta", "cuantos", "cuantas",
	"quien", "quienes", "necesito saber", "confirmas",
}

// "que" only opens a question at the very start of a reply. In a later
// sentence it is almost always a farewell ("Que descanses."), and opening
// the microphone for those would be worse than missing a question.
const askingFirstOnly = "que "

// isQuestion reports whether a spoken reply is waiting for an answer.
//
// The marks are checked anywhere, not at the end: Spanish opens the
// question, and the bridge's own clarifications put the rest of the sentence
// after it ("¿En cuál TV? Tengo configurado la sala y niños."). When the
// marks are missing the opening words decide. The cost of being wrong is one
// microphone window nobody uses.
func isQuestion(reply string) bool {
	if strings.ContainsAny(reply, "?¿") {
		return true
	}
	// The ask can be in any sentence, not the first: the bridge's own "No
	// encontré nada en jw.org con ese nombre. Dímelo de otra forma o dime la
	// publicación y el año." left the microphone shut four times in one night
	// because only the start of the whole reply was checked.
	// Split before folding: fold drops punctuation, so the sentences have to
	// be cut out of the original text.
	for i, raw := range strings.FieldsFunc(reply, func(r rune) bool {
		return r == '.' || r == '!' || r == '\n' || r == ';'
	}) {
		sentence := fold(raw)
		if sentence == "" {
			continue
		}
		if i == 0 && strings.HasPrefix(sentence, askingFirstOnly) {
			return true
		}
		for _, open := range askingOpeners {
			if strings.HasPrefix(sentence, open) {
				return true
			}
		}
	}
	return false
}

// followUpMaxMisses is how many times in a row the bridge may say it did not
// understand and still open the microphone. Without a cap, a noisy room
// would keep it opening forever.
const followUpMaxMisses = 2

// asksToRepeat reports whether a reply is the bridge saying it did not
// understand. Those replies carry no question mark, but saying "no te
// escuché bien" and then shutting the microphone is the rudest thing it can
// do: it is exactly the moment the owner is about to say it again.
func asksToRepeat(reply string) bool {
	q := fold(reply)
	return strings.HasPrefix(q, "no te escuche") || strings.HasPrefix(q, "no entendi")
}

// shouldFollowUp decides whether to open the microphone after a turn.
//
// busy is the one thing the text cannot say: the bridge announces a reading
// with the article's own title, and a title can be a question ("Voy a leer
// ¿Qué tal si sale a predicar los domingos?"). Listening there makes agentd
// start recording, and the bridge cuts its own speech the moment that
// happens, so the reading dies two seconds in.
func shouldFollowUp(reply string, busy bool) bool {
	if busy {
		return false
	}
	return isQuestion(reply) || asksToRepeat(reply)
}

// busySpeaking reports whether the bridge is already saying something of its
// own: a reading or a recording it started.
func busySpeaking() bool {
	if svc.Reader != nil && svc.Reader.Active() {
		return true
	}
	return svc.Player != nil && svc.Player.Active()
}

// followUpMaxTurns is how many exchanges of one conversation are kept. The
// bridge asked the owner the same question four times in a row because only
// the last exchange survived, so by the third turn the title he said at the
// start was gone.
const followUpMaxTurns = 3

// pendingQuestion holds the conversation in progress.
//
// agentd sends one turn with no history, and the bridge builds the
// conversation from the system prompt and that turn alone, so an answer would
// arrive with nothing to attach it to. Keeping the last few exchanges for a
// short while is what turns "el de los niños" back into an answer, and what
// stops the bridge from asking the same thing twice.
type pendingQuestion struct {
	mu     sync.Mutex
	turns  []chatMessage    // user and assistant, alternating, oldest first
	at     time.Time        // when the window last restarted
	Window time.Duration    // how long an answer still belongs to it
	Now    func() time.Time // tests only
	misses int              // turns in a row the bridge did not understand
}

// miss counts one misheard turn in a row and returns the new count.
func (p *pendingQuestion) miss() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.misses++
	return p.misses
}

// heard clears the count: being understood gives the next bad turn its
// chances back.
func (p *pendingQuestion) heard() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.misses = 0
}

func (p *pendingQuestion) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// remember adds one exchange and restarts the window.
func (p *pendingQuestion) remember(asked, reply string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turns = append(p.turns,
		chatMessage{Role: "user", Content: asked},
		chatMessage{Role: "assistant", Content: reply})
	if n := len(p.turns); n > followUpMaxTurns*2 {
		p.turns = append([]chatMessage(nil), p.turns[n-followUpMaxTurns*2:]...)
	}
	p.at = p.now()
}

// history returns the conversation so far, or nothing when it went cold. It
// does not consume it: the conversation has to survive its own middle.
func (p *pendingQuestion) history() []chatMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.turns) == 0 {
		return nil
	}
	if p.now().Sub(p.at) > p.Window {
		p.turns = nil
		return nil
	}
	return append([]chatMessage(nil), p.turns...)
}

// clear forgets the conversation: the last turn ended it.
func (p *pendingQuestion) clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turns = nil
}

// arm restarts the window at the moment the microphone opens. A long reply
// can take longer to speak than the whole window, and the owner only starts
// answering once it has been spoken, so that is when the clock belongs.
func (p *pendingQuestion) arm() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.turns) > 0 {
		p.at = p.now()
	}
}

// shorten trims a reply for the log: enough to tell which reply it was,
// without copying whole answers into the file.
func shorten(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}
