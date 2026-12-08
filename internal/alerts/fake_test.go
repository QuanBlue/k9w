package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

const testToken = "123456:SECRET-token-value-abcdef"

type sentMessage struct {
	Chat    int64
	Text    string
	Mode    string
	ReplyTo int64
	Buttons []button
}

// fakeTelegram is a Bot API server: it hands out queued updates from the
// offset asked for and records what the bot sends.
type fakeTelegram struct {
	*httptest.Server
	mu        sync.Mutex
	updates   []tgUpdate
	offsets   []int64
	polls     int
	sent      []sentMessage
	callbacks []string
	nextID    int64
	// fail maps a method to the description of an error answer; "parse"
	// refuses only messages with a parse mode.
	fail map[string]string
}

func newFakeTelegram(t *testing.T) *fakeTelegram {
	f := &fakeTelegram{nextID: 1000, fail: map[string]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeTelegram) serve(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+testToken+"/")
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
		return
	}
	var p struct {
		Offset  int64  `json:"offset"`
		Chat    int64  `json:"chat_id"`
		Text    string `json:"text"`
		Mode    string `json:"parse_mode"`
		ReplyTo int64  `json:"reply_to_message_id"`
		Markup  struct {
			Rows [][]button `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	_ = json.NewDecoder(r.Body).Decode(&p)
	if method == "getUpdates" {
		time.Sleep(5 * time.Millisecond) // no busy loop in the leader test
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v}) }
	refuse := f.fail[method]
	if refuse == "parse" {
		refuse = ""
		if p.Mode != "" {
			refuse = "Bad Request: can't parse entities"
		}
	}
	if refuse != "" {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": refuse})
		return
	}
	switch method {
	case "getMe":
		reply(tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"})
	case "getUpdates":
		f.polls++
		f.offsets = append(f.offsets, p.Offset)
		out := []tgUpdate{}
		for _, u := range f.updates {
			if u.UpdateID >= p.Offset {
				out = append(out, u)
			}
		}
		reply(out)
	case "sendMessage":
		f.nextID++
		m := sentMessage{Chat: p.Chat, Text: p.Text, Mode: p.Mode, ReplyTo: p.ReplyTo}
		for _, row := range p.Markup.Rows {
			m.Buttons = append(m.Buttons, row...)
		}
		f.sent = append(f.sent, m)
		reply(map[string]any{"message_id": f.nextID, "chat": map[string]any{"id": p.Chat}})
	case "answerCallbackQuery":
		f.callbacks = append(f.callbacks, p.Text)
		reply(true)
	default:
		reply(true)
	}
}

func (f *fakeTelegram) queue(u ...tgUpdate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, u...)
}

func (f *fakeTelegram) messages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.sent...)
}

func (f *fakeTelegram) pollCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls
}

type fakeAI struct {
	mu        sync.Mutex
	questions []Question
	forgotten int
	answer    Answer
}

func (a *fakeAI) Ask(_ context.Context, q Question) Answer {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.questions = append(a.questions, q)
	return a.answer
}
func (a *fakeAI) Models() []string { return []string{"p/m"} }
func (a *fakeAI) Forget(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forgotten++
	return nil
}

type auditRecorder struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *auditRecorder) Record(e audit.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type env struct {
	s     *Service
	tg    *fakeTelegram
	ai    *fakeAI
	audit *auditRecorder
	clock *clock
	logs  *syncBuffer
}

func tokenFile(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newEnv(t *testing.T, change func(*Options)) *env {
	t.Helper()
	e := &env{
		tg: newFakeTelegram(t), ai: &fakeAI{answer: Answer{Conv: "conv-1", Text: "All pods are fine.", Tools: []string{"list"}}},
		audit: &auditRecorder{}, clock: &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)},
		logs: &syncBuffer{},
	}
	o := Options{
		Backend: store.NewMemoryBackend(), Enabled: true, TokenFile: tokenFile(t), APIBase: e.tg.URL, PublicURL: "https://k9w.example.com/",
		AI: e.ai, Audit: e.audit, Now: e.clock.now, Logger: slog.New(slog.NewTextHandler(e.logs, nil)),
	}
	if change != nil {
		change(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	return e
}

const groupID = int64(-100555)

func (e *env) linkGroup(t *testing.T) {
	t.Helper()
	code, _, err := e.s.LinkCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := e.s.useCode(t.Context(), code, tgChat{ID: groupID, Type: "supergroup", Title: "Ops team"}, "7"); err != nil || !ok {
		t.Fatalf("link: %v %v", ok, err)
	}
}

var updateSeq int64

func update(chat, user int64, text string) tgUpdate {
	updateSeq++
	kind := "supergroup"
	if chat > 0 {
		kind = "private"
	}
	return tgUpdate{UpdateID: updateSeq, Message: &tgMessage{
		MessageID: updateSeq + 10000, From: &tgUser{ID: user, FirstName: "Ann", LastName: "Op/s"},
		Chat: tgChat{ID: chat, Type: kind, Title: "Ops team"}, Text: text,
	}}
}

// deliver polls once and answers what was queued for the assistant.
func (e *env) deliver(t *testing.T, u ...tgUpdate) {
	t.Helper()
	e.tg.queue(u...)
	c, err := e.s.client()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.pollOnce(t.Context(), c, botSelf{id: 42, name: "k9w_test_bot"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case q := <-e.s.asks:
			e.s.answerOne(t.Context(), q)
		default:
			return
		}
	}
}
