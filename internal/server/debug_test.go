package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
)

func TestMeDebugFeature(t *testing.T) {
	type meDebug struct {
		Enabled      bool     `json:"enabled"`
		Node         bool     `json:"node"`
		Images       []string `json:"images"`
		CustomImages bool     `json:"customImages"`
		Profiles     []string `json:"profiles"`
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

	t.Run("images, customImages, sysadmin profile", func(t *testing.T) {
		api := newWriteAPI(t)
		e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}},
			nil,
			"--feature-exec=true",
			"--feature-debug=true",
			"--debug-images=busybox:1.36,alpine:3.21",
			"--debug-custom-images=true",
			"--debug-sysadmin-profile=true",
			"--debug-node-enabled=true",
		)
		me := readMe(t, e.s, "")
		d := me.Features.Debug
		if !d.Enabled || d.Node || !d.CustomImages {
			t.Fatalf("unexpected debug info for editor: %+v", d)
		}
		if !slices.Equal(d.Images, []string{"busybox:1.36", "alpine:3.21"}) {
			t.Fatalf("images = %v", d.Images)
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
				if !id.Dev {
					a = &writeAuth{id: &id}
				}
				e := newEnvWith(t, api.srv.URL, id.Dev, a, nil,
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

		// Live DebugFn reflects dynamic changes without restart.
		live := config.DefaultDebug()
		live.NodeEnabled = false
		e := newEnvWith(t, api.srv.URL, true, nil, func(o *Options) {
			o.DebugFn = func() config.Debug { return live }
		}, "--feature-exec=true", "--feature-debug=true")
		if me := readMe(t, e.s, ""); me.Features.Debug.Node {
			t.Fatal("expected node=false initially")
		}
		live.NodeEnabled = true
		live.SysadminProfile = true
		me := readMe(t, e.s, "")
		if !me.Features.Debug.Node || !slices.Contains(me.Features.Debug.Profiles, "sysadmin") {
			t.Fatalf("live update not reflected: %+v", me.Features.Debug)
		}
	})

	t.Run("node debug computed per cluster for cluster-admin, ns-admin, and lowered super-admin", func(t *testing.T) {
		e := newScopeEnvWith(t, kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}}, nil, func(o *Options) {
			o.Config.Features.Exec = true
			o.Config.Features.Debug = true
			o.Config.Debug.NodeEnabled = true
		})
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
