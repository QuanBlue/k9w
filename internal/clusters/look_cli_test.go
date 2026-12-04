package clusters

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// `k9w cluster look` shows and sets the label and colour, of the primary cluster too, and
// `cluster add` takes them; what the web refuses is refused.
func TestClusterLookCommand(t *testing.T) {
	remote := newFakeAPI(t, true)
	dir := t.TempDir()
	users := filepath.Join(dir, "users.json")
	kc := kubeconfigFile(t, dir, remote.srv.URL, remote.ca(), "t")
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := RunCommand(context.Background(), append(args, "--users-file", users), &out, &errb, CLIDeps{})
		return code, out.String(), errb.String()
	}
	want := func(code int, text string, args ...string) {
		t.Helper()
		got, out, errb := run(args...)
		if got != code || !strings.Contains(out+errb, text) {
			t.Fatalf("%v: exit %d, output %q %q; want %d with %q", args, got, out, errb, code, text)
		}
	}
	want(0, "added", "add", "--id", "prod", "--kubeconfig", kc, "--force", "--label", "PROD", "--color", "red")
	want(0, `cluster prod: label "PROD", color "red"`, "look", "prod")
	want(0, `label "PROD", color "yellow"`, "look", "prod", "--color", "yellow")
	want(0, `cluster default: label "", color ""`, "look", "default")
	want(0, `label "lab", color "green"`, "look", "default", "--label=lab", "--color=green")
	want(0, `cluster default: label "lab", color "green"`, "look", "default")
	want(0, `label "", color "green"`, "look", "default", "--label", "")
	want(1, "color: one of", "look", "prod", "--color", "#f00")
	want(1, "label: at most 16", "look", "prod", "--label", "<b>")
	want(1, `cluster "nope" does not exist`, "look", "nope", "--label", "x")
	want(1, `cluster "nope" does not exist`, "look", "nope")
	want(2, "wrong number of arguments", "look")
	want(0, `label "PROD", color "yellow"`, "look", "prod")
}
