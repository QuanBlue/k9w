package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAlertsConfigHelmLockedYAMLIsNotOverwritten(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "alerts.json")
	doc := `{"alertmanager":{"clusters":{"default":{"config":"route: {receiver: ops}\nreceivers: [{name: ops}]\n"}}}}`
	if err := os.WriteFile(cfgPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "--alerts", "--alerts-config="+cfgPath)
	root := adminClient(t, e)

	r := root.do("PUT", amConfigPath, `{"yaml":"route: {receiver: other}\nreceivers: [{name: other}]\n"}`)
	expect(t, r, 409, "helm_managed")
	if !strings.Contains(string(r.body), "change the alerts configuration file") {
		t.Errorf("the answer does not say where to change it: %s", r.body)
	}
	if got := e.audit.String(); !strings.Contains(got, `"outcome":"denied","detail":"cluster=default reason=helm_managed"`) {
		t.Fatalf("audit %s", got)
	}
}

func TestAlertsConfigSaveWhenTheStoreFails(t *testing.T) {
	ab, am := newAMFlakyStore(), newAMFlakyStore()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsBackend, d.AlertmanagerBackend = ab, am }, "--alerts")
	root := adminClient(t, e)
	ab.saveDown.Store(true)
	am.saveDown.Store(true)

	expect(t, root.do("PUT", amConfigPath, `{"yaml":"route: {receiver: ops}\nreceivers: [{name: ops}]\n"}`), 503, "unavailable")
	if strings.Contains(e.audit.String(), "alertmanager_config") {
		t.Errorf("a failed save was audited: %s", e.audit.String())
	}
}
