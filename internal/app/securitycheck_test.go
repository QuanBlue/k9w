package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

func TestSecurityScheduleSettingsApplyAcrossReplicas(t *testing.T) {
	shared := store.NewMemoryBackend()
	deps := func(d *Deps) {
		d.SettingsBackend = shared
		d.ReplicaPoll = 15 * time.Millisecond
		d.SecurityCheckEngine = &SecurityCheckEngine{
			Scan: func(context.Context, secscan.Input) (secscan.Result, error) { return secscan.Result{}, nil },
		}
	}
	first := newClusterEnvWithDeps(t, "", deps, "--security-schedule=0 2 * * *")
	second := newClusterEnvWithDeps(t, "", deps, "--security-schedule=0 2 * * *", "--security")
	root, other := adminClient(t, first), adminClient(t, second)

	row := func(c *client) map[string]any {
		r := c.do("GET", "/api/admin/settings", "")
		expect(t, r, 200, "")
		for _, raw := range r.json()["settings"].([]any) {
			v := raw.(map[string]any)
			if v["key"] == "security-schedule" {
				return v
			}
		}
		return nil
	}
	if got := row(root); got != nil {
		t.Fatalf("schedule visible before any cluster enables the feature: %v", got)
	}
	expect(t, root.do("PUT", clustersPath+"/default/security", `{"enabled":true}`), 200, "")
	expect(t, put(root, `{"values":{"security-schedule":"0 2 30 2 *"}}`), 400, "invalid_setting")
	if got := row(root); got["value"] != config.DefaultSecuritySchedule || got["default"] != config.DefaultSecuritySchedule ||
		got["source"] != "default" || got["deploymentSet"] != nil || got["kind"] != "cron" || got["next"] == nil {
		t.Fatalf("default schedule row: %v", got)
	}

	first.addUser("viewer", "k9w:viewer")
	viewer := first.client()
	viewer.enroll("viewer")
	expect(t, put(viewer, `{"values":{"security-schedule":"off"}}`), 403, "admin_required")

	const rescheduled = "CRON_TZ=Asia/Bangkok 30 9 * * *"
	change := put(root, `{"values":{"security-schedule":"`+rescheduled+`"}}`)
	expect(t, change, 200, "")
	if change.json()["restarting"] != false {
		t.Fatalf("schedule update requested a restart: %s", change.body)
	}
	saved := row(root)
	next, err := time.Parse(time.RFC3339, saved["next"].(string))
	if err != nil || next.Hour() != 2 || next.Minute() != 30 || saved["source"] != "web" {
		t.Fatalf("changed schedule row: %v", saved)
	}
	report := func(c *client) map[string]any {
		r := c.do("GET", "/api/security", "")
		expect(t, r, 200, "")
		return r.json()
	}
	if got := report(root)["next"]; got != saved["next"] {
		t.Fatalf("report next = %v, settings next = %v", got, saved["next"])
	}
	waitFor(t, "the edited schedule on the second replica", func() bool {
		return row(other)["value"] == rescheduled && report(other)["next"] == row(other)["next"]
	})
	snap, err := shared.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	values, err := decodeRuntimeDoc(snap.Data[settingsSecretDataKey])
	if err != nil || values["security-schedule"] != rescheduled {
		t.Fatalf("stored schedule: %v %v", values, err)
	}
	if log := first.audit.String(); !strings.Contains(log, `"action":"settings_change","resource":"settings","namespace":"","name":"security-schedule","outcome":"success"`) {
		t.Fatalf("no audit entry for the schedule change: %s", log)
	}

	expect(t, put(root, `{"values":{"security-schedule":"off"}}`), 200, "")
	if got := row(root); got["value"] != "off" || got["next"] != nil || report(root)["next"] != nil {
		t.Fatalf("disabled schedule row: %v", got)
	}
	waitFor(t, "manual-only mode on the second replica", func() bool {
		return row(other)["value"] == "off" && report(other)["next"] == nil
	})
	expect(t, root.do("POST", "/api/security/scan", ""), 202, "")

	expect(t, put(root, `{"values":{"security-schedule":null}}`), 200, "")
	if got := row(root); got["value"] != config.DefaultSecuritySchedule || got["source"] != "default" || got["next"] == nil {
		t.Fatalf("reset schedule row: %v", got)
	}
	waitFor(t, "the reset schedule on the second replica", func() bool {
		return row(other)["source"] == "default" && report(other)["next"] != nil
	})

	const explicitUTC = "CRON_TZ=UTC 0 2 * * *"
	expect(t, put(root, `{"values":{"security-schedule":"`+explicitUTC+`"}}`), 200, "")
	waitFor(t, "the explicit UTC schedule on the second replica", func() bool {
		got := row(other)
		return got["value"] == explicitUTC && got["source"] == "web"
	})

	locked := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.SettingsBackend = store.NewMemoryBackend()
	}, "--security-schedule=off", "--security")
	lockedRoot := adminClient(t, locked)
	if got := row(lockedRoot); got["value"] != "off" || got["default"] != "off" || got["deploymentSet"] != true || got["source"] != "helm" {
		t.Fatalf("deployment-set schedule row: %v", got)
	}
	expect(t, put(lockedRoot, `{"values":{"security-schedule":"30 2 * * *"}}`), 409, "helm_managed")

	helmCron := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.SettingsBackend = store.NewMemoryBackend()
	}, "--security-schedule=30 2 * * MON", "--security")
	if got := row(adminClient(t, helmCron)); got["value"] != "30 2 * * MON" || got["default"] != got["value"] ||
		got["deploymentSet"] != true || got["source"] != "helm" || got["next"] == nil {
		t.Fatalf("deployment-set UTC schedule row: %v", got)
	}
}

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
