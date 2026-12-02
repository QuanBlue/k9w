package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// A write whose target the protect check cannot read is refused with 400
// before it runs, instead of skipping the check.
func TestGateRefusesTargetProtectCannotRead(t *testing.T) {
	e := protectedEnv(t, "k9w:editor")
	ran := false
	a := attempt{
		ev:      audit.Event{Action: audit.ObjectDelete, Resource: "not a resource", Namespace: "k9w", Name: "k9w-keys"},
		verb:    "delete",
		enabled: writeEnabled,
		run: func(*http.Request, *kube.Client, *audit.Event) error {
			ran = true
			return nil
		},
	}
	r := httptest.NewRequest("DELETE", "/api/object/_/v1/secrets/k9w/k9w-keys", nil)
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "192.0.2.7:5555"
	w := httptest.NewRecorder()
	e.s.gate(w, r, a)
	if ran || w.Code != http.StatusBadRequest || errorCode(t, w) != "bad_request" {
		t.Fatalf("ran=%v %d %s", ran, w.Code, w.Body)
	}
	if evs := e.rec.Events(); len(evs) != 1 || evs[0].Outcome != audit.Failure {
		t.Fatalf("audit %+v", evs)
	}
}
