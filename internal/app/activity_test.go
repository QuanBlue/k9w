package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

type activityResp struct {
	Events []audit.Entry `json:"events"`
	More   bool          `json:"more"`
	Source string        `json:"source"`
	Since  string        `json:"since"`
}

func getActivity(t *testing.T, c *client, query string) (resp, activityResp) {
	t.Helper()
	r := c.do(http.MethodGet, "/api/auth/activity"+query, "")
	var out activityResp
	_ = json.Unmarshal(r.body, &out)
	return r, out
}

func TestActivityAuthParamsRedactionAndRecreatedAccount(t *testing.T) {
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
			expect(t, anon.do(http.MethodGet, "/api/auth/activity", ""), 401, "unauthenticated")
			rMethod := anon.do(http.MethodPost, "/api/auth/activity", `{}`)
			expect(t, rMethod, 405, "method_not_allowed")
			if rMethod.header.Get("Allow") != http.MethodGet {
				t.Fatalf("Allow = %q, want GET", rMethod.header.Get("Allow"))
			}

			// First lifecycle of alice: enroll, record an event, then admin deletes & recreates alice.
			e.clock.Advance(time.Minute)
			aliceOld := e.client()
			aliceOld.enroll("alice")
			e.clock.Advance(time.Minute)
			e.app.Audit.Record(audit.Event{
				Time: e.clock.Now(), User: "alice", SourceIP: netip.MustParseAddr("198.51.100.1"),
				Action: audit.SecretReveal, Resource: "v1/secrets", Namespace: "prod", Name: "old-secret",
				Outcome: audit.Success, Detail: "cluster=default",
			})
			e.clock.Advance(time.Minute)
			if r := admin.do(http.MethodDelete, "/api/admin/users/alice", ""); r.status != http.StatusNoContent {
				t.Fatalf("delete alice: %d %s", r.status, r.body)
			}
			e.clock.Advance(time.Minute)
			// Recreate alice via admin API (writes user_add success).
			rAdd := admin.post("/api/admin/users", `{"username":"alice","groups":["k9w:viewer"]}`)
			if rAdd.status != http.StatusCreated {
				t.Fatalf("recreate alice: %d %s", rAdd.status, rAdd.body)
			}
			// Complete enrollment for the recreated alice by setting a password in store + enrolling TOTP.
			e.clock.Advance(time.Minute)
			e.update("alice", func(u *store.User) {
				h, _ := auth.HashPassword(testPassword, cheap)
				u.PasswordHash = h
				u.Enroll = nil
			})
			e.expire()
			alice := e.client()
			alice.enroll("alice")

			// Bob logs in and has events of his own (alice must never see them).
			e.clock.Advance(time.Minute)
			bob := e.client()
			bob.enroll("bob")

			// A cluster admin also gets 400 on foreign params and sees only own events.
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

			// Admin acts on alice (unlock -> Resource="users", Name="alice", User="root", with IP & Detail).
			e.clock.Advance(time.Minute)
			e.app.Audit.Record(audit.Event{
				Time: e.clock.Now(), User: "root", SourceIP: netip.MustParseAddr("203.0.113.99"),
				Action: audit.UserGroups, Resource: "users", Name: "alice", Outcome: audit.Success,
				Detail: "groups=k9w:viewer reason=admin_note",
			})
			// Alice does her own action with IP & Detail (must be preserved).
			e.clock.Advance(time.Minute)
			e.app.Audit.Record(audit.Event{
				Time: e.clock.Now(), User: "alice", SourceIP: netip.MustParseAddr("198.51.100.42"),
				Action: audit.ObjectApply, Resource: "v1/configmaps", Namespace: "default", Name: "my-cfg",
				Outcome: audit.Success, Detail: "cluster=default",
			})

			// Unknown query parameters are refused with 400 for viewer, cluster admin, and super-admin.
			for _, c := range []*client{alice, cadmin, admin} {
				for _, bad := range []string{
					"?user=bob",
					"?account=bob",
					"?q=secret",
					"?action=login",
					"?outcome=success",
					"?ip=127.0.0.1",
					"?limit=0",
					"?limit=-5",
					"?limit=abc",
					"?limit=1&limit=2",
					"?before=not-a-time",
					"?before=2026-01-01T00:00:00Z&before=2026-01-02T00:00:00Z",
				} {
					expect(t, c.do(http.MethodGet, "/api/auth/activity"+bad, ""), 400, "bad_request")
				}
			}

			// Cluster admin calling /api/auth/activity sees only own events, never alice or bob.
			rc, cOut := getActivity(t, cadmin, "")
			if rc.status != http.StatusOK || len(cOut.Events) == 0 {
				t.Fatalf("cadmin activity: %d %s", rc.status, rc.body)
			}
			for _, ev := range cOut.Events {
				if ev.User != "cadmin" && !(ev.Resource == "users" && ev.Name == "cadmin") {
					t.Fatalf("cadmin saw unrelated event: %+v", ev)
				}
			}

			// Fetch alice's activity.
			r, out := getActivity(t, alice, "")
			if r.status != http.StatusOK {
				t.Fatalf("activity: %d %s", r.status, r.body)
			}
			if r.header.Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q", r.header.Get("Cache-Control"))
			}
			if out.Source != mode {
				t.Fatalf("source = %q, want %q", out.Source, mode)
			}
			// Response must contain only {events, more, source, since?} — NEVER webhook, cluster, replica, replicas.
			rawMap := r.json()
			for _, forbidden := range []string{"webhook", "cluster", "replica", "replicas"} {
				if _, exists := rawMap[forbidden]; exists {
					t.Fatalf("forbidden key %q in activity response: %s", forbidden, r.body)
				}
			}
			if webhookHost != "" {
				// Prove webhook IS configured on /api/admin/audit, yet never exposed on /api/auth/activity.
				if admHook, _ := admin.do(http.MethodGet, "/api/admin/audit?limit=1", "").json()["webhook"].(string); admHook != webhookHost {
					t.Fatalf("admin audit webhook = %q, want %q", admHook, webhookHost)
				}
				if strings.Contains(string(r.body), webhookHost) {
					t.Fatalf("webhook host leaked in activity response: %s", r.body)
				}
			}
			if mode == "memory" {
				if _, err := time.Parse(time.RFC3339, out.Since); err != nil {
					t.Fatalf("bad since %q: %v", out.Since, err)
				}
			} else if _, hasSince := rawMap["since"]; hasSince {
				t.Fatalf("unexpected since in file mode: %s", r.body)
			}

			// Check visibility, redaction, and old-lifecycle hiding.
			var sawOwn, sawAdminGroups, sawUserAdd bool
			var userAddTime string
			for _, ev := range out.Events {
				if ev.User == "bob" || ev.Name == "old-secret" || ev.Action == audit.UserDelete.String() {
					t.Fatalf("leaked foreign or pre-recreation event: %+v", ev)
				}
				if ev.User == "alice" && ev.Action == audit.ObjectApply.String() {
					sawOwn = true
					if ev.SourceIP != "198.51.100.42" || ev.Detail != "cluster=default" {
						t.Fatalf("own event redacted unexpectedly: %+v", ev)
					}
				}
				if ev.User == "root" && ev.Action == audit.UserGroups.String() {
					sawAdminGroups = true
					if ev.SourceIP != "" || ev.Detail != "" {
						t.Fatalf("admin event leaked sourceIP or detail: %+v", ev)
					}
				}
				if ev.User == "root" && ev.Action == audit.UserAdd.String() && ev.Name == "alice" {
					sawUserAdd = true
					userAddTime = ev.Time
					if ev.SourceIP != "" || ev.Detail != "" {
						t.Fatalf("user_add event leaked sourceIP or detail: %+v", ev)
					}
				}
			}
			if !sawOwn || !sawAdminGroups || !sawUserAdd {
				t.Fatalf("missing expected events (own=%v adminGroups=%v userAdd=%v): %+v", sawOwn, sawAdminGroups, sawUserAdd, out.Events)
			}

			// Paging with limit=2 walks the exact same set and stops at user_add without leaking old events.
			var paged []string
			var before string
			for {
				q := "?limit=2"
				if before != "" {
					q += "&before=" + before
				}
				pr, pOut := getActivity(t, alice, q)
				if pr.status != http.StatusOK {
					t.Fatalf("page %s: %d %s", q, pr.status, pr.body)
				}
				for _, ev := range pOut.Events {
					if ev.Name == "old-secret" || ev.Action == audit.UserDelete.String() {
						t.Fatalf("page leaked old event: %+v", ev)
					}
					paged = append(paged, ev.Time+":"+ev.Action)
				}
				if !pOut.More {
					break
				}
				before = pOut.Events[len(pOut.Events)-1].Time
			}
			var want []string
			for _, ev := range out.Events {
				want = append(want, ev.Time+":"+ev.Action)
			}
			if !slices.Equal(paged, want) {
				t.Fatalf("paged %v != full %v", paged, want)
			}

			// Crafted before at user_add timestamp must return [] with more=false (never old events).
			cr, cOut := getActivity(t, alice, "?before="+userAddTime)
			if cr.status != http.StatusOK || len(cOut.Events) != 0 || cOut.More {
				t.Fatalf("crafted before leaked: status=%d events=%v more=%v", cr.status, cOut.Events, cOut.More)
			}
			if !strings.Contains(string(cr.body), `"events":[]`) {
				t.Fatalf("empty events not serialized as []: %s", cr.body)
			}
		})
	}
}

func TestActivityLimitCappedAt200(t *testing.T) {
	e := newClusterEnv(t)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	alice.enroll("alice")

	// The test clock may be half a minute behind the store's, which says when the account was made.
	e.clock.Advance(time.Minute)
	for i := range 220 {
		e.clock.Advance(time.Second)
		e.app.Audit.Record(audit.Event{
			Time: e.clock.Now(), User: "alice", Action: audit.LogRead,
			Resource: "v1/pods", Namespace: "default", Name: "web", Outcome: audit.Success,
			Detail: "n=" + strings.Repeat("x", i%3+1),
		})
	}
	r, out := getActivity(t, alice, "?limit=500")
	if r.status != http.StatusOK {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if len(out.Events) != 200 || !out.More {
		t.Fatalf("got %d events more=%v, want 200 more=true", len(out.Events), out.More)
	}
}

func TestActivityReturns501WhenNothingReadable(t *testing.T) {
	// newEnv points --users-file at /unused/users.json so no audit file is opened
	// and local mode uses no in-memory ring -> nothing readable -> 501.
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	alice.enroll("alice")

	expect(t, alice.do(http.MethodGet, "/api/auth/activity", ""), http.StatusNotImplemented, "audit_unavailable")
}

// An account made without an audit line here (the command line, another pod)
// does not see what an earlier account of the same name did.
func TestActivityHidesAnEarlierAccountWithoutItsCreationInTheLog(t *testing.T) {
	for _, mode := range []string{"file", "memory"} {
		t.Run(mode, func(t *testing.T) {
			var e *env
			if mode == "file" {
				e = newEnv(t, "--users-file", filepath.Join(t.TempDir(), "users.json"))
			} else {
				e = newClusterEnv(t)
			}
			e.app.Audit.Record(audit.Event{
				Time: e.clock.Now().Add(-time.Hour), User: "carol", SourceIP: netip.MustParseAddr("198.51.100.7"),
				Action: audit.SecretReveal, Resource: "v1/secrets", Namespace: "prod", Name: "earlier-secret", Outcome: audit.Success,
			})
			e.addUser("carol", "k9w:viewer")
			e.clock.Advance(2 * time.Minute)
			c := e.client()
			c.enroll("carol")
			r, out := getActivity(t, c, "")
			expect(t, r, http.StatusOK, "")
			if len(out.Events) == 0 || strings.Contains(string(r.body), "earlier-secret") || strings.Contains(string(r.body), "198.51.100.7") {
				t.Fatalf("events of the earlier account: %s", r.body)
			}
		})
	}
}

func TestActivityIsRateLimitedPerAccount(t *testing.T) {
	e := newEnv(t, "--users-file", filepath.Join(t.TempDir(), "users.json"))
	e.addUser("ann", "k9w:viewer")
	e.addUser("ben", "k9w:viewer")
	ann, ben := e.client(), e.client()
	ann.enroll("ann")
	ben.enroll("ben")
	for range activityPerMinute {
		r, _ := getActivity(t, ann, "")
		expect(t, r, http.StatusOK, "")
	}
	r, _ := getActivity(t, ann, "")
	expect(t, r, http.StatusTooManyRequests, "rate_limited")
	if r.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	r, _ = getActivity(t, ben, "")
	expect(t, r, http.StatusOK, "")
}
