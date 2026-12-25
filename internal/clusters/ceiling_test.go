package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// lowPrivAPI is a fake API server whose credential may not impersonate: what it
// may do is rules per namespace ("*" for the rules bound cluster-wide, which
// every namespace has too).
type lowPrivAPI struct {
	srv *httptest.Server
	mu  sync.Mutex
	// rules per namespace; wide applies everywhere.
	wide        []kube.ResourceRule
	ns          map[string][]kube.ResourceRule
	namespaces  []string
	canList     bool
	impersonate bool
	fail        bool
	// revoked answers 401 to everything, as a revoked token gets.
	revoked bool
	reviews int
}

func newLowPrivAPI(t *testing.T) *lowPrivAPI {
	a := &lowPrivAPI{ns: map[string][]kube.ResourceRule{}}
	a.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Impersonate-User") != "" {
			t.Errorf("impersonation reached a low-privilege cluster: %s %s", r.Method, r.URL.Path)
		}
		if a.revoked {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Unauthorized","code":401,"message":"Unauthorized"}`)
			return
		}
		if a.fail && strings.Contains(r.URL.Path, "authorization") {
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"kind":"Status","code":500}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/version":
			io.WriteString(w, `{"gitVersion":"v1.33.2"}`)
		case "/readyz":
			io.WriteString(w, "ok")
		case "/apis/authentication.k8s.io/v1/selfsubjectreviews":
			io.WriteString(w, `{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview","status":{"userInfo":{"username":"system:serviceaccount:team-a:k9w-low"}}}`)
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			var in struct {
				Spec struct {
					ResourceAttributes struct{ Verb, Resource, Namespace string }
				}
			}
			_ = json.Unmarshal(body, &in)
			ra := in.Spec.ResourceAttributes
			ok := ra.Verb == "impersonate" && a.impersonate || ra.Verb == "list" && ra.Resource == "namespaces" && a.canList
			json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": ok}})
		case "/apis/authorization.k8s.io/v1/selfsubjectrulesreviews":
			a.reviews++
			var in struct{ Spec struct{ Namespace string } }
			_ = json.Unmarshal(body, &in)
			rules := append(slices.Clone(a.wide), a.ns[in.Spec.Namespace]...)
			json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"resourceRules": rules, "incomplete": false}})
		case "/api/v1/namespaces":
			items := []map[string]any{}
			for _, n := range a.namespaces {
				items = append(items, map[string]any{"metadata": map[string]any{"name": n}})
			}
			json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "NamespaceList", "metadata": map[string]any{}, "items": items})
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403}`)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *lowPrivAPI) set(fn func(a *lowPrivAPI)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(a)
}

func (a *lowPrivAPI) spec(id string) Spec {
	return Spec{ID: id, Server: a.srv.URL, CAData: string(pemOf(a.srv)), Token: "low-token"}
}

// The lab's set-up: edit in team-a, view in team-b, nothing in staging.
func labRights(a *lowPrivAPI) {
	a.wide = nil
	a.ns = map[string][]kube.ResourceRule{
		"team-a": kube.RoleRules(kube.LevelEditor),
		"team-b": kube.RoleRules(kube.LevelViewer),
	}
	a.namespaces = []string{"kube-system", "staging", "team-a", "team-b"}
	a.canList = true
}

func sharedRegistry(t *testing.T, a *lowPrivAPI) *Registry {
	t.Helper()
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist)})
	if _, err := r.Add(context.Background(), a.spec("low"), false); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEditRulesMatchTheManifest(t *testing.T) {
	var got []kube.ResourceRule
	for _, r := range EditRole().Rules {
		got = append(got, kube.ResourceRule{Verbs: r.Verbs, APIGroups: r.APIGroups, Resources: r.Resources})
	}
	if !reflect.DeepEqual(got, kube.EditRules) {
		t.Fatalf("kube.EditRules differ from the manifest's k9w-edit:\n%v\n%v", got, kube.EditRules)
	}
}

func TestSharedModeIsDetected(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	info, _ := r.AdminGet("low")
	if info.Mode != ModeShared || info.Ceiling == nil || !info.Ceiling.Known {
		t.Fatalf("mode %q, ceiling %+v", info.Mode, info.Ceiling)
	}
	c := info.Ceiling
	if c.Wide != "none" || !c.Listed || c.Hidden != 2 || c.Identity != "system:serviceaccount:team-a:k9w-low" {
		t.Fatalf("ceiling %+v", c)
	}
	want := []NamespaceCeiling{{Name: "team-a", Max: RoleEditor}, {Name: "team-b", Max: RoleViewer}}
	if len(c.Namespaces) != 2 || c.Namespaces[0].Name != want[0].Name || c.Namespaces[0].Max != want[0].Max || c.Namespaces[1].Max != want[1].Max {
		t.Fatalf("namespaces %+v", c.Namespaces)
	}
	if !strings.Contains(c.Namespaces[0].Reason, "secrets") {
		t.Fatalf("no reason why team-a is not admin: %q", c.Namespaces[0].Reason)
	}
	if !info.SharedIdentity || info.RBACStale {
		t.Fatalf("info: shared %v stale %v", info.SharedIdentity, info.RBACStale)
	}
	// The manifest offers no impersonation bindings.
	y, err := r.RBACManifest("low")
	if err != nil || strings.Contains(y, "k9w-impersonator\n") || strings.Contains(y, "kind: Group") || !strings.Contains(y, "SHARED-IDENTITY") {
		t.Fatalf("manifest:\n%s", y)
	}
	// A test says so too.
	res, err := r.Test(context.Background(), "low", Spec{})
	if err != nil || res.Mode != ModeShared || !slices.ContainsFunc(res.Warnings, func(w string) bool { return strings.Contains(w, "audit log") }) ||
		slices.ContainsFunc(res.Warnings, func(w string) bool { return strings.Contains(w, "until the manifest is applied") }) {
		t.Fatalf("test: %+v %v", res, err)
	}
}

func TestImpersonatingCredentialKeepsImpersonation(t *testing.T) {
	a := newLowPrivAPI(t)
	a.impersonate = true
	r := sharedRegistry(t, a)
	info, _ := r.AdminGet("low")
	if info.Mode != ModeImpersonation || info.Ceiling != nil || info.SharedIdentity {
		t.Fatalf("mode %q ceiling %+v", info.Mode, info.Ceiling)
	}
	// No ceiling: any row may be saved.
	if _, err := r.SetAccess(context.Background(), "low", []AccessEntry{ent(SubjectUser, "alice", RoleAdmin, "staging")}); err != nil {
		t.Fatal(err)
	}
}

func TestContextNamespaceWhenNamespacesCannotBeListed(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	a.canList = false
	r := sharedRegistry(t, a)
	_, c := r.Mode("low")
	// No context namespace in the spec: the ServiceAccount's own namespace.
	if c == nil || c.Listed || len(c.Namespaces) != 1 || c.Namespaces[0].Name != "team-a" || c.Namespaces[0].Max != RoleEditor {
		t.Fatalf("ceiling %+v", c)
	}
}

// TestCeilingRefusesRowsAbove: a new row above the ceiling is refused, for the
// whole table as for one row, and for a cluster admin's delegated rows too.
func TestCeilingRefusesRowsAbove(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	ctx := context.Background()
	for _, tt := range []struct {
		row AccessEntry
		ok  bool
	}{
		{ent(SubjectUser, "alice", RoleEditor, "team-a"), true},
		{ent(SubjectUser, "alice", RoleViewer, "team-a", "team-b"), true},
		{ent(SubjectUser, "alice", RoleEditor, "team-b"), false},
		{ent(SubjectUser, "alice", RoleAdmin, "team-a"), false},
		{ent(SubjectUser, "alice", RoleViewer, "staging"), false},
		{ent(SubjectUser, "alice", RoleViewer), false}, // all namespaces
		{ent(SubjectUser, "alice", RoleClusterAdmin), false},
		{ent(SubjectGroup, "ops", RoleCustom), false},
		{AccessEntry{Subject: SubjectUser, Name: "alice", Role: RoleEditor, Namespaces: []string{}, None: true}, true},
	} {
		_, err := r.SetAccess(ctx, "low", []AccessEntry{tt.row})
		var ce *CeilingError
		switch {
		case tt.ok && err != nil:
			t.Errorf("%+v refused: %v", tt.row, err)
		case !tt.ok && (!errors.As(err, &ce) || !errors.Is(err, ErrCeiling)):
			t.Errorf("%+v: %v, want a CeilingError", tt.row, err)
		}
		_, err = r.AddRow(ctx, "low", tt.row, false)
		if !tt.ok && !errors.As(err, &ce) {
			t.Errorf("AddRow %+v: %v", tt.row, err)
		}
		_, _ = r.SetAccess(ctx, "low", []AccessEntry{})
	}
	_, err := r.AddRow(ctx, "low", ent(SubjectUser, "bob", RoleEditor, "team-b"), true)
	var ce *CeilingError
	if !errors.As(err, &ce) || !strings.Contains(ce.Reason, "can only read in team-b") {
		t.Fatalf("delegated row: %v", err)
	}
}

// TestCeilingCapsAndMarks: rows saved under a higher ceiling stay when it drops,
// marked, and what they give is capped; nothing is rewritten.
func TestCeilingCapsAndMarks(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	ctx := context.Background()
	tab := []AccessEntry{ent(SubjectUser, "alice", RoleEditor, "team-a"), ent(SubjectUser, "bob", RoleViewer, "team-b")}
	if _, err := r.SetAccess(ctx, "low", tab); err != nil {
		t.Fatal(err)
	}
	told := make(chan string, 4)
	r.OnAccessChange(func(id string) { told <- id })
	resolve := func(user string) (Resolved, error) {
		return r.Resolve(kube.Identity{Username: user, Groups: []string{}, Cluster: "low"})
	}
	if res, err := resolve("alice"); err != nil || !slices.Equal(res.Identity.Groups, []string{kube.NSGroup("team-a", RoleEditor)}) {
		t.Fatalf("alice before: %v %v", res.Identity.Groups, err)
	}
	// The kubeconfig loses edit in team-a and all of team-b.
	a.set(func(a *lowPrivAPI) {
		a.ns["team-a"] = kube.RoleRules(kube.LevelViewer)
		delete(a.ns, "team-b")
	})
	if err := r.Recheck(ctx, "low"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-told:
	case <-time.After(2 * time.Second):
		t.Fatal("open sessions were not told")
	}
	res, err := resolve("alice")
	if err != nil || !slices.Equal(res.Identity.Groups, []string{kube.NSGroup("team-a", RoleViewer)}) || res.Grant.Role != RoleViewer {
		t.Fatalf("alice after: %v %+v %v", res.Identity.Groups, res.Grant, err)
	}
	if _, err := resolve("bob"); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("bob after (team-b hidden): %v", err)
	}
	info, _ := r.AdminGet("low")
	if !reflect.DeepEqual(info.Access[1:], tab) {
		t.Fatalf("the table was rewritten: %+v", info.Access)
	}
	if len(info.AccessExceeds) != len(info.Access) || !strings.Contains(info.AccessExceeds[1], "can only read in team-a") || !strings.Contains(info.AccessExceeds[2], "cannot read in team-b") {
		t.Fatalf("marks: %q", info.AccessExceeds)
	}
	// Saving the table as it is keeps the marked rows; a new row above is refused.
	if _, err := r.SetAccess(ctx, "low", tab); err != nil {
		t.Fatalf("saving the same table: %v", err)
	}
	if _, err := r.SetAccess(ctx, "low", append(slices.Clone(tab), ent(SubjectUser, "carol", RoleEditor, "team-a"))); !errors.Is(err, ErrCeiling) {
		t.Fatalf("a new row above the dropped ceiling: %v", err)
	}
}

// TestSuperAdminIsCapped: the implicit admin row of k9w:super-admin is capped
// like any row: a super-admin gets what the kubeconfig backs, per namespace.
func TestSuperAdminIsCapped(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	res, err := r.Resolve(kube.Identity{Username: "root", Groups: []string{AdminGroup}, Cluster: "low"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{kube.NSGroup("team-a", RoleEditor), kube.NSGroup("team-b", RoleViewer)}
	if !slices.Equal(res.Identity.Groups, want) || res.Grant.All {
		t.Fatalf("super-admin groups %v grant %+v", res.Identity.Groups, res.Grant)
	}
	info, _ := r.AdminGet("low")
	if info.AccessExceeds[0] == "" {
		t.Fatal("the implicit admin row is not marked")
	}
}

// TestUnknownCeilingGivesNothing: when the rights cannot be read on a
// shared-identity cluster, nobody has access, the super-admin included.
func TestUnknownCeilingGivesNothing(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	ctx := context.Background()
	if _, err := r.SetAccess(ctx, "low", []AccessEntry{ent(SubjectUser, "alice", RoleViewer, "team-a")}); err != nil {
		t.Fatal(err)
	}
	a.set(func(a *lowPrivAPI) { a.fail = true })
	_ = r.Recheck(ctx, "low")
	for _, id := range []kube.Identity{{Username: "alice", Groups: []string{}}, {Username: "root", Groups: []string{AdminGroup}}} {
		id.Cluster = "low"
		if _, err := r.Resolve(id); !errors.Is(err, ErrNoAccess) {
			t.Errorf("%s: %v, want no access", id.Username, err)
		}
	}
	if _, err := r.AddRow(ctx, "low", ent(SubjectUser, "bob", RoleViewer, "team-a"), false); !errors.Is(err, ErrCeiling) {
		t.Fatalf("a row while the ceiling is unknown: %v", err)
	}
	info, _ := r.AdminGet("low")
	if info.Mode != ModeShared || info.Ceiling.Known || info.Ceiling.Error == "" {
		t.Fatalf("info %+v %+v", info.Mode, info.Ceiling)
	}
}

// TestRefusedWriteRechecks: a write the cluster refuses asks for a reading.
func TestRefusedWriteRechecks(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	a.set(func(a *lowPrivAPI) { a.reviews = 0 })
	r.CeilingRefused("low")
	r.CeilingRefused("low") // within refusedGap: one reading
	deadline := time.Now().Add(3 * time.Second)
	for {
		a.mu.Lock()
		n := a.reviews
		a.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no reading after a refused write")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	a.mu.Lock()
	n := a.reviews
	a.mu.Unlock()
	// One reading: the cluster-wide probe and the 4 namespaces.
	if n > 5 {
		t.Fatalf("%d rules reviews: more than one reading", n)
	}
}

func TestCapTable(t *testing.T) {
	c := &Ceiling{Known: true, wide: kube.LevelViewer, ns: map[string]kube.Level{"team-a": kube.LevelAdmin, "team-b": kube.LevelEditor, "kube-system": kube.LevelAdmin, "dark": kube.LevelNone},
		Namespaces: []NamespaceCeiling{{Name: "kube-system"}, {Name: "team-a"}, {Name: "team-b"}}}
	excluded := func(ns string) bool { return ns == "kube-system" }
	got := capTable([]AccessEntry{
		ent(SubjectUser, "e", RoleEditor),
		ent(SubjectUser, "ca", RoleClusterAdmin),
		ent(SubjectUser, "d", RoleEditor, "dark"),
		ent(SubjectGroup, "ops", RoleCustom),
	}, c, excluded)
	byName := map[string][]string{}
	for _, e := range got {
		if e.None {
			continue
		}
		byName[e.Name] = append(byName[e.Name], e.Role+"@"+nsList(e.Namespaces))
	}
	if !slices.Equal(byName["e"], []string{"viewer@all namespaces", "editor@kube-system", "editor@team-a", "editor@team-b"}) {
		t.Errorf("editor on all namespaces: %v", byName["e"])
	}
	if !slices.Equal(byName["ca"], []string{"viewer@all namespaces", "admin@team-a", "editor@team-b"}) {
		t.Errorf("cluster admin (never kube-system): %v", byName["ca"])
	}
	if byName["d"] != nil || byName["ops"] != nil {
		t.Errorf("a hidden namespace or a custom row gave something: %v %v", byName["d"], byName["ops"])
	}
	// The super-admin's implicit row is capped too, never added back by Compute.
	g := Compute(got, "root", []string{AdminGroup}, allowlist)
	if slices.Contains(g.Groups, "k9w:admin") || slices.Contains(g.Groups, kube.ClusterAdminGroup) {
		t.Errorf("super-admin groups %v", g.Groups)
	}
	if g := Compute(capTable(nil, nil, nil), "root", []string{AdminGroup}, allowlist); !g.None() {
		t.Errorf("unknown ceiling gave %v", g.Groups)
	}
}
