package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

func getUserStats(t *testing.T, c *client, query string) (resp, stats.UserResult) {
	t.Helper()
	r := c.do(http.MethodGet, "/api/auth/stats"+query, "")
	var out stats.UserResult
	_ = json.Unmarshal(r.body, &out)
	return r, out
}

func TestUserStatsIsolationRolesAndRecreatedAccount(t *testing.T) {
	for _, mode := range []string{"file", "memory"} {
		t.Run(mode, func(t *testing.T) {
			var e *env
			var webhookHost string
			if mode == "file" {
				e = newEnv(t, "--users-file", filepath.Join(t.TempDir(), "users.json"))
			} else {
				hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				}))
				t.Cleanup(hook.Close)
				webhookHost = strings.TrimPrefix(hook.URL, "http://")
				e = newClusterEnv(t, "--audit-webhook-url", hook.URL+"/secret-path")
			}

			admin := adminClient(t, e)
			e.addUser("alice", "k9w:viewer")
			e.addUser("bob", "k9w:viewer")

			// Unauthenticated & wrong method.
			anon := e.client()
			expect(t, anon.do(http.MethodGet, "/api/auth/stats", ""), 401, "unauthenticated")
			rMethod := anon.do(http.MethodPost, "/api/auth/stats", `{}`)
			expect(t, rMethod, 405, "method_not_allowed")
			if rMethod.header.Get("Allow") != http.MethodGet {
				t.Fatalf("Allow = %q, want GET", rMethod.header.Get("Allow"))
			}

			// First lifecycle of alice: enroll, record events, then delete & recreate alice.
			e.clock.Advance(time.Minute)
			aliceOld := e.client()
			aliceOld.enroll("alice")
			e.clock.Advance(time.Minute)
			e.app.Audit.Record(audit.Event{
				Time: e.clock.Now(), User: "alice", SourceIP: netip.MustParseAddr("198.51.100.1"),
				Action: audit.SecretReveal, Resource: "v1/secrets", Namespace: "prod", Name: "old-secret",
				Outcome: audit.Success,
			})
			e.clock.Advance(time.Minute)
			if r := admin.do(http.MethodDelete, "/api/admin/users/alice", ""); r.status != http.StatusNoContent {
				t.Fatalf("delete alice: %d %s", r.status, r.body)
			}
			e.clock.Advance(time.Minute)
			if r := admin.post("/api/admin/users", `{"username":"alice","groups":["k9w:viewer"]}`); r.status != http.StatusCreated {
				t.Fatalf("recreate alice: %d %s", r.status, r.body)
			}
			e.clock.Advance(time.Minute)
			e.update("alice", func(u *store.User) {
				h, _ := auth.HashPassword(testPassword, cheap)
				u.PasswordHash = h
				u.Enroll = nil
			})
			e.expire()
			alice := e.client()
			alice.enroll("alice")

			// Bob has lots of activity that must NEVER appear in alice's stats.
			e.clock.Advance(time.Minute)
			bob := e.client()
			bob.enroll("bob")
			for _, ev := range []audit.Event{
				{User: "bob", Action: audit.ObjectDelete, Outcome: audit.Success},
				{User: "bob", Action: audit.SecretReveal, Outcome: audit.Success},
				{User: "bob", Action: audit.ExecStart, Outcome: audit.Success},
				{User: "bob", Action: audit.PortForward, Outcome: audit.Success},
				{User: "bob", Action: audit.AITurn, Outcome: audit.Success},
				{User: "bob", Action: audit.Login, Outcome: audit.Failure},
			} {
				e.clock.Advance(time.Second)
				ev.Time = e.clock.Now()
				e.app.Audit.Record(ev)
			}

			// A cluster admin also gets only own stats.
			e.addUser("cadmin", "k9w:viewer")
			if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
				{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
				{Subject: clusters.SubjectGroup, Name: "k9w:viewer", Role: clusters.RoleViewer},
				{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin},
			}); err != nil {
				t.Fatal(err)
			}
			e.clock.Advance(time.Minute)
			cadmin := e.client()
			cadmin.enroll("cadmin")

			// Admin acting on alice must NOT count as alice's own action.
			e.clock.Advance(time.Minute)
			e.app.Audit.Record(audit.Event{
				Time: e.clock.Now(), User: "root", Action: audit.UserGroups, Resource: "users", Name: "alice", Outcome: audit.Success,
			})

			// Alice performs her own events.
			for _, ev := range []audit.Event{
				{User: "alice", Action: audit.Login, Outcome: audit.Failure},
				{User: "alice", Action: audit.ObjectApply, Outcome: audit.Success},
				{User: "alice", Action: audit.ObjectApply, Outcome: audit.Success},
				{User: "alice", Action: audit.ObjectScale, Outcome: audit.Success},
				{User: "alice", Action: audit.SecretReveal, Outcome: audit.Success},
				{User: "alice", Action: audit.ExecStart, Outcome: audit.Success},
				{User: "alice", Action: audit.PortForward, Outcome: audit.Success, Detail: "id=pf1"},
				{User: "alice", Action: audit.PortForward, Outcome: audit.Success, Detail: "op=stop id=pf1"},
				{User: "alice", Action: audit.AITurn, Outcome: audit.Success},
			} {
				e.clock.Advance(time.Second)
				ev.Time = e.clock.Now()
				e.app.Audit.Record(ev)
			}

			// Unknown query parameters (including any username/user param) are refused with 400.
			for _, c := range []*client{alice, cadmin, admin} {
				for _, bad := range []string{
					"?user=bob",
					"?username=bob",
					"?account=bob",
					"?cluster=default",
					"?range=1y",
					"?range=24h&range=7d",
					"?range=%zz",
				} {
					expect(t, c.do(http.MethodGet, "/api/auth/stats"+bad, ""), 400, "bad_request")
				}
			}

			// Fetch alice's stats (default 7d).
			r, out := getUserStats(t, alice, "")
			if r.status != http.StatusOK {
				t.Fatalf("alice stats: %d %s", r.status, r.body)
			}
			if r.header.Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q", r.header.Get("Cache-Control"))
			}
			if out.Range != "7d" || out.Step != "day" || len(out.Points) != 7 || out.Source != mode {
				t.Fatalf("shape: range=%s step=%s pts=%d src=%s", out.Range, out.Step, len(out.Points), out.Source)
			}
			if mode == "memory" && out.Since == "" {
				t.Fatalf("missing since in memory mode: %s", r.body)
			}
			rawMap := r.json()
			for _, forbidden := range []string{"webhook", "cluster", "replica", "replicas"} {
				if _, exists := rawMap[forbidden]; exists {
					t.Fatalf("forbidden key %q in user stats: %s", forbidden, r.body)
				}
			}
			if webhookHost != "" && strings.Contains(string(r.body), webhookHost) {
				t.Fatalf("webhook host leaked: %s", r.body)
			}

			// Alice should see ONLY her own recreated-account events (1 enroll login + 1 failed login, 3 writes, 1 secret, 1 exec, 1 pf, 1 AI).
			if out.Totals.LoginsOK != 1 || out.Totals.LoginsFailed != 1 || out.Totals.Writes != 3 ||
				out.Totals.SecretReveals != 1 || out.Totals.Execs != 1 || out.Totals.PortForwards != 1 || out.Totals.AIQuestions != 1 {
				t.Fatalf("alice totals = %+v (body: %s)", out.Totals, r.body)
			}
			if len(out.Writes) != 2 || out.Writes[0] != (stats.Count{Name: "apply", Count: 2}) || out.Writes[1] != (stats.Count{Name: "scale", Count: 1}) {
				t.Fatalf("alice writes = %+v", out.Writes)
			}

			// 24h and 30d work for viewer, cluster admin, and super-admin.
			r24, out24 := getUserStats(t, alice, "?range=24h")
			if r24.status != http.StatusOK || out24.Step != "hour" || len(out24.Points) != 24 {
				t.Fatalf("24h: %d step=%s pts=%d", r24.status, out24.Step, len(out24.Points))
			}
			r30, out30 := getUserStats(t, cadmin, "?range=30d")
			if r30.status != http.StatusOK || out30.Step != "day" || len(out30.Points) != 30 {
				t.Fatalf("cadmin 30d: %d step=%s pts=%d", r30.status, out30.Step, len(out30.Points))
			}
			// Cluster admin never sees alice's or bob's writes/secrets/AI.
			if out30.Totals.Writes != 0 || out30.Totals.SecretReveals != 0 || out30.Totals.AIQuestions != 0 {
				t.Fatalf("cadmin leaked foreign counts: %+v", out30.Totals)
			}
		})
	}
}

func TestUserStatsReturns501WhenNothingReadable(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	alice.enroll("alice")
	expect(t, alice.do(http.MethodGet, "/api/auth/stats", ""), http.StatusNotImplemented, "audit_unavailable")
}

func TestUserStatsSharesRateLimitWithActivity(t *testing.T) {
	e := newEnv(t, "--users-file", filepath.Join(t.TempDir(), "users.json"))
	e.addUser("ann", "k9w:viewer")
	ann := e.client()
	ann.enroll("ann")
	for range activityPerMinute {
		r, _ := getUserStats(t, ann, "?range=24h")
		expect(t, r, http.StatusOK, "")
	}
	r, _ := getUserStats(t, ann, "?range=24h")
	expect(t, r, http.StatusTooManyRequests, "rate_limited")
	if r.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// Shared limiter blocks /api/auth/activity too.
	expect(t, ann.do(http.MethodGet, "/api/auth/activity", ""), http.StatusTooManyRequests, "rate_limited")
}

func TestUserEntriesPagingTruncationAndErrors(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// Read error propagates.
	if _, _, err := userEntries(func(audit.Query) ([]audit.Entry, bool, error) {
		return nil, false, errors.New("boom")
	}, "alice", now.Add(-time.Hour), 5); err == nil {
		t.Fatal("expected read error")
	}

	// Multi-page read skips bad timestamps and truncates cleanly at limit.
	calls := 0
	got, truncated, err := userEntries(func(q audit.Query) ([]audit.Entry, bool, error) {
		calls++
		if calls == 1 {
			return []audit.Entry{
				{Time: now.Add(-time.Minute).Format(time.RFC3339Nano), User: "alice", Action: "apply", Outcome: "success"},
				{Time: "not-a-time", User: "alice", Action: "apply", Outcome: "success"},
				{Time: now.Add(-2 * time.Minute).Format(time.RFC3339Nano), User: "alice", Action: "apply", Outcome: "success"},
			}, true, nil
		}
		return []audit.Entry{
			{Time: now.Add(-3 * time.Minute).Format(time.RFC3339Nano), User: "alice", Action: "apply", Outcome: "success"},
			{Time: now.Add(-4 * time.Minute).Format(time.RFC3339Nano), User: "alice", Action: "apply", Outcome: "success"},
		}, false, nil
	}, "alice", now.Add(-time.Hour), 3)
	if err != nil || !truncated || len(got) != 3 || calls != 2 {
		t.Fatalf("got=%d truncated=%v calls=%d err=%v", len(got), truncated, calls, err)
	}

	// Handler surfaces read failure as 500 audit_unavailable and handles cancelled context while waiting for a read slot.
	e := newClusterEnv(t)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	alice.enroll("alice")

	// Direct unit check on activityDeps error branches (read error & canceled context).
	deps := &activityDeps{
		svc:   e.app.Auth,
		read:  func(audit.Query) ([]audit.Entry, bool, error) { return nil, false, errors.New("disk") },
		meta:  map[string]any{"source": "file"},
		now:   e.clock.Now,
		limit: newNetLimiter(10, time.Minute),
		reads: make(chan struct{}, 1),
	}
	req := httptest.NewRequest(http.MethodGet, e.origin+"/api/auth/stats?range=7d", nil)
	req.AddCookie(&http.Cookie{Name: e.cookieName(), Value: alice.cookie})
	rec := httptest.NewRecorder()
	deps.userStats(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("read error status = %d, want 500", rec.Code)
	}

	// Fill read slot and cancel context to cover acquire wait cancellation.
	deps.reads <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req2 := httptest.NewRequest(http.MethodGet, e.origin+"/api/auth/stats?range=7d", nil).WithContext(ctx)
	req2.AddCookie(&http.Cookie{Name: e.cookieName(), Value: alice.cookie})
	rec2 := httptest.NewRecorder()
	deps.userStats(rec2, req2)
	<-deps.reads
}
