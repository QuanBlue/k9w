package auth

import (
	"strings"
	"testing"
)

func TestCLIRejectsEmptyUsersFile(t *testing.T) {
	for _, args := range [][]string{
		{"list", "--users-file="},
		{"list", "--users-file", ""},
		{"list", "-users-file="},
	} {
		r := runCLI(t, CLIDeps{}, "", args...)
		if r.code != 2 || !strings.Contains(r.stderr, "non-empty path") {
			t.Errorf("%q: code %d err %q", args, r.code, r.stderr)
		}
	}
}
