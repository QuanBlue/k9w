package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/settings"
)

func TestNothingIsSetByADeploymentThatCannotBeRead(t *testing.T) {
	if c := baseConfigOf(nil); c != nil {
		t.Fatalf("a configuration without a supervisor: %+v", c)
	}
	if deploymentSetLocal(nil, "listen") {
		t.Fatal("no configuration, yet set")
	}
	if c := baseConfigOf(&stubSup{args: []string{"--no-such-flag"}}); c != nil {
		t.Fatalf("a configuration from bad arguments: %+v", c)
	}
}

func TestSettingsBodyAboveTheCapIsRefused(t *testing.T) {
	s := &settingsAPI{sup: &stubSup{}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPut, "/x", strings.NewReader(`{"values":{"groups":"`+strings.Repeat("a", 100)+`"}}`))
	r.Body = http.MaxBytesReader(w, r.Body, 32)
	err := s.put(w, r, auth.Session{Username: "root"})
	if st, code := cov6Code(err); st != 413 || code != "body_too_large" {
		t.Fatalf("%v", err)
	}
}

func TestSettingsAreNotConfirmedWhileARestoreRuns(t *testing.T) {
	st := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	s := &settingsAPI{sup: &stubSup{st: st}, restore: edgeRestored(t)}
	err := s.confirm(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/x", nil), auth.Session{Username: "root"})
	if st, code := cov6Code(err); st != 503 || code != "settings_unwritable" {
		t.Fatalf("%v", err)
	}
}
