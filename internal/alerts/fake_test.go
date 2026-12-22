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
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	testToken  = "123456:SECRET-token-value-abcdef"
	testToken2 = "654321:SECOND-token-value-ghijkl"
	primaryID  = clusters.DefaultID
)

type sentMessage struct {
	ID      int64
	Token   string
	Chat    int64
	Text    string
	Mode    string
	ReplyTo int64
	Buttons []button
	Guarded bool
}

type editedMessage struct {
	Token     string
	Chat      int64
	MessageID int64
	Text      string
	Mode      string
	Buttons   []button
	At        time.Time
}

type deletedMessage struct {
	Token     string
	Chat      int64
	MessageID int64
}

// fakeTelegram is a Bot API server supporting one or more bot tokens: it hands
// out queued updates per token from the offset asked for and records what each
// bot sends.
type fakeTelegram struct {
	*httptest.Server
	mu                 sync.Mutex
	tokens             map[string]string // token -> bot username
	updates            map[string][]tgUpdate
	offsets            []int64
	polls              int
	pollsBy            map[string]int
	sent               []sentMessage
	edits              []editedMessage
	deleted            []deletedMessage
	callbacks          []string
	commands           [][]tgCommand
	nextID             int64
	chats              map[int64]tgChat
	getChatCalls       int
	canReadAll         map[string]bool
	memberStatus       map[int64]string
	getChatMemberCalls int
	chatAdmins         map[int64][]tgChatMember
	getChatAdminsCalls int
	// fail maps a method to the description of an error answer; "parse"
	// refuses only messages with a parse mode.
	fail map[string]string
	// onCall, when set, runs under f.mu before standard handling; returning
	// handled=true sends status/desc/retryAfter instead of the normal reply.
	onCall func(method, text, mode string, msgID int64, buttons []button) (handled bool, code int, desc string, retryAfter int)
}

func newFakeTelegram(t *testing.T) *fakeTelegram {
	f := &fakeTelegram{
		tokens:       map[string]string{testToken: "k9w_test_bot", testToken2: "k9w_second_bot"},
		updates:      map[string][]tgUpdate{},
		pollsBy:      map[string]int{},
		nextID:       1000,
		chats:        map[int64]tgChat{},
		canReadAll:   map[string]bool{},
		memberStatus: map[int64]string{},
		chatAdmins:   map[int64][]tgChatMember{},
		fail:         map[string]string{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeTelegram) serve(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
	tok, method, cut := strings.Cut(rest, "/")
	f.mu.Lock()
	botName, known := f.tokens[tok]
	f.mu.Unlock()
	if !ok || !cut || !known {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
		return
	}
	var p struct {
		Offset    int64       `json:"offset"`
		Chat      int64       `json:"chat_id"`
		MessageID int64       `json:"message_id"`
		Text      string      `json:"text"`
		Mode      string      `json:"parse_mode"`
		ReplyTo   int64       `json:"reply_to_message_id"`
		Guarded   bool        `json:"protect_content"`
		Commands  []tgCommand `json:"commands"`
		Markup    struct {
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
	var reqButtons []button
	for _, row := range p.Markup.Rows {
		reqButtons = append(reqButtons, row...)
	}
	if f.onCall != nil {
		if handled, code, desc, retryAfter := f.onCall(method, p.Text, p.Mode, p.MessageID, reqButtons); handled {
			resp := map[string]any{"ok": false, "error_code": code, "description": desc}
			if retryAfter > 0 {
				resp["parameters"] = map[string]any{"retry_after": retryAfter}
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
	}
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
		id := int64(42)
		if tok == testToken2 {
			id = 43
		}
		reply(tgUser{ID: id, IsBot: true, Username: botName, CanReadAllGroupMessages: f.canReadAll[tok]})
	case "getChat":
		f.getChatCalls++
		if ch, ok := f.chats[p.Chat]; ok {
			reply(ch)
		} else {
			reply(tgChat{ID: p.Chat, Type: "supergroup", Title: "Ops Group"})
		}
	case "getChatMember":
		f.getChatMemberCalls++
		status := f.memberStatus[p.Chat]
		if status == "" {
			status = "member"
		}
		reply(tgChatMember{Status: status})
	case "getChatAdministrators":
		f.getChatAdminsCalls++
		admins := f.chatAdmins[p.Chat]
		if admins == nil {
			admins = []tgChatMember{}
		}
		reply(admins)
	case "getUpdates":
		f.polls++
		f.pollsBy[tok]++
		f.offsets = append(f.offsets, p.Offset)
		out := []tgUpdate{}
		for _, u := range f.updates[tok] {
			if u.UpdateID >= p.Offset {
				out = append(out, u)
			}
		}
		reply(out)
	case "sendMessage":
		f.nextID++
		m := sentMessage{ID: f.nextID, Token: tok, Chat: p.Chat, Text: p.Text, Mode: p.Mode, ReplyTo: p.ReplyTo, Buttons: reqButtons, Guarded: p.Guarded}
		f.sent = append(f.sent, m)
		reply(map[string]any{"message_id": f.nextID, "chat": map[string]any{"id": p.Chat}})
	case "editMessageText":
		em := editedMessage{Token: tok, Chat: p.Chat, MessageID: p.MessageID, Text: p.Text, Mode: p.Mode, Buttons: reqButtons, At: time.Now()}
		f.edits = append(f.edits, em)
		for i := range f.sent {
			if f.sent[i].ID == p.MessageID && f.sent[i].Chat == p.Chat {
				f.sent[i].Text = p.Text
				f.sent[i].Mode = p.Mode
				f.sent[i].Buttons = reqButtons
				break
			}
		}
		reply(map[string]any{"message_id": p.MessageID, "chat": map[string]any{"id": p.Chat}})
	case "answerCallbackQuery":
		f.callbacks = append(f.callbacks, p.Text)
		reply(true)
	case "setMyCommands":
		f.commands = append(f.commands, p.Commands)
		reply(true)
	case "deleteMessage":
		f.deleted = append(f.deleted, deletedMessage{Token: tok, Chat: p.Chat, MessageID: p.MessageID})
		reply(true)
	default:
		reply(true)
	}
}

func (f *fakeTelegram) queue(u ...tgUpdate) {
	f.queueFor(testToken, u...)
}

func (f *fakeTelegram) queueFor(tok string, u ...tgUpdate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates[tok] = append(f.updates[tok], u...)
}

func (f *fakeTelegram) messages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.sent...)
}

func (f *fakeTelegram) editedMessages() []editedMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]editedMessage(nil), f.edits...)
}

func (f *fakeTelegram) deletedMessages() []deletedMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]deletedMessage(nil), f.deleted...)
}

func (f *fakeTelegram) pollCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls
}

func (f *fakeTelegram) pollCountFor(tok string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pollsBy[tok]
}

type fakeAI struct {
	mu           sync.Mutex
	questions    []Question
	forgotten    int
	forgottenIDs []string
	answer       Answer
	askFn        func(ctx context.Context, q Question) Answer
}

func (a *fakeAI) Ask(ctx context.Context, q Question) Answer {
	a.mu.Lock()
	a.questions = append(a.questions, q)
	fn := a.askFn
	ans := a.answer
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, q)
	}
	return ans
}
func aiQuestions(a *fakeAI) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.questions)
}
func (a *fakeAI) Models() []string { return []string{"p/m"} }
func (a *fakeAI) Forget(_ context.Context, cluster string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forgotten++
	a.forgottenIDs = append(a.forgottenIDs, cluster)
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
		Backend: store.NewMemoryBackend(), Enabled: true, SendResolved: true, TokenFile: tokenFile(t), APIBase: e.tg.URL, PublicURL: "https://k9w.example.com/",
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

const (
	groupID  = int64(-100555)
	groupID2 = int64(-100666)
)

func (e *env) linkGroup(t *testing.T) {
	t.Helper()
	e.linkClusterGroup(t, primaryID, groupID, "Ops team")
}

func (e *env) linkClusterGroup(t *testing.T, cluster string, chatID int64, title string) {
	t.Helper()
	code, _, err := e.s.LinkCode(t.Context(), cluster)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := e.s.useCode(t.Context(), cluster, code, tgChat{ID: chatID, Type: "supergroup", Title: title}, "7", true); err != nil || !ok {
		t.Fatalf("link %s: %v %v", cluster, ok, err)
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

// deliver polls once for the primary cluster's token and answers what was queued for the assistant.
func (e *env) deliver(t *testing.T, u ...tgUpdate) {
	t.Helper()
	e.deliverClusters(t, primaryID, []string{primaryID}, u...)
}

func (e *env) deliverClusters(t *testing.T, tokenCluster string, clusterIDs []string, u ...tgUpdate) {
	t.Helper()
	tok, _, err := e.s.token(t.Context(), tokenCluster)
	if err != nil {
		t.Fatal(err)
	}
	e.tg.queueFor(tok, u...)
	c, err := newClient(e.s.o.APIBase, tok, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	e.tg.mu.Lock()
	botName := e.tg.tokens[tok]
	canReadAll := e.tg.canReadAll[tok]
	e.tg.mu.Unlock()
	botID := int64(42)
	if tok == testToken2 {
		botID = 43
	}
	if err := e.s.pollOnce(t.Context(), c, tokenHash(tok), botSelf{id: botID, name: botName, canReadAllGroupMessages: canReadAll}, clusterIDs); err != nil {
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
