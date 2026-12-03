package server

import (
	"net/http"
	"strings"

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
