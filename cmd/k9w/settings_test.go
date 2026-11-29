package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsCommand(t *testing.T) {
	dir := t.TempDir()
	users := filepath.Join(dir, "users.json")
	file := filepath.Join(dir, "settings.json")
	env := func(string) string { return "" }
	run := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := settingsCommand(args, &out, &errb, env)
		return code, out.String() + errb.String()
	}

	if code, out := run("show", "--users-file", users); code != 0 || !strings.Contains(out, "no settings file") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out := run("reset", "--users-file", users); code != 0 || !strings.Contains(out, "nothing to reset") {
		t.Fatalf("%d %q", code, out)
	}
	if err := os.WriteFile(file, []byte(`{"version":1,"values":{"read-only":"false"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := run("show", "--users-file="+users); code != 0 || !strings.Contains(out, `"read-only":"false"`) || !strings.Contains(out, file) {
		t.Fatalf("%d %q", code, out)
	}
	if code, out := run("reset", "--users-file="+users); code != 0 || !strings.Contains(out, "removed") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
	for _, args := range [][]string{nil, {"bogus"}, {"show"}, {"reset", "--users-file", users, "extra"}} {
		if code, _ := run(args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	if code, out := run("-h"); code != 0 || !strings.Contains(out, "k9w settings reset") {
		t.Fatalf("%d %q", code, out)
	}
}
