package auth

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// --- sign-in waits ---------------------------------------------------------

func TestC4AuthB_SignInStatusShowsEveryKindOfWait(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{NameCap: 5, IPBurst: 1000} })
	secret := h.addUser("alice", viewer, true)
	h.addUser("bob", viewer, true)
	ctx := context.Background()

	// Alice's own device fails three times: the device waits, not the address.
	owner := h.browser()
	owner.fullLogin("alice", secret)
	for range 3 {
		expect(t, owner.login("alice", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	// Bob is guessed at from one address, and a name that is no account from
	// that address and from five others.
	atk := h.browser()
	atk.ip = "198.51.100.5:1"
	for range 3 {
		expect(t, atk.login("bob", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
		expect(t, atk.login("ghost", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	for i := range 5 {
		x := h.browser()
		x.ip = "203.0.113." + itoa(i+1) + ":1"
		expect(t, x.login("nobody", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}

	st, err := h.svc.SignInStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Delayed) != 2 || st.Delayed[0].Username != "alice" || st.Delayed[1].Username != "bob" {
		t.Fatalf("delayed %+v", st.Delayed)
	}
	if a, b := st.Delayed[0], st.Delayed[1]; a.Devices != 1 || a.Addresses != 0 || b.Addresses != 1 || b.Devices != 0 || !a.Until.After(h.clock.Now()) {
		t.Fatalf("alice %+v bob %+v", a, b)
	}
	// "ghost" waits at one address, "nobody" is over the cap of its name.
	if st.UnknownNames != 2 {
		t.Fatalf("%d unknown names with a wait, want 2", st.UnknownNames)
	}
}

func TestC4AuthB_SignInLimitsThatCannotBeRead(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", viewer, true)
	ctx := context.Background()
	var logs c4BLog
	h.svc.log = logs.logger()

	down := newFlaky()
	down.set(func(f *flaky) { f.down = true })
	bad := newLoginGuard(down, h.svc.limits, h.keys.CSRF, -1, h.clock.Now, c4BDiscard())
	t.Cleanup(func() {
		// Let the write that is still being retried succeed, so that it stops.
		down.set(func(f *flaky) { f.down = false })
		bad.close()
	})
	good := h.svc.guard
	h.svc.guard = bad

	st, err := h.svc.SignInStatus(ctx)
	if err == nil || st.Delayed == nil || len(st.Delayed) != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if w := h.svc.SignInWarnings(ctx); len(w) != 0 {
		t.Fatalf("warnings %+v", w)
	}
	// A wait that cannot be cleared is logged, not fatal: it ends by itself.
	h.svc.clearDelays(ctx, "Alice")
	if !strings.Contains(logs.String(), "clearing the sign-in waits") {
		t.Fatalf("log %q", logs.String())
	}

	// The accounts cannot be read.
	h.svc.guard = good
	h.c4BWrap().onList = func() error { return errC4BBoom }
	if _, err := h.svc.SignInStatus(ctx); err != errC4BBoom {
		t.Fatalf("%v", err)
	}
}

func TestC4AuthB_AdminSignInPage(t *testing.T) {
	h, admin, _ := adminSetup(t)
	h.addUser("pk", viewer, false)
	h.addPasskey("pk", newSoftKey(t), "key")

	rr := admin.do(http.MethodGet, "/api/admin/signin", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	var st SignInStatus
	decodeBody(t, rr, &st)
	if st.Passkeys == nil || st.Passkeys.Here != 1 || st.Passkeys.HereAccounts != 1 {
		t.Fatalf("%+v", st.Passkeys)
	}

	down := newFlaky()
	down.set(func(f *flaky) { f.down = true })
	bad := newLoginGuard(down, h.svc.limits, h.keys.CSRF, -1, h.clock.Now, c4BDiscard())
	t.Cleanup(func() {
		down.set(func(f *flaky) { f.down = false })
		bad.close()
	})
	h.svc.guard = bad
	expect(t, admin.do(http.MethodGet, "/api/admin/signin", ""), http.StatusServiceUnavailable, "auth_unavailable")
}

// --- passkeys and the host name --------------------------------------------

func TestC4AuthB_PasskeyHostStatsAndTheWarningAtStart(t *testing.T) {
	var logs c4BLog
	h := newHarness(t, func(o *Options) { o.Logger = logs.logger() })
	ctx := context.Background()

	// Nothing orphaned: nothing to say.
	h.svc.WarnOrphanedPasskeys(ctx)
	if strings.Contains(logs.String(), "another host name") {
		t.Fatalf("log %q", logs.String())
	}

	// Disabled accounts are left out; a passkey that does not open counts for
	// nothing; one made for another host name is orphaned.
	h.addUser("off", viewer, true)
	h.addPasskey("off", newSoftKey(t), "key")
	h.update("off", func(u *store.User) { u.Disabled = true })
	h.addUser("broken", viewer, true)
	h.update("broken", func(u *store.User) { u.Passkeys = append(u.Passkeys, store.Passkey{ID: "x", Data: "garbage"}) })
	h.addUser("gone", viewer, false)
	old := newSoftKey(t)
	old.rpID = "old.example.test"
	h.addPasskey("gone", old, "old host")

	st, err := h.svc.PasskeyHostStats(ctx)
	if err != nil || st.Here != 0 || st.Orphaned != 1 || !slices.Equal(st.Stranded, []string{"gone"}) {
		t.Fatalf("%+v %v", st, err)
	}
	h.svc.WarnOrphanedPasskeys(ctx)
	if !strings.Contains(logs.String(), "another host name") || !strings.Contains(logs.String(), "gone") {
		t.Fatalf("log %q", logs.String())
	}

	// With the accounts unreadable it says nothing more.
	before := logs.String()
	h.c4BWrap().onList = func() error { return errC4BBoom }
	if _, err := h.svc.PasskeyHostStats(ctx); err != errC4BBoom {
		t.Fatalf("%v", err)
	}
	h.svc.WarnOrphanedPasskeys(ctx)
	if logs.String() != before {
		t.Fatalf("logged for unreadable accounts: %q", strings.TrimPrefix(logs.String(), before))
	}
}

// --- promotion ------------------------------------------------------------

// c4BTables are access tables that a test changes between the two looks.
type c4BTables struct {
	mu      sync.Mutex
	byGroup map[string]kube.Rights
	unknown map[string]bool
}

func (tb *c4BTables) set(group string, r kube.Rights) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.byGroup[group] = r
}

func (tb *c4BTables) source() RightsSource {
	return func(context.Context) func(string, []string) kube.Rights {
		tb.mu.Lock()
		snap, unk := maps.Clone(tb.byGroup), maps.Clone(tb.unknown)
		tb.mu.Unlock()
		return func(name string, groups []string) kube.Rights {
			if unk[name] {
				return kube.Rights{Unknown: true}
			}
			var out kube.Rights
			for _, g := range groups {
				r := snap[g]
				out.Clusters = append(out.Clusters, r.Clusters...)
				out.Admin = append(out.Admin, r.Admin...)
				out.Wide = append(out.Wide, r.Wide...)
				out.Writes = append(out.Writes, r.Writes...)
			}
			return out
		}
	}
}

func c4BRights(clusters ...string) kube.Rights { return kube.Rights{Clusters: clusters} }

func c4BAdminRights(clusters ...string) kube.Rights {
	return kube.Rights{Clusters: clusters, Admin: clusters, Wide: clusters, Writes: clusters}
}

func c4BGroup(name string) []string { return []string{"k9w:t-" + name} }

func TestC4AuthB_WatchPromotionsSecuresWhoGainedRights(t *testing.T) {
	h := newHarness(t, nil)
	tb := &c4BTables{byGroup: map[string]kube.Rights{
		"k9w:t-caller":   c4BRights("prod"),
		"k9w:t-fw":       c4BRights("prod"),
		"k9w:t-esc":      c4BRights("prod"),
		"k9w:t-padmin":   c4BAdminRights("prod"),
		"k9w:t-padmin2":  c4BAdminRights("prod"),
		"k9w:t-prodplus": c4BRights("prod"),
	}, unknown: map[string]bool{"unk": true}}
	h.svc.SetRights(tb.source())
	for _, name := range []string{"caller", "fw", "plain", "esc", "emp", "padmin", "padmin2", "unk"} {
		h.addUser(name, c4BGroup(name), true)
	}
	for _, name := range []string{"pend", "bad"} {
		h.addUser(name, c4BGroup("stage"), false)
	}
	w := h.c4BWrap()
	w.onUpdate = func(name string) error {
		if name == "bad" {
			return errC4BBoom
		}
		return nil
	}
	sess := Session{Username: "caller", Groups: []string{"k9w:super-admin"}}
	req := httptest.NewRequest(http.MethodPatch, testOrigin+"/api/admin/x", nil)
	done := h.svc.WatchPromotions(req, sess)

	// The tables change: everyone gains something.
	tb.set("k9w:t-caller", kube.Rights{Clusters: []string{"prod", "stage"}})
	tb.set("k9w:t-stage", c4BRights("stage"))
	// A first right beyond a viewer's.
	tb.set("k9w:t-fw", kube.Rights{Clusters: []string{"prod"}, Writes: []string{"prod"}})
	// A viewer on a cluster that the administrator of prod does not manage.
	tb.set("k9w:t-esc", c4BRights("prod", "stage"))
	// Nothing before, a viewer on stage now (nobody that administers stage).
	tb.set("k9w:t-emp", c4BRights("stage"))
	// A viewer of prod: the administrator of prod still manages it.
	tb.set("k9w:t-plain", c4BRights("prod"))
	// An administrator that becomes one of another cluster too.
	tb.set("k9w:t-padmin2", c4BAdminRights("prod", "stage"))
	// Rights that could not be read before are read now.
	tb.set("k9w:t-unk", c4BRights("prod"))
	tb.mu.Lock()
	tb.unknown = nil
	tb.mu.Unlock()

	before := map[string]uint64{}
	for _, u := range h.mustList() {
		before[u.Username] = u.SessionEpoch
	}
	got := done()

	byName := map[string]PromotedLink{}
	for _, l := range got {
		byName[l.Username] = l
	}
	if len(got) != 2 || !byName["bad"].Failed || byName["pend"].URL == "" || byName["pend"].Hidden || byName["pend"].ExpiresAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	for _, name := range []string{"fw", "esc", "emp", "unk", "pend"} {
		if h.user(name).SessionEpoch <= before[name] {
			t.Errorf("%s: the sessions did not end", name)
		}
	}
	for _, name := range []string{"caller", "plain", "padmin", "padmin2", "bad"} {
		if h.user(name).SessionEpoch != before[name] {
			t.Errorf("%s: the sessions ended", name)
		}
	}
	if u := h.user("pend"); u.Enroll == nil || u.PasswordHash != "" {
		t.Fatalf("pend: %+v", u)
	}
	if n := len(h.events(audit.UserRevoke)); n != 5 {
		t.Errorf("%d session-ending audit lines, want 5 (four ended, one failed): %v", n, h.actions())
	}
	if last := h.events(audit.UserPasswd); len(last) != 1 || last[0].Name != "pend" || last[0].Detail != promotedDetail {
		t.Errorf("link audit lines: %+v", last)
	}
}

func TestC4AuthB_WatchPromotionsHidesALinkFromWhoCannotManage(t *testing.T) {
	h := newHarness(t, nil)
	tb := &c4BTables{byGroup: map[string]kube.Rights{"k9w:t-padmin": c4BAdminRights("prod")}}
	h.svc.SetRights(tb.source())
	h.addUser("padmin", c4BGroup("padmin"), true)
	h.addUser("hid", c4BGroup("stage"), false)
	sess := Session{Username: "padmin", Groups: c4BGroup("padmin")}
	done := h.svc.WatchPromotions(httptest.NewRequest(http.MethodPatch, testOrigin+"/api/admin/x", nil), sess)
	tb.set("k9w:t-stage", c4BRights("stage"))

	got := done()
	if len(got) != 1 || got[0].Username != "hid" || !got[0].Hidden || got[0].URL != "" {
		t.Fatalf("%+v", got)
	}
	if h.user("hid").Enroll == nil {
		t.Fatal("the account was not secured with a new link")
	}
}

func TestC4AuthB_WatchPromotionsNeedsTheTables(t *testing.T) {
	req := httptest.NewRequest(http.MethodPatch, testOrigin+"/api/admin/x", nil)
	sess := Session{Username: "root", Groups: []string{"k9w:super-admin"}}

	t.Run("not set", func(t *testing.T) {
		var logs c4BLog
		h := newHarness(t, func(o *Options) { o.Logger = logs.logger() })
		h.addUser("eve", viewer, false)
		if got := h.svc.WatchPromotions(req, sess)(); got != nil {
			t.Fatalf("%+v", got)
		}
		if !strings.Contains(logs.String(), "cannot tell which accounts gained rights") {
			t.Fatalf("log %q", logs.String())
		}
	})
	t.Run("accounts unreadable", func(t *testing.T) {
		var logs c4BLog
		h := newHarness(t, func(o *Options) { o.Logger = logs.logger() })
		h.svc.SetRights((&c4BTables{byGroup: map[string]kube.Rights{}}).source())
		done := h.svc.WatchPromotions(req, sess)
		h.c4BWrap().onList = func() error { return errC4BBoom }
		if got := done(); got != nil {
			t.Fatalf("%+v", got)
		}
		if !strings.Contains(logs.String(), "cannot tell which accounts gained rights") {
			t.Fatalf("log %q", logs.String())
		}
	})
}

func (h *harness) mustList() []store.User {
	h.t.Helper()
	us, err := h.users.List(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return us
}
