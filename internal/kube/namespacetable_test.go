package kube

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/rest"
)

func TestNamespaceTable(t *testing.T) {
	body := `{"kind":"Table","columnDefinitions":[{"name":"Name"}],"rows":[{"cells":["team-a"],"object":{"metadata":{"name":"team-a","uid":"u1"}}}]}`
	var path, accept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, accept = r.URL.Path, r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	tb, err := c.NamespaceTable(t.Context(), "team-a")
	if err != nil || len(tb.Rows) != 1 || tb.Rows[0].Meta().Name != "team-a" {
		t.Fatalf("table %+v, err %v", tb, err)
	}
	if path != "/api/v1/namespaces/team-a" || accept != acceptTable {
		t.Errorf("asked %s as %s", path, accept)
	}
	for _, bad := range []string{"", "../nodes", "A"} {
		if _, err := c.NamespaceTable(t.Context(), bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
	body = `{"kind":"Namespace"}`
	if _, err := c.NamespaceTable(t.Context(), "team-a"); err == nil {
		t.Error("a plain object was taken for a Table")
	}
	body = `{`
	if _, err := c.NamespaceTable(t.Context(), "team-a"); err == nil {
		t.Error("cut JSON was accepted")
	}
}
