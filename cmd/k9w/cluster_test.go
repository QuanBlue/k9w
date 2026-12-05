package main

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func noLog() (io.WriteCloser, error) { return nil, io.ErrClosedPipe }

func TestClusterDepsReadsTheServersVariables(t *testing.T) {
	env := map[string]string{
		"K9W_GROUPS": "k9w:viewer,ops", "K9W_USERS_FILE": "/data/users.json",
		"K9W_CLUSTER_ALLOW_CIDRS": "10.0.0.0/8, 192.168.1.5", "K9W_CLUSTER_DENY_CIDRS": "10.9.0.0/16",
	}
	args, deps, done, err := clusterDeps([]string{"list"}, io.Discard, func(k string) string { return env[k] }, noLog)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if strings.Join(args, " ") != "--users-file /data/users.json list" {
		t.Fatalf("%v", args)
	}
	if strings.Join(deps.Groups, ",") != "k9w:viewer,ops" || len(deps.Allow) != 2 || len(deps.Deny) != 1 || deps.Auditor != nil || len(deps.Own) != 0 {
		t.Fatalf("%+v", deps)
	}
	// An explicit --users-file wins over the variable.
	args, _, _, _ = clusterDeps([]string{"--users-file=/other", "list"}, io.Discard, func(k string) string { return env[k] }, noLog)
	if strings.Contains(strings.Join(args, " "), "/data") {
		t.Fatalf("%v", args)
	}
	for _, bad := range []string{"K9W_GROUPS", "K9W_CLUSTER_ALLOW_CIDRS", "K9W_CLUSTER_DENY_CIDRS"} {
		_, _, _, err := clusterDeps([]string{"list"}, io.Discard, func(k string) string {
			if k == bad {
				return "system:masters, nope/33"
			}
			return ""
		}, noLog)
		if err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// In a pod without a users file k9w's own cluster is refused, and the audit
// lines go to the container log as well when there is one.
func TestClusterDepsInACluster(t *testing.T) {
	var log bytes.Buffer
	var stderr bytes.Buffer
	_, deps, done, err := clusterDeps([]string{"delete", "x"}, &stderr, func(k string) string {
		if k == "KUBERNETES_SERVICE_HOST" {
			return "10.96.0.1"
		}
		return ""
	}, func() (io.WriteCloser, error) { return nopCloser{&log}, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if len(deps.Own) != 1 || deps.Own[0].String() != "10.96.0.1" || deps.Auditor == nil {
		t.Fatalf("%+v", deps)
	}
}

func TestClusterCommandHelpAndDispatch(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"cluster", "-h"}, nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "k9w cluster") {
		t.Fatalf("%d %s %s", code, out.String(), errb.String())
	}
	out.Reset()
	uf := filepath.Join(t.TempDir(), "users.json")
	if code := run([]string{"cluster", "list", "--users-file", uf}, nil, &out, &errb); code != 0 || !strings.HasPrefix(out.String(), "ID") {
		t.Fatalf("%d %s %s", code, out.String(), errb.String())
	}
	if !strings.Contains(usage, "k9w cluster") {
		t.Fatal("the usage does not list the command")
	}
}

// The CLI tests connections as the server's install user: K9W_INSTALL_NAME, else
// k9w's namespace in a pod, else "local" (it used to be "local" always, so a test
// of a credential pinned to another install's user said it could not impersonate).
func TestClusterDepsInstallName(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, "local"},
		{map[string]string{"K9W_INSTALL_NAME": "team-x"}, "team-x"},
		{map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "POD_NAMESPACE": "k9w-prod"}, "k9w-prod"},
		{map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "POD_NAMESPACE": "k9w-prod", "K9W_INSTALL_NAME": "blue"}, "blue"},
	} {
		_, deps, done, err := clusterDeps([]string{"list"}, io.Discard, func(k string) string { return c.env[k] }, noLog)
		if err != nil {
			t.Fatalf("%v: %v", c.env, err)
		}
		done()
		if deps.Install != c.want {
			t.Errorf("%v: install %q, want %q", c.env, deps.Install, c.want)
		}
	}
	if _, _, _, err := clusterDeps([]string{"list"}, io.Discard, func(k string) string {
		if k == "K9W_INSTALL_NAME" {
			return "Bad_Name"
		}
		return ""
	}, noLog); err == nil || !strings.Contains(err.Error(), "K9W_INSTALL_NAME") {
		t.Errorf("bad name: %v", err)
	}
}
