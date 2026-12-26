package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

func TestSecurityCheckAppRoutes(t *testing.T) {
	inputs := make(chan secscan.Input, 1)
	scanDone := make(chan struct{})
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.SecurityCheckBackend = store.NewMemoryBackend()
		d.SecurityCheckEngine = &SecurityCheckEngine{
			Scan: func(ctx context.Context, in secscan.Input) (secscan.Result, error) {
				inputs <- in
				select {
				case <-ctx.Done():
					return secscan.Result{}, ctx.Err()
				case <-scanDone:
				}
				return secscan.Result{Findings: []secscan.Finding{{
					ID: "aabb", Category: secscan.CategoryConfig, Severity: secscan.High, Rule: "test-rule",
					Object: secscan.ObjectRef{Kind: "Deployment", Namespace: "shop", Name: "gateway"},
					Title:  "finding text must not be audited",
				}}}, nil
			},
			Advice: func(rule string) secscan.Advice {
				return secscan.Advice{Rule: rule, Fix: "Apply the approved configuration."}
			},
		}
	}, "--security-schedule=off", "--security-probe=false", "--security-skip-namespaces=auth,shop")
	root := adminClient(t, e)
	e.addUser("viewer", "k9w:viewer")
	viewer := e.client()
	viewer.enroll("viewer")

	security := "/api/security"
	p := clustersPath + "/default/security"
	expect(t, root.do("GET", security, ""), http.StatusNotFound, "feature_disabled")
	expect(t, viewer.do("GET", p, ""), http.StatusForbidden, "admin_required")
	expect(t, viewer.do("GET", security, ""), http.StatusForbidden, "forbidden")
	if v := root.do("GET", p, "").json(); v["enabled"] != false || v["enabledSource"] != "deployment" || v["helmEnabled"] != false {
		t.Fatalf("initial switch: %v", v)
	}
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.do("PUT", p, `{"enabled":true}`), http.StatusUnauthorized, "stepup_required")
	root.stepUp()
	expect(t, root.do("PUT", p, `{}`), http.StatusBadRequest, "bad_request")
	if v := root.do("PUT", p, `{"enabled":true}`).json(); v["enabled"] != true || v["enabledSource"] != "web" {
		t.Fatalf("web switch: %v", v)
	}
	if v := root.do("GET", "/api/me", "").json()["features"].(map[string]any); v["security"] != true || v["readOnly"] != true {
		t.Fatalf("features in read-only mode: %v", v)
	}
	if v := root.do("GET", security, "").json(); v["state"] != "never" || v["canScan"] != true {
		t.Fatalf("initial report: %v", v)
	}
	expect(t, root.do("POST", security+"/scan", ""), http.StatusAccepted, "")
	select {
	case in := <-inputs:
		if in.Cluster != "default" || in.Prober != nil || in.Reader == nil || len(in.SkipNamespaces) < 2 {
			t.Fatalf("scan input: %+v", in)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("scan did not start")
	}
	expect(t, root.do("POST", security+"/scan", ""), http.StatusConflict, "scan_running")
	close(scanDone)
	deadline := time.Now().Add(3 * time.Second)
	for {
		report := root.do("GET", security, "").json()
		if report["state"] == "ok" {
			if f := report["findings"].([]any); len(f) != 1 || f[0].(map[string]any)["id"] != "aabb" {
				t.Fatalf("report: %v", report)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scan did not finish: %v", report)
		}
		time.Sleep(10 * time.Millisecond)
	}
	expect(t, root.do("POST", security+"/scan", ""), http.StatusTooManyRequests, "rate_limited")
	risk := security + "/accepted/aabb"
	expect(t, root.do("PUT", risk, `{"reason":" ","days":90}`), http.StatusBadRequest, "bad_request")
	expect(t, root.do("PUT", risk, `{"reason":"temporary exception","days":181}`), http.StatusBadRequest, "bad_request")
	if v := root.do("PUT", risk, `{"reason":"temporary exception","days":30}`).json(); v["by"] != "root" || v["reason"] != "temporary exception" {
		t.Fatalf("acceptance: %v", v)
	}
	expect(t, root.do("DELETE", risk, ""), http.StatusNoContent, "")
	expect(t, root.do("DELETE", security+"/accepted/eeee", ""), http.StatusNotFound, "not_found")
	expect(t, root.do("PUT", p, `{"enabled":false}`), http.StatusOK, "")
	expect(t, root.do("GET", security, ""), http.StatusNotFound, "feature_disabled")
	log := e.audit.String()
	for _, action := range []string{"security_read", "security_scan", "security_accept", "security_unaccept", "security_switch", "phase=start", "phase=end"} {
		if !strings.Contains(log, action) {
			t.Errorf("missing audit event %s", action)
		}
	}
	for _, text := range []string{"temporary exception", "finding text must not be audited"} {
		if strings.Contains(log, text) {
			t.Errorf("audit included finding content: %s", text)
		}
	}
}

func TestSecurityCheckDeploymentLockAndUnreadableRecord(t *testing.T) {
	b := store.NewMemoryBackend()
	e := newClusterEnvWithDeps(t, "", func(d *Deps) { d.ClustersBackend = b }, "--security")
	root := adminClient(t, e)
	root.stepUp()
	path := clustersPath + "/default/security"
	if v := root.do("GET", path, "").json(); v["helmEnabled"] != true || v["deploymentEnabled"] != true {
		t.Fatalf("deployment switch: %v", v)
	}
	expect(t, root.do("PUT", path, `{"enabled":false}`), http.StatusConflict, "helm_managed")
	snap, err := b.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	snap.Data["security.enabled.default"] = []byte("broken record")
	if err := b.Save(t.Context(), snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	if v := root.do("GET", path, "").json(); v["enabled"] != false || v["enabledSource"] != "unavailable" {
		t.Fatalf("corrupt switch failed open: %v", v)
	}
	expect(t, root.do("GET", "/api/security", ""), http.StatusNotFound, "feature_disabled")
}

func TestSecurityCheckUsesClusterAdminScopeAndOwnClient(t *testing.T) {
	type probe struct{ secscan.Prober }
	direct, proxy := &probe{}, &probe{}
	seen := make(chan secscan.Input, 2)
	e, root, delegate := scopedEnvOf(t, newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.SecurityCheckEngine = &SecurityCheckEngine{
			DirectProber: func() secscan.Prober { return direct },
			ProxyProber:  func(rest.Interface) secscan.Prober { return proxy },
			Scan: func(ctx context.Context, in secscan.Input) (secscan.Result, error) {
				if _, err := in.Reader.Get(ctx, "/version", nil); err != nil {
					return secscan.Result{}, err
				}
				seen <- in
				return secscan.Result{}, nil
			},
		}
	}, "--security", "--security-schedule=off", "--cluster-allow-cidrs=127.0.0.0/8", "--access-namespaces=dev"))
	for cluster, want := range map[string]secscan.Prober{"default": direct, "prod": proxy} {
		expect(t, root.do("POST", "/api/security/scan?cluster="+cluster, ""), http.StatusAccepted, "")
		select {
		case in := <-seen:
			if in.Cluster != cluster || in.Prober != want {
				t.Fatalf("injected prober for %s: %+v", cluster, in)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no own-account read on %s", cluster)
		}
	}
	if v := delegate.do("GET", "/api/security?cluster=prod", "").json(); v["canScan"] != false || v["state"] == nil {
		t.Fatalf("delegated report: %v", v)
	}
	expect(t, delegate.do("GET", "/api/security", ""), http.StatusForbidden, "forbidden")
	expect(t, delegate.do("POST", "/api/security/scan?cluster=prod", ""), http.StatusForbidden, "forbidden")
	if !strings.Contains(e.audit.String(), `"action":"security_read"`) {
		t.Fatal("report audits missing")
	}
}
