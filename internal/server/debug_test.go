package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
	"github.com/QuanBlue/k9w/internal/ws"
)

func TestMeDebugFeature(t *testing.T) {
	type meDebug struct {
		Enabled       bool                `json:"enabled"`
		Node          bool                `json:"node"`
		NodeNamespace string              `json:"nodeNamespace"`
		Images        []config.DebugImage `json:"images"`
		Profiles      []string            `json:"profiles"`
	}
	type meResp struct {
		Features struct {
			Exec  bool    `json:"exec"`
			Debug meDebug `json:"debug"`
		} `json:"features"`
	}

	readMe := func(t *testing.T, s *Server, cluster string) meResp {
		t.Helper()
		path := "/api/me"
		if cluster != "" {
			path += "?cluster=" + cluster
		}
		req := httptest.NewRequest(http.MethodGet, s.cfg.ExternalURL.String()+path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		var out meResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("exec off disables debug even when feature-debug is on", func(t *testing.T) {
		api := newWriteAPI(t)
		e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &kube.Identity{Username: "alice", Groups: []string{roles.SuperAdmin}}},
			nil, "--feature-debug=true", "--debug-node-enabled=true")
		me := readMe(t, e.s, "")
		if me.Features.Debug.Enabled || me.Features.Debug.Node {
			t.Fatalf("debug should be off when exec is off: %+v", me.Features.Debug)
		}
	})

	t.Run("feature-debug off disables node debug even when cluster debug and node debug are on", func(t *testing.T) {
		api := newWriteAPI(t)
		liveFeat := config.Features{Exec: true, Debug: false}
		e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &kube.Identity{Username: "alice", Groups: []string{roles.SuperAdmin}}},
			func(o *Options) {
				o.FeaturesFn = func() config.Features { return liveFeat }
				o.ClusterDebugFn = func(string) ws.ClusterDebug {
					return ws.ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "ops"}
				}
			},
			"--feature-exec=true", "--feature-debug=false", "--debug-node-enabled=true")
		me := readMe(t, e.s, "")
		if me.Features.Debug.Enabled || me.Features.Debug.Node {
			t.Fatalf("node debug must be off when feature-debug is off: %+v", me.Features.Debug)
		}
		liveFeat.Debug = true
		meOn := readMe(t, e.s, "")
		if !meOn.Features.Debug.Enabled || !meOn.Features.Debug.Node || meOn.Features.Debug.NodeNamespace != "ops" {
			t.Fatalf("node debug should turn on when feature-debug flips on: %+v", meOn.Features.Debug)
		}
	})

	t.Run("images and sysadmin profile", func(t *testing.T) {
		api := newWriteAPI(t)
		e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}},
			func(o *Options) {
				o.ClusterDebugFn = func(string) ws.ClusterDebug {
					return ws.ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "default"}
				}
			},
			"--feature-exec=true",
			"--feature-debug=true",
			`--debug-images=[{"image":"busybox:1.36","description":"shell tools"},{"image":"alpine:3.21","description":"apk"}]`,
			"--debug-sysadmin-profile=true",
			"--debug-node-enabled=true",
		)
		me := readMe(t, e.s, "")
		d := me.Features.Debug
		if !d.Enabled || d.Node {
			t.Fatalf("unexpected debug info for editor: %+v", d)
		}
		wantImgs := []config.DebugImage{
			{Image: "busybox:1.36", Description: "shell tools"},
			{Image: "alpine:3.21", Description: "apk"},
		}
		if !slices.Equal(d.Images, wantImgs) {
			t.Fatalf("images = %+v, want %+v", d.Images, wantImgs)
		}
		if !slices.Equal(d.Profiles, []string{"general", "baseline", "restricted", "netadmin", "sysadmin"}) {
			t.Fatalf("profiles = %v", d.Profiles)
		}
	})

	t.Run("node debug per user role", func(t *testing.T) {
		api := newWriteAPI(t)
		for name, tc := range map[string]struct {
			id       kube.Identity
			wantNode bool
		}{
			"dev mode":      {kube.DevIdentity(), true},
			"k9w:super":     {kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}, true},
			"k9w:editor":    {kube.Identity{Username: "ed", Groups: []string{"k9w:editor"}}, false},
			"k9w:viewer":    {kube.Identity{Username: "vw", Groups: []string{"k9w:viewer"}}, false},
			"ns-admin only": {kube.Identity{Username: "na", Groups: []string{"k9w:ns:app:admin"}}, false},
		} {
			t.Run(name, func(t *testing.T) {
				id := tc.id
				var a *writeAuth
				var mod func(*Options)
				if !id.Dev {
					a = &writeAuth{id: &id}
					mod = func(o *Options) {
						o.ClusterDebugFn = func(string) ws.ClusterDebug {
							return ws.ClusterDebug{Enabled: true, NodeEnabled: true, NodeNamespace: "default"}
						}
					}
				}
				e := newEnvWith(t, api.srv.URL, id.Dev, a, mod,
					"--feature-exec=true", "--feature-debug=true", "--debug-node-enabled=true")
				me := readMe(t, e.s, "")
				if me.Features.Debug.Node != tc.wantNode {
					t.Fatalf("node = %v, want %v (debug=%+v)", me.Features.Debug.Node, tc.wantNode, me.Features.Debug)
				}
				if slices.Contains(me.Features.Debug.Profiles, "sysadmin") {
					t.Fatalf("sysadmin should not be listed by default: %v", me.Features.Debug.Profiles)
				}
			})
		}

		// Live ClusterDebugFn and DebugFn reflect dynamic changes without restart.
		live := config.DefaultDebug()
		liveCluster := ws.ClusterDebug{Enabled: true, NodeEnabled: false, NodeNamespace: "ops"}
		e := newEnvWith(t, api.srv.URL, true, nil, func(o *Options) {
			o.DebugFn = func() config.Debug { return live }
			o.ClusterDebugFn = func(string) ws.ClusterDebug { return liveCluster }
		}, "--feature-exec=true", "--feature-debug=true")
		if me := readMe(t, e.s, ""); !me.Features.Debug.Enabled || me.Features.Debug.Node {
			t.Fatalf("expected enabled=true node=false initially, got %+v", me.Features.Debug)
		}
		liveCluster.NodeEnabled = true
		live.SysadminProfile = true
		me := readMe(t, e.s, "")
		if !me.Features.Debug.Node || me.Features.Debug.NodeNamespace != "ops" || !slices.Contains(me.Features.Debug.Profiles, "sysadmin") {
			t.Fatalf("live update not reflected: %+v", me.Features.Debug)
		}
	})

	t.Run("per-cluster effective rules matrix across clusters", func(t *testing.T) {
		e := newScopeEnvWith(t, kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}, nil, func(o *Options) {
			o.Config.Features.Exec = true
			o.Config.Features.Debug = true
		})
		// ops: debug on + node on (ns="ops-dbg"); prod: debug on + node off; default: debug off (even with node on).
		if _, err := e.reg.SetDebug(context.Background(), "ops", clusters.DebugConfig{Enabled: true, NodeEnabled: true, NodeNamespace: "ops-dbg"}, "root"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.reg.SetDebug(context.Background(), "prod", clusters.DebugConfig{Enabled: true, NodeEnabled: false, NodeNamespace: "default"}, "root"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.reg.SetDebug(context.Background(), clusters.DefaultID, clusters.DebugConfig{Enabled: false, NodeEnabled: true, NodeNamespace: "default"}, "root"); err != nil {
			t.Fatal(err)
		}

		meOps := readMe(t, e.s, "ops").Features.Debug
		if !meOps.Enabled || !meOps.Node || meOps.NodeNamespace != "ops-dbg" {
			t.Fatalf("ops = %+v, want enabled=true node=true ns=ops-dbg", meOps)
		}
		meProd := readMe(t, e.s, "prod").Features.Debug
		if !meProd.Enabled || meProd.Node || meProd.NodeNamespace != "" {
			t.Fatalf("prod = %+v, want enabled=true node=false ns=''", meProd)
		}
		meDef := readMe(t, e.s, clusters.DefaultID).Features.Debug
		if meDef.Enabled || meDef.Node {
			t.Fatalf("default = %+v, want enabled=false node=false (cluster debug off disables node too)", meDef)
		}
	})

	t.Run("node debug computed per cluster for cluster-admin, ns-admin, and lowered super-admin", func(t *testing.T) {
		e := newScopeEnvWith(t, kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}}, nil, func(o *Options) {
			o.Config.Features.Exec = true
			o.Config.Features.Debug = true
		})
		for _, id := range []string{clusters.DefaultID, "ops", "prod"} {
			if _, err := e.reg.SetDebug(context.Background(), id, clusters.DebugConfig{Enabled: true, NodeEnabled: true, NodeNamespace: "default"}, "root"); err != nil {
				t.Fatal(err)
			}
		}
		// ops: alice is cluster-admin; prod: alice is editor; default: alice is ns-scoped admin.
		if _, err := e.reg.SetAccess(context.Background(), "ops", []clusters.AccessEntry{
			{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleClusterAdmin, Namespaces: []string{}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.reg.SetAccess(context.Background(), "prod", []clusters.AccessEntry{
			{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleEditor, Namespaces: []string{}},
			{Subject: clusters.SubjectGroup, Name: roles.SuperAdmin, Role: clusters.RoleEditor, Namespaces: []string{}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.reg.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{
			{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleAdmin, Namespaces: []string{"app"}},
		}); err != nil {
			t.Fatal(err)
		}

		meOps := readMe(t, e.s, "ops")
		meProd := readMe(t, e.s, "prod")
		meDef := readMe(t, e.s, clusters.DefaultID)
		if !meOps.Features.Debug.Enabled || !meOps.Features.Debug.Node {
			t.Fatalf("ops (cluster-admin): got %+v, want enabled=true node=true", meOps.Features.Debug)
		}
		if !meProd.Features.Debug.Enabled || meProd.Features.Debug.Node {
			t.Fatalf("prod (editor): got %+v, want enabled=true node=false", meProd.Features.Debug)
		}
		if !meDef.Features.Debug.Enabled || meDef.Features.Debug.Node {
			t.Fatalf("default (ns-scoped admin): got %+v, want enabled=true node=false", meDef.Features.Debug)
		}

		// Super-admin lowered to editor on prod has node=false on prod.
		e.auth.id = kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}
		meRootProd := readMe(t, e.s, "prod")
		if !meRootProd.Features.Debug.Enabled || meRootProd.Features.Debug.Node {
			t.Fatalf("prod (lowered super-admin): got %+v, want enabled=true node=false", meRootProd.Features.Debug)
		}
	})
}

// TestNodeDebugRoleResolution verifies IsNodeDebugAdmin and /api/me debug.node
// end-to-end through real clusters.Registry.Resolve + kube.Identity + WebSocket
// Gate 7 for super-admin, cluster-admin (cluster X vs Y), namespace-scoped
// admin, and editor.
func TestNodeDebugRoleResolution(t *testing.T) {
	e := newScopeEnvWith(t, kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}, nil, func(o *Options) {
		o.Config.Features.Exec = true
		o.Config.Features.Debug = true
	})
	for _, id := range []string{clusters.DefaultID, "ops", "prod"} {
		if _, err := e.reg.SetDebug(context.Background(), id, clusters.DebugConfig{Enabled: true, NodeEnabled: true, NodeNamespace: "default"}, "root"); err != nil {
			t.Fatal(err)
		}
	}
	e.auth.stepUp = time.Now().Add(time.Hour)

	// Configure access tables:
	// - default (primary): super-admin implicit admin; bob is ns-scoped admin; carol is editor
	// - ops (cluster X): super-admin implicit admin; alice is cluster-admin
	// - prod (cluster Y): super-admin implicit admin; alice is editor
	if _, err := e.reg.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "bob", Role: clusters.RoleAdmin, Namespaces: []string{"app"}},
		{Subject: clusters.SubjectUser, Name: "carol", Role: clusters.RoleEditor, Namespaces: []string{}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.SetAccess(context.Background(), "ops", []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleClusterAdmin, Namespaces: []string{}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.SetAccess(context.Background(), "prod", []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleEditor, Namespaces: []string{}},
	}); err != nil {
		t.Fatal(err)
	}

	web := httptest.NewServer(e.s.Handler())
	t.Cleanup(web.Close)

	checkMeNode := func(t *testing.T, cluster string) bool {
		t.Helper()
		path := "/api/me"
		if cluster != "" {
			path += "?cluster=" + cluster
		}
		req := httptest.NewRequest(http.MethodGet, e.s.cfg.ExternalURL.String()+path, nil)
		rec := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		var out struct {
			Features struct {
				Debug struct {
					Node bool `json:"node"`
				} `json:"debug"`
			} `json:"features"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Features.Debug.Node
	}

	checkWSNode := func(t *testing.T, cluster string) (tType, reason string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		wsURL := web.URL + "/ws"
		if cluster != "" {
			wsURL += "?cluster=" + cluster
		}
		conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			Host: "127.0.0.1:8080", HTTPHeader: http.Header{"Origin": {"http://127.0.0.1:8080"}},
		})
		if err != nil {
			t.Fatalf("dial %s: %v", wsURL, err)
		}
		defer conn.CloseNow()
		msg := `{"op":"debug","id":"n1","mode":"node","node":"worker-1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read ws frame: %v", err)
		}
		var frame struct {
			T      string `json:"t"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			t.Fatalf("unmarshal %q: %v", data, err)
		}
		return frame.T, frame.Reason
	}

	cases := []struct {
		name      string
		id        kube.Identity
		cluster   string
		wantAllow bool
	}{
		{"super-admin on primary", kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}, clusters.DefaultID, true},
		{"super-admin on ops", kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}, "ops", true},
		{"super-admin on prod", kube.Identity{Username: "root", Groups: []string{roles.SuperAdmin}}, "prod", true},
		{"cluster-admin on X (ops)", kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}}, "ops", true},
		{"cluster-admin on Y (prod, editor)", kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}}, "prod", false},
		{"ns-scoped admin", kube.Identity{Username: "bob", Groups: []string{"k9w:ops"}}, clusters.DefaultID, false},
		{"editor", kube.Identity{Username: "carol", Groups: []string{"k9w:editor"}}, clusters.DefaultID, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.auth.id = tc.id
			gotMe := checkMeNode(t, tc.cluster)
			if gotMe != tc.wantAllow {
				t.Fatalf("/api/me debug.node = %v, want %v", gotMe, tc.wantAllow)
			}
			ft, reason := checkWSNode(t, tc.cluster)
			if tc.wantAllow {
				if ft != "debugStatus" {
					t.Fatalf("WS frame = (%q, %q), want debugStatus (allowed past Gate 7)", ft, reason)
				}
			} else {
				if ft != "err" || reason != "role_required" {
					t.Fatalf("WS frame = (%q, %q), want (err, role_required)", ft, reason)
				}
			}
		})
	}
}
