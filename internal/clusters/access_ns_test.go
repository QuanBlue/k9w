package clusters

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"k8s.io/client-go/rest"
)

func TestAdminInfoAccessNamespaces(t *testing.T) {
	prim := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:1"})
	reg := New(prim, nil, Options{NoBackgroundChecks: true})

	// Before SetAccessNamespaces (local/dev mode): omitted in JSON.
	raw, err := json.Marshal(reg.Admin()[0])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["accessNamespaces"]; ok {
		t.Fatalf("unset accessNamespaces should be omitted, got %s", raw)
	}

	// Known-empty in-cluster list serializes as [] (distinct from omitted).
	reg.SetAccessNamespaces(nil)
	got := reg.Admin()[0]
	if got.AccessNamespaces == nil || len(*got.AccessNamespaces) != 0 {
		t.Fatalf("known-empty AccessNamespaces = %v, want non-nil empty", got.AccessNamespaces)
	}
	raw, _ = json.Marshal(got)
	m = nil
	_ = json.Unmarshal(raw, &m)
	arr, ok := m["accessNamespaces"].([]any)
	if !ok || len(arr) != 0 {
		t.Fatalf("expected accessNamespaces: [] in JSON, got %s", raw)
	}

	// Populated list is cloned onto primary cluster only.
	reg.SetAccessNamespaces([]string{"default", "dms4"})
	got = reg.Admin()[0]
	if got.AccessNamespaces == nil || !slices.Equal(*got.AccessNamespaces, []string{"default", "dms4"}) {
		t.Fatalf("AccessNamespaces = %v, want [default dms4]", got.AccessNamespaces)
	}

	// Remote clusters never expose accessNamespaces.
	remoteInfo := reg.adminInfo(&entry{id: "prod", primary: false})
	if remoteInfo.AccessNamespaces != nil {
		t.Fatalf("remote cluster AccessNamespaces = %v, want nil", remoteInfo.AccessNamespaces)
	}
}
