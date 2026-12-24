package alerts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

const amHookConfig = `route:
  receiver: hook
  group_by: ['...']
receivers:
  - name: hook
    webhook_configs:
      - url: http://127.0.0.1:1/x
inhibit_rules:
  - source_matchers: ['severity="critical"']
    target_matchers: ['severity="warning"']
    equal: ['namespace']
`

// amHelmEnv is an env whose deployment alerts file holds content.
func amHelmEnv(t *testing.T, content any) *env {
	t.Helper()
	path := filepath.Join(t.TempDir(), "alerts.json")
	raw, ok := content.(string)
	if !ok {
		b, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return newEnv(t, func(o *Options) { o.ConfigFile = path })
}

func amHelmDoc(cluster map[string]any) map[string]any {
	return map[string]any{"alertmanager": map[string]any{"clusters": map[string]any{primaryID: cluster}}}
}

func TestUnusableDeploymentFileLocksNothing(t *testing.T) {
	gone := amHelmEnv(t, "{}")
	gone.s.o.ConfigFile = filepath.Join(t.TempDir(), "missing.json")
	for name, e := range map[string]*env{"missing": gone, "not JSON": amHelmEnv(t, "nonsense")} {
		v, err := e.s.AMConfig(t.Context(), primaryID)
		if err != nil || v.Source != ConfigDefault || len(v.Locked) != 0 {
			t.Errorf("%s: %+v %v", name, v, err)
		}
	}
}

func TestUnreadableHelmSectionsLockTheWholeConfiguration(t *testing.T) {
	e := amHelmEnv(t, amHelmDoc(map[string]any{"config": "route: ["}))
	ctx := t.Context()
	v, err := e.s.AMConfig(ctx, primaryID)
	if err != nil || !slices.Equal(v.Locked, []string{am.LockYAML}) || !strings.Contains(v.Error, "configuration is not used") {
		t.Fatalf("view %+v, %v", v, err)
	}
	if !strings.Contains(e.logs.String(), "not valid; the generated one is used") {
		t.Fatalf("log: %s", e.logs.String())
	}
	if _, err := e.s.PutAMConfig(ctx, primaryID, amHookConfig, nil, "root", nil); !errors.Is(err, ErrConfigLocked) {
		t.Fatalf("another document: %v", err)
	}
	// Sending back what Helm has is not a change; it is still not valid.
	if _, err := e.s.PutAMConfig(ctx, primaryID, "route: [", nil, "root", nil); err == nil || errors.Is(err, ErrConfigLocked) {
		t.Fatalf("the same document: %v", err)
	}
}

func TestChangesNextToHelmSections(t *testing.T) {
	e := amHelmEnv(t, amHelmDoc(map[string]any{"config": "global:\n  resolve_timeout: 1m\n"}))
	ctx := t.Context()
	if _, err := e.s.PutAMConfig(ctx, primaryID, "route: [", nil, "root", nil); err == nil || errors.Is(err, ErrConfigLocked) {
		t.Fatalf("unreadable change: %v", err)
	}
	if _, err := e.s.PutAMConfig(ctx, primaryID, "global:\n  resolve_timeout: 2m\n", nil, "root", nil); !errors.Is(err, ErrConfigLocked) {
		t.Fatalf("locked section: %v", err)
	}
}

func TestHelmBindingsAloneKeepTheGeneratedDocument(t *testing.T) {
	e := amHelmEnv(t, amHelmDoc(map[string]any{"bindings": map[string]any{am.DefaultReceiver: map[string]any{}}}))
	ctx := t.Context()
	change, err := e.s.PutAMConfig(ctx, primaryID, "", nil, "root", nil)
	if err != nil || !slices.Contains(change.Receivers, am.DefaultReceiver) {
		t.Fatalf("change %+v, %v", change, err)
	}
}

func TestStoredConfigurationThatCannotBeUsed(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	store := func(raw string) {
		if err := e.s.mutateAM(ctx, clusterKey(primaryID, keyAMConfig), func([]byte) ([]byte, error) { return []byte(raw), nil }); err != nil {
			t.Fatal(err)
		}
	}
	store("{")
	if _, err := e.s.AMConfig(ctx, primaryID); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("view: %v", err)
	}
	if c := e.s.amConfigFor(ctx, primaryID, DefaultSettings()); c.source != ConfigDefault || !strings.Contains(c.err, "cannot be read") {
		t.Fatalf("conf: %+v", c)
	}
	store(`{"yaml":"route: {receiver: nobody}"}`)
	if c := e.s.amConfigFor(ctx, primaryID, DefaultSettings()); c.source != ConfigDefault || !strings.Contains(c.err, "stored configuration is not used") {
		t.Fatalf("conf: %+v", c)
	}
}

func TestAlertmanagerOperationsRejectBadInput(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	const bad = "Bad Cluster!"
	if err := e.s.DeleteAMConfig(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("delete: %v", err)
	}
	for name, labels := range map[string]map[string]string{"no labels": {}, "bad name": {"1 x": "y"}, "bad value": {"a": "\xff"}} {
		if _, err := e.s.TestRoute(ctx, primaryID, labels); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.s.TestRoute(ctx, "nowhere", map[string]string{"a": "b"}); !errors.Is(err, am.ErrNotFound) {
		t.Errorf("unknown cluster: %v", err)
	}
	if _, _, err := e.s.History(ctx, bad, HistoryQuery{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("history: %v", err)
	}
	if err := e.s.mutateAM(ctx, clusterKey(primaryID, keyAMHistory), func([]byte) ([]byte, error) { return []byte("junk"), nil }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.History(ctx, primaryID, HistoryQuery{}); err == nil {
		t.Error("unreadable history accepted")
	}
	fs := &faultStore{}
	f := newEnv(t, func(o *Options) { o.Backend = fs })
	fs.failLoad = 1
	if _, _, err := f.s.History(ctx, primaryID, HistoryQuery{}); !errors.Is(err, errStoreDown) {
		t.Errorf("history without store: %v", err)
	}
}

func TestHistoryFiltersByAlertAndSaysWhy(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	now := e.clock.now()
	e.s.saveHistory(ctx, primaryID, []am.Record{
		{At: now, Fingerprint: "a", Event: am.EventFailed, Error: "boom"},
		{At: now, Fingerprint: "a", Event: am.EventSilenced, SilencedBy: []string{"s1", "s2"}},
		{At: now, Fingerprint: "a", Event: am.EventInhibited, InhibitedBy: []string{"i1"}},
		{At: now, Fingerprint: "b", Event: am.EventFired},
	})
	got, more, err := e.s.History(ctx, primaryID, HistoryQuery{Fingerprint: "a"})
	if err != nil || more || len(got) != 3 {
		t.Fatalf("%+v %v %v", got, more, err)
	}
	var details []string
	for _, h := range got {
		details = append(details, h.Detail)
	}
	if want := []string{"inhibited by i1", "silenced by s1, s2", "boom"}; !slices.Equal(details, want) {
		t.Fatalf("details %q", details)
	}
}

func TestRouteTestReportsSilencesAndInhibitions(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	src := &fakeSource{alerts: map[string][]*alert.Alert{primaryID: {alert.New(model.Alert{
		Labels:   model.LabelSet{"alertname": "x", "severity": "critical", "namespace": "web"},
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}, now, false)}}}
	e := newEnv(t, func(o *Options) { o.External = src })
	ctx := t.Context()
	if _, err := e.s.PutAMConfig(ctx, primaryID, amHookConfig, nil, "root", func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	id, err := e.s.PutSilence(ctx, primaryID, newSilence(e.clock.now()), "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.s.TestRoute(ctx, primaryID, map[string]string{"alertname": "x", "severity": "warning", "namespace": "web"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Routes) != 1 || !got.Routes[0].GroupByAll || !slices.Equal(got.Routes[0].GroupBy, []string{"..."}) || got.Routes[0].Webhooks != 1 {
		t.Fatalf("routes %+v", got.Routes)
	}
	if !slices.Equal(got.SilencedBy, []string{id}) || len(got.InhibitedBy) != 1 {
		t.Fatalf("silenced %v, inhibited %v", got.SilencedBy, got.InhibitedBy)
	}
}

func TestAlertmanagerConfigurationNeedsAValidClusterAndDocument(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	if _, err := e.s.AMConfig(ctx, "Bad Cluster!"); !errors.Is(err, ErrInvalid) {
		t.Errorf("view: %v", err)
	}
	if _, err := e.s.PutAMConfig(ctx, "Bad Cluster!", amHookConfig, nil, "root", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("put: %v", err)
	}
	if _, err := e.s.TestRoute(ctx, "Bad Cluster!", map[string]string{"a": "b"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("route test: %v", err)
	}
	if _, err := e.s.PutAMConfig(ctx, primaryID, " \n", nil, "root", nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty: %v", err)
	}
}
