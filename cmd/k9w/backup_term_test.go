package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// What a backup names cannot drive the terminal: escape sequences, carriage
// returns and text-reordering controls are shown escaped.
func TestTermSafe(t *testing.T) {
	in := "https://k9w.example\x1b]0;owned\x07/\r\nns\u202etxt.exe\tok"
	got := termSafe(in)
	for _, bad := range []string{"\x1b", "\x07", "\r", "\u202e"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%q kept %q", got, bad)
		}
	}
	if !strings.Contains(got, `\u001b]0;owned\u0007`) || !strings.Contains(got, "\n") || !strings.Contains(got, "\tok") {
		t.Fatalf("got %q", got)
	}
}

func TestPassphraseFileReadableByOthersWarns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	f := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(f, []byte("correct horse battery staple\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	if _, err := readPassphrase(f, bufio.NewReader(strings.NewReader("")), nil, &errOut, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "can be read by other users") {
		t.Fatalf("no warning: %q", errOut.String())
	}
	errOut.Reset()
	if err := os.Chmod(f, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPassphrase(f, bufio.NewReader(strings.NewReader("")), nil, &errOut, false); err != nil || errOut.Len() != 0 {
		t.Fatalf("0600: %v %q", err, errOut.String())
	}
}
