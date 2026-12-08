package store

import (
	"path/filepath"
	"testing"
)

func TestDefaultFilesAndHistorySecretNames(t *testing.T) {
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	if got, want := DefaultPrefsFile(uf), filepath.Join(dir, "prefs.json"); got != want {
		t.Fatalf("DefaultPrefsFile = %q, want %q", got, want)
	}
	if got, want := DefaultAlertsFile(uf), filepath.Join(dir, "alerts.json"); got != want {
		t.Fatalf("DefaultAlertsFile = %q, want %q", got, want)
	}
	names := HistorySecretNames()
	if len(names) != HistoryShards || names[0] != HistorySecretPrefix+"0" {
		t.Fatalf("HistorySecretNames = %v", names)
	}
}
