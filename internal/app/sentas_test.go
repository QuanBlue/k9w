package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

// sentAs names who a request to a fake API server was made for: "k9w:<account>"
// when it impersonates the install user with the account in the k9w.io/user
// extra (the only form k9w sends, assess-1 authz-1), else the raw
// Impersonate-User, so that a test sees anything else.
func sentAs(r *http.Request) string {
	u := r.Header.Get("Impersonate-User")
	acct := r.Header.Get("Impersonate-Extra-K9w.io%2fuser")
	if strings.HasPrefix(u, kube.InstallUserPrefix) && acct != "" {
		return "k9w:" + acct
	}
	return u
}

// openPrimary gives the groups of the allowlist their role on all namespaces of
// the primary cluster, as the tables made before assess-1 D3 did, so that a test
// about something else has a usable cluster. The tests of D3 itself build their
// own app without it.
func openPrimary(t *testing.T, a *App, groups []string) {
	t.Helper()
	if a.Clusters == nil || !a.Clusters.Writable() {
		return
	}
	table := clusters.MigrateAccess(groups)
	for i := range table {
		table[i].None = false
	}
	if _, err := a.Clusters.SetAccess(context.Background(), clusters.DefaultID, table); err != nil {
		t.Fatal(err)
	}
}
