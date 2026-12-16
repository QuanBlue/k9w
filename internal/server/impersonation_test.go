package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

func TestKubeErrorImpersonationNotAllowed(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/namespaces", nil)
	rec := httptest.NewRecorder()

	err := &kube.StatusError{
		Code:    http.StatusForbidden,
		Reason:  "Forbidden",
		Message: `groups "k9w:ns:dms4:editor" is forbidden: cannot impersonate resource "groups" in API group "" at the cluster scope`,
	}
	s.kubeError(rec, req, err)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	var body struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			Group     string `json:"group"`
			Namespace string `json:"namespace"`
			Role      string `json:"role"`
		} `json:"error"`
	}
	if uerr := json.Unmarshal(rec.Body.Bytes(), &body); uerr != nil {
		t.Fatalf("unmarshal: %v (body=%s)", uerr, rec.Body.String())
	}
	if body.Error.Code != "impersonation_not_allowed" ||
		body.Error.Group != "k9w:ns:dms4:editor" ||
		body.Error.Namespace != "dms4" ||
		body.Error.Role != "editor" {
		t.Fatalf("unexpected error envelope: %+v", body.Error)
	}

	// Ordinary 403 keeps "forbidden" code without namespace/group/role.
	rec2 := httptest.NewRecorder()
	s.kubeError(rec2, req, &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "pods is forbidden"})
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("plain status = %d, want 403", rec2.Code)
	}
	var plain map[string]map[string]any
	if uerr := json.Unmarshal(rec2.Body.Bytes(), &plain); uerr != nil {
		t.Fatalf("unmarshal plain: %v", uerr)
	}
	if plain["error"]["code"] != "forbidden" {
		t.Fatalf("plain code = %v, want forbidden", plain["error"]["code"])
	}
	if _, hasGroup := plain["error"]["group"]; hasGroup {
		t.Fatalf("plain 403 must not include group: %v", plain)
	}
}

func TestAccessNamespacesForVisibility(t *testing.T) {
	inCluster := &Server{cfg: &config.Config{Mode: config.ModeInCluster, AccessNamespaces: []string{"team-a"}}}
	inClusterEmpty := &Server{cfg: &config.Config{Mode: config.ModeInCluster}}
	localSrv := &Server{cfg: &config.Config{Mode: config.ModeLocal, AccessNamespaces: []string{"team-a"}}}

	// Super-admin on primary in-cluster gets the list.
	if got := inCluster.accessNamespacesFor("default", true, nil); got == nil || !slices.Equal(*got, []string{"team-a"}) {
		t.Fatalf("super-admin primary = %v, want [team-a]", got)
	}
	// Cluster-admin of default on primary in-cluster gets empty (non-nil) list when none configured.
	if got := inClusterEmpty.accessNamespacesFor("default", false, []string{"default"}); got == nil || len(*got) != 0 {
		t.Fatalf("cluster-admin primary empty = %v, want non-nil empty slice", got)
	}
	// Non-admin never gets accessNamespaces.
	if got := inCluster.accessNamespacesFor("default", false, nil); got != nil {
		t.Fatalf("non-admin primary = %v, want nil", got)
	}
	// Remote cluster never gets accessNamespaces (list is unknown for remote clusters).
	if got := inCluster.accessNamespacesFor("prod", true, nil); got != nil {
		t.Fatalf("remote cluster = %v, want nil", got)
	}
	// Local mode never gets accessNamespaces.
	if got := localSrv.accessNamespacesFor("default", true, nil); got != nil {
		t.Fatalf("local mode = %v, want nil", got)
	}
}
