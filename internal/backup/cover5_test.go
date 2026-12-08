package backup

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyPrefsAndAlertsErrors(t *testing.T) {
	ctx := context.Background()
	env, err := LocalEnv(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	seed(t, env, "v")

	b, err := Collect(ctx, env, ExportOptions{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}

	// Corrupt prefs part -> check reports preferences failure.
	b.Parts[PartPrefs] = map[string][]byte{"alice": []byte("{not-json")}
	if _, err := check(b); err == nil || !strings.Contains(err.Error(), "preferences") {
		t.Fatalf("corrupt prefs: got %v, want preferences error", err)
	}
	delete(b.Parts, PartPrefs)

	// Corrupt alerts part -> check reports alerts failure.
	b.Parts[PartAlerts] = map[string][]byte{"settings": []byte("{not-json")}
	if _, err := check(b); err == nil || !strings.Contains(err.Error(), "alerts") {
		t.Fatalf("corrupt alerts: got %v, want alerts error", err)
	}
}

func TestX25519WrapKeyRejectsZeroPoint(t *testing.T) {
	if _, err := x25519WrapKey(make([]byte, 32), make([]byte, 32), make([]byte, 32)); err == nil || !strings.Contains(err.Error(), "zero point") {
		t.Fatalf("got %v, want zero point error", err)
	}
}
