package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// askIn sends one ask over a WebSocket, in conversation conv (new when ""),
// naming revision rev, and returns the conversation, the new revision and how
// the turn ended (the end, or the code it was refused with).
func askIn(t *testing.T, c *client, conv, rev, text string) (string, string, string) {
	t.Helper()
	ws := c.mustDial()
	defer ws.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	turn, _ := json.Marshal(map[string]any{"kind": "ask", "model": "p/m", "text": text, "conv": conv, "rev": rev})
	msg := `{"op":"ai","id":"t1","ai":` + string(turn) + `}`
	if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var f struct{ Ev, Conv, End, Code, Rev string }
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.Ev == ai.EvConv {
			conv = f.Conv
		}
		if f.Ev == ai.EvDone {
			if f.Code != "" {
				return conv, f.Rev, f.Code
			}
			return conv, f.Rev, f.End
		}
	}
}

func listConvs(t *testing.T, c *client) []ai.Summary {
	t.Helper()
	r := c.do(http.MethodGet, "/api/ai/conversations", "")
	var out struct{ Conversations []ai.Summary }
	if r.status != 200 || json.Unmarshal(r.body, &out) != nil {
		t.Fatalf("list %d %s", r.status, r.body)
	}
	return out.Conversations
}

func aiReplicas(t *testing.T) *replicaSet {
	t.Helper()
	return newReplicaSet(t, replicaOptions{
		args: []string{"--feature-ai", "--ai-config=/unused/ai.yaml"},
		deps: func(d *Deps) { aiDeps(t, d) },
	})
}

// aiDeps gives replicas an assistant with a fake provider.
func aiDeps(t *testing.T, d *Deps) {
	t.Helper()
	y := "providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"
	cfg, err := ai.ParseConfig([]byte(y), func(string) string { return "fake-key" }, func(string) ([]byte, error) { return nil, errors.New("no files") })
	if err != nil {
		t.Fatal(err)
	}
	d.AIConfig = cfg
	d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return meteredProvider{}, nil }
}

// A conversation begun on one replica is continued on the other, and on a
// replica that started after it: the assistant needs no affinity.
func TestConversationAcrossReplicas(t *testing.T) {
	r := aiReplicas(t)
	c := adminClient(t, r.env)

	r.pick.Store(0)
	conv, rev, end := askIn(t, c, "", "", "first question")
	if end != ai.EndAnswer || conv == "" || rev == "" {
		t.Fatalf("first turn: %q %q %q", conv, rev, end)
	}
	r.apps[0].Flush()

	r.pick.Store(1)
	if l := listConvs(t, c); len(l) != 1 || l[0].ID != conv || l[0].Title != "first question" {
		t.Fatalf("list on replica 1: %+v", l)
	}
	_, rev2, end := askIn(t, c, conv, rev, "second question")
	if end != ai.EndAnswer {
		t.Fatalf("continue on replica 1: %q", end)
	}
	r.apps[1].Flush()

	// A tab that still shows the first revision is told to reload.
	r.pick.Store(0)
	if _, _, end := askIn(t, c, conv, rev, "stale tab"); end != "conflict" {
		t.Fatalf("stale tab: %q", end)
	}
	if _, _, end := askIn(t, c, conv, rev2, "third question"); end != ai.EndAnswer {
		t.Fatalf("third turn on replica 0: %q", end)
	}
	r.apps[0].Flush()
	res := c.do(http.MethodGet, "/api/ai/conversations/"+conv, "")
	var snap ai.Snapshot
	if json.Unmarshal(res.body, &snap) != nil || res.status != 200 || len(snap.Items) != 6 {
		t.Fatalf("snapshot %d %s", res.status, res.body)
	}

	// The admin console counts it, without its content.
	res = c.do(http.MethodGet, "/api/admin/ai/conversations", "")
	if res.status != 200 || !strings.Contains(string(res.body), `"user":"root","count":1`) ||
		strings.Contains(string(res.body), "question") || strings.Contains(string(res.body), conv) {
		t.Fatalf("admin view %d %s", res.status, res.body)
	}
}

// Disabling an account, resetting its second factors, ending its sessions and
// deleting it delete its conversations; signing out everywhere does too, and a
// plain logout keeps them.
func TestAccountChangesDeleteConversations(t *testing.T) {
	e := newAIApp(t)
	root := adminClient(t, e)
	users := map[string]*client{}
	convs := map[string]string{}
	for _, u := range []string{"dis", "reset", "revoke", "gone", "all", "plain"} {
		e.clock.Advance(time.Minute) // the sign-in limits per address
		e.addUser(u, "k9w:editor")
		c := e.client()
		c.enroll(u)
		conv, _, end := askIn(t, c, "", "", "question of "+u)
		if end != ai.EndAnswer {
			t.Fatalf("%s: %q", u, end)
		}
		users[u], convs[u] = c, conv
	}
	e.app.Flush()
	stored := func() map[string]int {
		rows, err := e.app.ai.ConversationUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]int{}
		for _, r := range rows {
			m[r.User] = r.Count
		}
		return m
	}
	if m := stored(); len(m) != 6 {
		t.Fatalf("stored %v", m)
	}

	e.clock.Advance(31 * time.Second)
	root.me()
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()
	for _, step := range []struct{ method, path, body string }{
		{http.MethodPatch, "/api/admin/users/dis", `{"disabled":true}`},
		{http.MethodPost, "/api/admin/users/reset/reset-2fa", `{}`},
		{http.MethodPost, "/api/admin/users/revoke/revoke-sessions", `{}`},
		{http.MethodDelete, "/api/admin/users/gone", ""},
	} {
		if r := root.do(step.method, step.path, step.body); r.status >= 300 {
			t.Fatalf("%s %s: %d %s", step.method, step.path, r.status, r.body)
		}
	}
	users["all"].me()
	users["plain"].me()
	if r := users["all"].post("/api/auth/logout-all", `{}`); r.status != 200 {
		t.Fatalf("logout-all %d %s", r.status, r.body)
	}
	if r := users["plain"].post("/api/auth/logout", `{}`); r.status != 200 {
		t.Fatalf("logout %d %s", r.status, r.body)
	}
	if m := stored(); len(m) != 1 || m["plain"] != 1 {
		t.Fatalf("stored after the changes: %v", m)
	}

	// An admin deletes the rest, and is audited.
	if r := root.do(http.MethodDelete, "/api/admin/ai/conversations/plain", ""); r.status != 204 {
		t.Fatalf("admin delete %d %s", r.status, r.body)
	}
	if m := stored(); len(m) != 0 {
		t.Fatalf("stored after the admin delete: %v", m)
	}
	if !strings.Contains(e.audit.String(), `"action":"ai_conversations_delete"`) {
		t.Fatal("not audited")
	}
}

// An account change deletes the stored conversations even when the request
// that caused it is cancelled, and, with the assistant off, from the shards
// alone (no key is needed to delete).
func TestAccountChangeDeletesConversationsCancelledOrAssistantOff(t *testing.T) {
	r := aiReplicas(t)
	c := adminClient(t, r.env)
	r.pick.Store(0)
	stored := func() int {
		rows, err := r.apps[0].ai.ConversationUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range rows {
			n += row.Count
		}
		return n
	}
	ask := func() {
		r.clock.Advance(time.Second)
		if _, _, end := askIn(t, c, "", "", "a question"); end != ai.EndAnswer {
			t.Fatalf("ask: %q", end)
		}
		r.apps[0].Flush()
		if stored() == 0 {
			t.Fatal("not stored")
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	log := slog.New(slog.DiscardHandler)

	// The admin's request was cancelled (it disconnected): the delete runs anyway.
	ask()
	r.clock.Advance(time.Second)
	r.apps[1].deleteConversations(log, r.clock.Now)(cancelled, "root")
	if n := stored(); n != 0 {
		t.Fatalf("after a cancelled request: %d stored", n)
	}

	// A replica with the assistant off deletes them from the shards, also
	// for a cancelled request (these shards, unlike the memory ones, honour
	// the context as the API server client does).
	ask()
	r.clock.Advance(time.Second)
	off := &App{convShards: func() ([]store.Backend, error) {
		shards, err := r.apps[1].convShards()
		out := make([]store.Backend, len(shards))
		for i, b := range shards {
			out[i] = ctxBackend{b}
		}
		return out, err
	}}
	off.deleteConversations(log, r.clock.Now)(cancelled, "root")
	if n := stored(); n != 0 {
		t.Fatalf("with the assistant off: %d stored", n)
	}

	// Deleting an account hands the deletion a context the admin's request
	// cannot cancel.
	r.addUser("victim", "k9w:editor")
	var gotErr error = errors.New("not called")
	u := aiUsers{Users: r.apps[0].users, admin: func() *ai.Admin { return nil }, log: log,
		ended: func(ctx context.Context, _ string) { gotErr = ctx.Err() }}
	if err := u.Delete(cancelled, "victim"); err != nil {
		t.Fatal(err)
	}
	if gotErr != nil {
		t.Fatalf("the deletion got a dead context: %v", gotErr)
	}
}

// flakyBackend fails every call while down is set.
type flakyBackend struct {
	store.Backend
	down *atomic.Bool
}

func (b flakyBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.down.Load() {
		return store.Snapshot{}, errors.New("the store is down")
	}
	return b.Backend.Load(ctx)
}

func (b flakyBackend) Save(ctx context.Context, prev store.Snapshot, data map[string][]byte) error {
	if b.down.Load() {
		return errors.New("the store is down")
	}
	return b.Backend.Save(ctx, prev, data)
}

// A deletion that fails at the end of an account is tried again in the
// background until the store answers, instead of only being logged.
func TestFailedAccountDeletionIsRetried(t *testing.T) {
	prev := convRetryBase
	convRetryBase = 5 * time.Millisecond
	t.Cleanup(func() { convRetryBase = prev })
	r := aiReplicas(t)
	c := adminClient(t, r.env)
	r.pick.Store(0)
	r.clock.Advance(time.Second)
	if _, _, end := askIn(t, c, "", "", "a question"); end != ai.EndAnswer {
		t.Fatalf("ask: %q", end)
	}
	r.apps[0].Flush()
	stored := func() int {
		rows, err := r.apps[0].ai.ConversationUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range rows {
			n += row.Count
		}
		return n
	}
	if stored() == 0 {
		t.Fatal("not stored")
	}
	var down atomic.Bool
	down.Store(true)
	// The assistant of this replica is off, so only the shards are tried, and
	// they fail.
	off := &App{convShards: func() ([]store.Backend, error) {
		shards, err := r.apps[1].convShards()
		out := make([]store.Backend, len(shards))
		for i, b := range shards {
			out[i] = flakyBackend{b, &down}
		}
		return out, err
	}}
	t.Cleanup(off.convRetry.stop)
	off.deleteConversations(slog.New(slog.DiscardHandler), r.clock.Now)(context.Background(), "root")
	if stored() == 0 {
		t.Fatal("deleted while the store was down")
	}
	down.Store(false)
	for end := time.Now().Add(10 * time.Second); stored() != 0; {
		if time.Now().After(end) {
			t.Fatal("the deletion was not tried again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A retry deletes what was there when the account ended, never what was
// started after (by the person signed in again, or a new account of the name).
func TestADeletionRetryKeepsLaterConversations(t *testing.T) {
	prev := convRetryBase
	convRetryBase = 5 * time.Millisecond
	t.Cleanup(func() { convRetryBase = prev })
	r := aiReplicas(t)
	c := adminClient(t, r.env)
	r.pick.Store(0)
	r.clock.Advance(time.Second)
	if _, _, end := askIn(t, c, "", "", "the old question"); end != ai.EndAnswer {
		t.Fatalf("ask: %q", end)
	}
	r.apps[0].Flush()
	var down atomic.Bool
	down.Store(true)
	off := &App{convShards: func() ([]store.Backend, error) {
		shards, err := r.apps[1].convShards()
		out := make([]store.Backend, len(shards))
		for i, b := range shards {
			out[i] = flakyBackend{b, &down}
		}
		return out, err
	}}
	t.Cleanup(off.convRetry.stop)
	off.deleteConversations(slog.New(slog.DiscardHandler), r.clock.Now)(context.Background(), "root")

	// Later, a new conversation of the same name is stored.
	r.clock.Advance(time.Minute)
	if _, _, end := askIn(t, c, "", "", "the new question"); end != ai.EndAnswer {
		t.Fatalf("ask: %q", end)
	}
	r.apps[0].Flush()
	usage := func() int {
		rows, err := r.apps[0].ai.ConversationUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range rows {
			n += row.Count
		}
		return n
	}
	if n := usage(); n != 2 {
		t.Fatalf("stored before the retry: %d", n)
	}
	down.Store(false)
	for end := time.Now().Add(10 * time.Second); usage() != 1; {
		if time.Now().After(end) {
			t.Fatalf("after the retry: %d stored, want the new one", usage())
		}
		time.Sleep(10 * time.Millisecond)
	}
	off.convRetry.stop()
	if n := usage(); n != 1 {
		t.Fatalf("the retry deleted the later conversation: %d left", n)
	}
}

// Deleting an account removes the rows that name it from the access tables, so
// that an account created later under the same name does not inherit them.
func TestDeletedAccountLeavesTheAccessTables(t *testing.T) {
	r := newReplicaSet(t)
	reg := r.apps[0].Clusters
	ctx := context.Background()
	r.addUser("victim", "k9w:editor")
	r.addUser("keeper", "k9w:editor")
	table := []clusters.AccessEntry{
		{Subject: "user", Name: "victim", Role: "viewer", Namespaces: []string{}},
		{Subject: "user", Name: "keeper", Role: "viewer", Namespaces: []string{}},
	}
	if _, err := reg.SetAccess(ctx, clusters.DefaultID, table); err != nil {
		t.Fatal(err)
	}
	same := func(name string) kube.Identity { return kube.Identity{Username: name, Groups: []string{"team-x"}} }
	if _, err := reg.Resolve(same("victim")); err != nil {
		t.Fatalf("the baseline: %v", err)
	}
	u := aiUsers{Users: r.apps[0].users, admin: func() *ai.Admin { return nil }, clusters: reg,
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := u.Delete(ctx, "victim"); err != nil {
		t.Fatal(err)
	}
	// A new account with the same name has no access through the old row.
	if _, err := reg.Resolve(same("victim")); !errors.Is(err, clusters.ErrNoAccess) {
		t.Fatalf("an account of the same name inherited the row: %v", err)
	}
	if _, err := reg.Resolve(same("keeper")); err != nil {
		t.Fatalf("another account lost its row: %v", err)
	}
	// The other replica reads the same table.
	other := r.apps[1].Clusters
	if err := other.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Resolve(same("victim")); !errors.Is(err, clusters.ErrNoAccess) {
		t.Fatalf("the other replica kept the row: %v", err)
	}
}

// ctxBackend fails when its context is done, as a Secret backend does.
type ctxBackend struct{ store.Backend }

func (b ctxBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return store.Snapshot{}, err
	}
	return b.Backend.Load(ctx)
}

func (b ctxBackend) Save(ctx context.Context, prev store.Snapshot, data map[string][]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.Backend.Save(ctx, prev, data)
}
