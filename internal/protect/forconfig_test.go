package protect

import (
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

func TestForConfigNamespaceMode(t *testing.T) {
	p := ForConfig(&config.Config{ProtectedNamespaces: []string{"k9w-system", "vault", " vault "}})
	if got := p.Namespaces(); !slices.Equal(got, []string{"k9w-system", "vault"}) {
		t.Fatalf("namespaces: %v", got)
	}
	if p.objects() {
		t.Fatal("objects mode without ReleaseObjects")
	}
	// Without objects mode, everything in the release namespace is k9w's own.
	if !p.Own("k9w-system", configMap, "k9w-system", "anything") {
		t.Error("an object of the release namespace is not own")
	}
	if p.Own("k9w-system", configMap, "default", "k9w") {
		t.Error("an object of another namespace is own")
	}
	if p.Own("", configMap, "", "k9w") {
		t.Error("no release namespace: a cluster-scoped object is own")
	}
}

func TestForConfigObjectsMode(t *testing.T) {
	p := ForConfig(&config.Config{
		ProtectedNamespaces: []string{"vault"},
		ReleaseObjects:      true, ReleaseNamespace: "monitoring",
		ReleaseName: "prom", ReleaseFullname: "prom-k9w", ReleaseObjectNames: []string{"my-sa"},
	})
	if !p.objects() || !p.Enabled() || !p.IsProtected("vault") {
		t.Fatalf("policy: %+v", p)
	}
	for _, tt := range []struct {
		gvr       kube.GVR
		ns, name  string
		own       bool
		situation string
	}{
		{configMap, "monitoring", "prom-k9w", true, "the chart's fullname"},
		{configMap, "monitoring", "my-sa", true, "an extra name"},
		{secrets, "monitoring", "k9w-users", true, "a state Secret"},
		{configMap, "monitoring", "grafana", false, "another release's object"},
		{configMap, "default", "prom-k9w", false, "the same name in another namespace"},
	} {
		// The release argument does not matter in objects mode.
		if got := p.Own("ignored", tt.gvr, tt.ns, tt.name); got != tt.own {
			t.Errorf("%s: own %v, want %v", tt.situation, got, tt.own)
		}
	}
}
