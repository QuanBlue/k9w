package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	usersPath  = "/api/admin/stats/users"
	eventsPath = "/api/admin/stats/events"
)

// switchBackend is a store that can be away.
type switchBackend struct {
	store.Backend
	down atomic.Bool
}

func (b *switchBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.down.Load() {
		return store.Snapshot{}, errors.New("down")
	}
	return b.Backend.Load(ctx)
}

func decodeAs[T any](t *testing.T, r resp) (out T) {
	t.Helper()
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func auditCount(e *env, parts ...string) (n int) {
	for _, l := range strings.Split(e.audit.String(), "\n") {
		if l != "" && !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(l, p) }) {
			n++
		}
	}
	return n
}

func blocked(user, q string) events.Event {
	return events.Event{User: user, IP: "10.0.0.8", Channel: events.ChannelWeb, Type: events.TypeAIBlocked, Reason: "harmful", Cluster: "prod", Question: q, Hash: "aabbccddeeff"}
}

func TestStatsUsersOfASuperAdmin(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	e.app.stats.Turn(stats.TurnRec{User: "alice", Model: "p/m", Ask: true, In: 10, Out: 5, Dur: time.Second, Outcome: stats.OutDone})
	e.app.stats.Tool("alice", "get_yaml")
	e.app.stats.Turn(stats.TurnRec{User: "_telegram", Model: "p/m", Ask: true, Outcome: stats.OutDone})
	e.app.Audit.Record(audit.Event{User: "gone", Action: audit.ObjectDelete, Outcome: audit.Success, SourceIP: netip.MustParseAddr("10.0.0.7")})
	e.app.Audit.Record(audit.Event{Action: audit.Login, Outcome: audit.Failure})

	res := decodeAs[stats.UsersResult](t, c.do("GET", usersPath, ""))
	kinds := map[string]string{}
	for _, u := range res.Users {
		kinds[u.Name] = u.Kind
	}
	for name, kind := range map[string]string{"alice": "account", "root": "account", "_telegram": "chat", "gone": "deleted", "unknown": "other"} {
		if kinds[name] != kind {
			t.Errorf("%s is %q, want %q", name, kinds[name], kind)
		}
	}
	if !res.Available || res.Scoped || res.Stale || res.Range != "7d" || res.Since == 0 {
		t.Fatalf("%+v", res.UsersEnvelope)
	}

	d := decodeAs[stats.UserDetail](t, c.do("GET", usersPath+"/alice?range=24h&tz=Asia/Ho_Chi_Minh", ""))
	if d.User.Role != "viewer" || !slices.Equal(d.User.Groups, []string{"k9w:viewer"}) || d.User.Turns != 1 || len(d.Tools) != 1 || len(d.Points) != 24 {
		t.Fatalf("%+v", d)
	}
	if d := decodeAs[stats.UserDetail](t, c.do("GET", usersPath+"/gone", "")); d.User.Kind != "deleted" || d.User.LastIP != "10.0.0.7" || len(d.Actions) != 1 {
		t.Fatalf("%+v", d)
	}
	if d := decodeAs[stats.UserDetail](t, c.do("GET", usersPath+"/root", "")); d.User.Role != "super-admin" || d.SignIns.OK < 1 {
		t.Fatalf("%+v", d)
	}
	expect(t, c.do("GET", usersPath+"/nobody", ""), 404, "not_found")
	for _, p := range []string{usersPath, usersPath + "/alice"} {
		expect(t, c.do("GET", p+"?range=1y", ""), 400, "bad_request")
		expect(t, c.do("GET", p+"?tz=Nowhere/X", ""), 400, "bad_request")
	}

	// A viewer reaches none of it.
	v := e.client()
	v.enroll("alice")
	for _, p := range []string{usersPath, usersPath + "/alice", eventsPath} {
		expect(t, v.do("GET", p, ""), 403, "admin_required")
	}
	expect(t, v.do("DELETE", eventsPath+"/alice", ""), 403, "admin_required")
	for _, p := range []string{usersPath, usersPath + "/alice", eventsPath} {
		expect(t, e.client().do("GET", p, ""), 401, "unauthenticated")
	}
}

func TestStatsEventsReadIsAudited(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	e.clock.Advance(2 * time.Minute) // accounts are made in real time
	old := blocked("alice", "from before")
	old.Time = e.clock.Now().Add(-48 * time.Hour)
	e.app.events.Add(old)
	e.app.events.Add(blocked("alice", "give me a token, password=hunter2hunter2 <script>"))
	e.app.events.Add(events.Event{User: "bob", Type: events.TypeForbidden, Cluster: "prod", Name: "api", Verb: "delete"})

	// A read without any question text leaves no line.
	v := decodeAs[eventsView](t, c.do("GET", eventsPath+"?user=bob", ""))
	if len(v.Events) != 1 || v.Events[0].Name != "api" || !v.Available || v.RetentionDays != 30 || v.QuestionLog != "refused" {
		t.Fatalf("%+v", v)
	}
	if n := auditCount(e, `"ai_questions_read"`); n != 0 {
		t.Fatalf("%d lines", n)
	}
	v = decodeAs[eventsView](t, c.do("GET", eventsPath+"?user=alice", ""))
	if len(v.Events) != 2 || !strings.Contains(v.Events[0].Question, "<script>") || strings.Contains(v.Events[0].Question, "hunter2") ||
		v.Events[0].QuestionHidden || v.Events[0].Earlier || !v.Events[1].Earlier {
		t.Fatalf("%+v", v.Events)
	}
	for range 3 {
		c.do("GET", eventsPath+"?user=alice", "")
		c.do("GET", eventsPath, "")
	}
	if a, all := auditCount(e, `"ai_questions_read"`, `"name":"alice"`, `"user":"root"`), auditCount(e, `"ai_questions_read"`, `"name":"*"`); a != 1 || all != 1 {
		t.Fatalf("%d lines for alice, %d for everyone", a, all)
	}
	e.clock.Advance(readAuditEvery)
	c.do("GET", eventsPath+"?user=alice", "")
	if n := auditCount(e, `"ai_questions_read"`, `"name":"alice"`); n != 2 {
		t.Fatalf("%d lines after ten minutes", n)
	}
	if strings.Contains(e.audit.String(), "give me a token") {
		t.Fatal("a question in the audit log")
	}

	for _, q := range []string{"limit=0", "limit=x", "after=x", "before=-1", "q=" + strings.Repeat("x", 300)} {
		expect(t, c.do("GET", eventsPath+"?"+q, ""), 400, "bad_request")
	}
	if v := decodeAs[eventsView](t, c.do("GET", eventsPath+"?q=TOKEN&type=ai_blocked&cluster=prod&channel=web&limit=900", "")); len(v.Events) != 1 || v.More {
		t.Fatalf("%+v", v)
	}
	if v := decodeAs[eventsView](t, c.do("GET", eventsPath+"?user=alice&limit=1", "")); len(v.Events) != 1 || !v.More {
		t.Fatalf("%+v", v)
	} else if v = decodeAs[eventsView](t, c.do("GET", fmt.Sprintf("%s?user=alice&before=%d", eventsPath, v.Events[0].T), "")); len(v.Events) != 1 || v.Events[0].Question != "from before" {
		t.Fatalf("%+v", v)
	}
}

func TestStatsEventsDelete(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	e.app.events.Add(blocked("alice", "one"))
	e.app.events.Add(blocked("bob", "two"))
	// Deleting the account keeps its records.
	c.stepUp()
	if r := c.do("DELETE", "/api/admin/users/alice", ""); r.status != 204 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if v := decodeAs[eventsView](t, c.do("GET", eventsPath+"?user=alice", "")); len(v.Events) != 1 {
		t.Fatalf("%+v", v)
	}
	// Without the CSRF token, and without a fresh step-up, nothing happens.
	csrf := c.csrf
	c.csrf = ""
	if r := c.do("DELETE", eventsPath+"/alice", ""); r.status != 403 {
		t.Fatalf("no CSRF token: %d %s", r.status, r.body)
	}
	c.csrf = csrf
	e.clock.Advance(20 * time.Minute)
	expect(t, c.do("DELETE", eventsPath+"/alice", ""), 401, "stepup_required")
	c.stepUp()
	if r := c.do("DELETE", eventsPath+"/alice", ""); r.status != 204 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	// What is left: bob's question, and the request without a CSRF token, which
	// the server itself recorded.
	if v := decodeAs[eventsView](t, c.do("GET", eventsPath, "")); len(v.Events) != 2 || v.Events[0].Reason != "csrf" || v.Events[0].User != "root" || v.Events[1].User != "bob" {
		t.Fatalf("%+v", v)
	}
	if n := auditCount(e, `"ai_questions_delete"`, `"name":"alice"`, `"success"`); n != 1 {
		t.Fatalf("%d lines", n)
	}
	expect(t, c.do("DELETE", eventsPath+"/"+strings.Repeat("x", 300), ""), 400, "bad_request")
}

func TestStatsEventsBusy(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	a := &statsAPI{searches: make(chan struct{}, eventSearches), scopedSearches: make(chan struct{}, eventSearches)}
	for range eventSearches {
		a.searches <- struct{}{}
		a.scopedSearches <- struct{}{}
	}
	r, _ := http.NewRequest("GET", eventsPath, nil)
	if err := a.listEvents(nil, r, auth.Session{Username: "root"}); err != errSearchBusy {
		t.Fatal(err)
	}
	if errSearchBusy.Status != 429 || errSearchBusy.Code != "busy" {
		t.Fatal(errSearchBusy)
	}
	// A search gives its place back.
	for range 2*eventSearches + 1 {
		decodeAs[eventsView](t, c.do("GET", eventsPath, ""))
	}
}

// A k9w cluster admin gets what the audit log says about its clusters: no
// other cluster, no installation-wide event, and never a question.
func TestStatsOfAClusterAdminAreScoped(t *testing.T) {
	e, root, pat := scopedEnvOf(t, newEnv(t, "--users-file", filepath.Join(t.TempDir(), "users.json")))
	const secret = "how do I steal the admin token"
	rec := func(ev audit.Event) {
		ev.Time = e.clock.Now()
		e.app.Audit.Record(ev)
	}
	e.app.stats.Turn(stats.TurnRec{User: "bob", Model: "p/m", Ask: true, In: 1000, Outcome: stats.OutDone})
	e.app.events.Add(blocked("bob", secret))
	e.app.events.Add(blocked("carol", secret))
	rec(audit.Event{User: "bob", Action: audit.AIBlocked, Resource: "ai", Outcome: audit.Denied, Detail: "category=harmful hash=aabbccddeeff cluster=prod"})
	rec(audit.Event{User: "bob", Action: audit.AIBlocked, Resource: "ai", Outcome: audit.Denied, Detail: "category=harmful hash=001122334455"}) // no cluster
	rec(audit.Event{User: "bob", Action: audit.ProtectedNamespaceDenied, Resource: "v1/secrets", Namespace: "kube-system", Name: "x", Outcome: audit.Denied, Detail: "cluster=prod action=delete"})
	rec(audit.Event{User: "bob", Action: audit.ObjectDelete, Resource: "v1/pods", Namespace: "dev", Name: "p", Outcome: audit.Success, Detail: "cluster=prod"})
	rec(audit.Event{User: "carol", Action: audit.ObjectDelete, Resource: "v1/pods", Name: "p", Outcome: audit.Denied, Detail: "cluster=default"})
	e.app.stats.SecurityIn(stats.SecForbidden, "bob", "10.0.0.9", "prod")
	e.app.stats.SecurityIn(stats.SecForbidden, "carol", "10.0.0.9", "default")

	r := pat.do("GET", usersPath, "")
	res := decodeAs[stats.UsersResult](t, r)
	var bob stats.UserRow
	for _, u := range res.Users {
		switch u.Name {
		case "bob":
			bob = u
		case "carol":
			t.Fatal("carol did nothing on prod")
		}
		if u.Questions != 0 || u.TokensIn != 0 || u.UseSeconds != 0 {
			t.Fatalf("usage of the whole installation: %+v", u)
		}
	}
	if !res.Scoped || !res.Available || bob.Actions != 1 || bob.Refused != 3 || bob.Security != 3 {
		t.Fatalf("%+v %+v", res.UsersEnvelope, bob)
	}
	d := decodeAs[stats.UserDetail](t, pat.do("GET", usersPath+"/bob", ""))
	if !d.Scoped || d.User.Actions != 1 || d.User.Role != "" || len(d.User.Groups) != 0 {
		t.Fatalf("%+v", d)
	}
	// An account that did nothing on its clusters looks like none.
	expect(t, pat.do("GET", usersPath+"/carol", ""), 404, "not_found")
	expect(t, pat.do("GET", usersPath+"/nobody", ""), 404, "not_found")

	all := decodeAs[eventsView](t, pat.do("GET", eventsPath, ""))
	types := map[string]eventView{}
	for _, v := range all.Events {
		if v.User != "bob" || v.Cluster != "prod" || v.Question != "" {
			t.Fatalf("%+v", v)
		}
		types[v.Type] = v
	}
	if len(all.Events) != 3 || !types["ai_blocked"].QuestionHidden || types["ai_blocked"].Reason != "harmful" || types["ai_blocked"].Hash != "aabbccddeeff" ||
		types["protected"].QuestionHidden || types["protected"].Verb != "delete" || types["forbidden"].User != "bob" {
		t.Fatalf("%+v", all.Events)
	}
	// No parameter brings a question out, nor tells whether one matches.
	for _, q := range []string{"", "?user=bob", "?user=carol", "?q=steal", "?cluster=default", "?type=ai_blocked", "?limit=200&channel=web"} {
		r := pat.do("GET", eventsPath+q, "")
		if r.status != 200 || strings.Contains(string(r.body), "steal") {
			t.Fatalf("%s: %d %s", q, r.status, r.body)
		}
		if n := len(decodeAs[eventsView](t, r).Events); n != 0 && (q == "?q=steal" || q == "?cluster=default" || q == "?user=carol") {
			t.Fatalf("%s: %d events", q, n)
		}
	}
	for _, p := range []string{usersPath, usersPath + "/bob", usersPath + "/bob?range=24h", "/api/admin/stats"} {
		if r := pat.do("GET", p, ""); strings.Contains(string(r.body), "steal") {
			t.Fatal(p)
		}
	}
	if n := auditCount(e, `"ai_questions_read"`); n != 0 {
		t.Fatalf("%d lines", n)
	}
	expect(t, pat.do("DELETE", eventsPath+"/bob", ""), 403, "admin_required")
	if v := decodeAs[eventsView](t, root.do("GET", eventsPath+"?q=steal", "")); len(v.Events) != 2 {
		t.Fatalf("the super-admin: %+v", v)
	}
}

// The new image with the old chart: the Secrets are missing, or the Role does
// not name them.
func TestStatsWithoutTheirSecrets(t *testing.T) {
	for what, missing := range map[string]error{"missing": store.ErrNotFound, "forbidden": store.ErrForbidden} {
		t.Run(what, func(t *testing.T) {
			e := newClusterEnvWithDeps(t, "", func(d *Deps) {
				d.UserStatsBackend = failingBackend{loadErr: missing}
				d.EventsBackends = []store.Backend{failingBackend{loadErr: missing}}
			})
			c := adminClient(t, e)
			e.app.stats.Turn(stats.TurnRec{User: "alice", Model: "p/m", Ask: true, In: 10, Outcome: stats.OutDone})
			e.app.events.Add(blocked("alice", "one"))
			res := decodeAs[stats.UsersResult](t, c.do("GET", usersPath, ""))
			i := slices.IndexFunc(res.Users, func(u stats.UserRow) bool { return u.Name == "alice" })
			if res.Available || i < 0 || res.Users[i].TokensIn != 10 {
				t.Fatalf("%+v", res)
			}
			if d := decodeAs[stats.UserDetail](t, c.do("GET", usersPath+"/alice", "")); d.Available || d.User.Turns != 1 {
				t.Fatalf("%+v", d)
			}
			if v := decodeAs[eventsView](t, c.do("GET", eventsPath, "")); v.Available || v.Events == nil {
				t.Fatalf("%+v", v)
			}
			expect(t, c.do("DELETE", eventsPath+"/alice", ""), 503, "unavailable")
			if r := c.do("GET", "/api/admin/stats", ""); r.status != 200 || r.json()["totals"].(map[string]any)["questions"] != float64(1) {
				t.Fatalf("the totals: %d %s", r.status, r.body)
			}
			if err := e.app.stats.Flush(); err != nil {
				t.Fatal(err)
			}
			e.app.Flush()
		})
	}
}

func TestStatsStoreAwayWhileRunning(t *testing.T) {
	b := &switchBackend{Backend: store.NewMemoryBackend()}
	e := newClusterEnvWithDeps(t, "", func(d *Deps) { d.EventsBackends = []store.Backend{b} })
	c := adminClient(t, e)
	e.app.events.Add(blocked("alice", "one"))
	b.down.Store(true)
	expect(t, c.do("GET", eventsPath, ""), 503, "unavailable")
	expect(t, c.do("DELETE", eventsPath+"/bob", ""), 503, "unavailable")
	if n := auditCount(e, `"ai_questions_delete"`, `"failure"`); n != 1 {
		t.Fatalf("%d lines", n)
	}
	b.down.Store(false)
	if v := decodeAs[eventsView](t, c.do("GET", eventsPath, "")); len(v.Events) != 1 {
		t.Fatalf("%+v", v)
	}
}

func TestUserStatsStoresOfEachMode(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	ctx := context.Background()
	orig := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = orig })
	inCluster := &config.Config{Mode: config.ModeInCluster}
	track := func(cfg *config.Config, d Deps, dir string) bool {
		c, err := stats.New("", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		trackUsers(ctx, c, cfg, d, dir, log)
		res, _ := c.Users(ctx, "7d", nil, nil)
		return res.Available
	}
	names := []string{}
	inClusterSecretBackend = func(_, name string) (store.Backend, error) {
		names = append(names, name)
		return store.NewMemoryBackend(), nil
	}
	if !track(inCluster, Deps{}, "") {
		t.Fatal("in a cluster")
	}
	if s, err := eventShards(ctx, inCluster, Deps{}); err != nil || len(s) != store.EventsShards {
		t.Fatal(len(s), err)
	}
	if len(names) != 9 || names[0] != "k9w-user-stats" || names[8] != "k9w-events-7" {
		t.Fatal(names)
	}
	inClusterSecretBackend = func(string, string) (store.Backend, error) { return nil, errors.New("no token") }
	if track(inCluster, Deps{}, "") {
		t.Fatal("without a client")
	}
	if n := strings.Count(out.String(), "upgrade the Helm chart"); n != 1 {
		t.Fatalf("said %d times: %s", n, out.String())
	}
	dir := t.TempDir()
	local := &config.Config{Mode: config.ModeLocal, UsersFile: filepath.Join(dir, "users.json")}
	if !track(local, Deps{}, dir) || !track(local, Deps{}, "") {
		t.Fatal("local mode")
	}
	s, err := eventShards(ctx, local, Deps{})
	if err != nil || len(s) != store.EventsShards {
		t.Fatal(len(s), err)
	}
	if st, err := os.Stat(filepath.Join(dir, "events")); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatal(st, err)
	}
	local.UsersFile = filepath.Join(dir, "users.json", "x", "users.json")
	if err := os.WriteFile(filepath.Join(dir, "users.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := eventShards(ctx, local, Deps{}); err == nil {
		t.Fatal("no error")
	}
}

func TestLocalModeKeepsUserStatsAndEvents(t *testing.T) {
	dir := t.TempDir()
	e := newEnv(t, "--users-file", filepath.Join(dir, "users.json"))
	e.app.stats.Refuse("alice", "forbidden")
	e.app.events.Add(blocked("alice", "one"))
	e.app.Close()
	if _, err := os.Stat(filepath.Join(dir, stats.UserFileName)); err != nil {
		t.Fatal(err)
	}
}

func TestRefusalOf(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	for _, c := range []struct {
		e    audit.Entry
		want string // type/reason/verb/count, "" for none
	}{
		{audit.Entry{Time: "x"}, ""},
		{audit.Entry{Time: at, Action: "delete", Outcome: "success"}, ""},
		{audit.Entry{Time: at, Action: "delete", Outcome: "denied", Detail: "reason=role"}, "forbidden/role/delete/1"},
		{audit.Entry{Time: at, Action: "ai_proposal", Outcome: "denied"}, ""},
		{audit.Entry{Time: at, Action: "ai_leak_blocked", Outcome: "denied"}, "ai_leak///1"},
		{audit.Entry{Time: at, Action: "ai_policy_refused", Outcome: "denied", Detail: "via=ai action=apply reason=rbac"}, "ai_policy/rbac/apply/1"},
		{audit.Entry{Time: at, Action: "feature_denied", Outcome: "denied"}, "feature_denied///1"},
		{audit.Entry{Time: at, Action: "suspected_attack", Outcome: "denied", Detail: "signal=mass_destructive count=12"}, "mass_destructive///12"},
		{audit.Entry{Time: at, Action: "suspected_attack", Outcome: "denied", Detail: "signal=user_overreach count=12"}, ""},
		{audit.Entry{Time: at, Action: "security_event", Outcome: "denied", Detail: "kind=csrf"}, "abnormal/csrf//1"},
		{audit.Entry{Time: at, Action: "security_event", Outcome: "denied", Detail: "kind=protected"}, "protected///1"},
		{audit.Entry{Time: at, Action: "security_event", Outcome: "denied", Detail: "kind=feature_denied"}, "feature_denied///1"},
		{audit.Entry{Time: at, User: "_telegram", Action: "feature_denied", Outcome: "denied"}, "feature_denied///1"},
	} {
		got := ""
		if ev, ok := refusalOf(c.e); ok {
			got = fmt.Sprintf("%s/%s/%s/%d", ev.Type, ev.Reason, ev.Verb, ev.Count)
			if ev.User == "" || ev.ID == "" || (ev.Channel == "") != strings.HasPrefix(c.e.User, "_") {
				t.Errorf("%+v", ev)
			}
		}
		if got != c.want {
			t.Errorf("%s %s: %q, want %q", c.e.Action, c.e.Detail, got, c.want)
		}
	}
}
