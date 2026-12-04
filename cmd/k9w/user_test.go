//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

const fakePassword = "fake-cli-password-for-tests"

func TestHasUsersFile(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{[]string{"list", "--users-file", "/x"}, true},
		{[]string{"list", "--users-file=/x"}, true},
		{[]string{"-users-file=/x", "list"}, true},
		{[]string{"list"}, false},
		{[]string{"add", "users-file"}, false},
		{[]string{"add", "--", "--users-file"}, false},
	} {
		if got := hasUsersFile(tt.args); got != tt.want {
			t.Errorf("%v: %v", tt.args, got)
		}
	}
}

func TestUserCommandLocal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "users.json")
	env := map[string]string{"K9W_USERS_FILE": file, "K9W_GROUPS": "k9w:viewer,team:ops"}
	getenv := func(k string) string { return env[k] }
	noLog := func() (io.WriteCloser, error) {
		t.Fatal("container log used in local mode")
		return nil, nil
	}
	var out, errb bytes.Buffer
	if code := userCommand([]string{"add", "alice", "--password", "--group", "team:ops"}, strings.NewReader(fakePassword+"\n"), &out, &errb, getenv, noLog); code != 0 {
		t.Fatalf("add: %d %s", code, errb.String())
	}
	// The allowlist from K9W_GROUPS applies: k9w:super-admin is not in it.
	errb.Reset()
	if code := userCommand([]string{"add", "bob", "--password", "--group", "k9w:super-admin"}, strings.NewReader(fakePassword+"\n"), &out, &errb, getenv, noLog); code != 1 || !strings.Contains(errb.String(), "allowlist") {
		t.Fatalf("add outside allowlist: %d %s", code, errb.String())
	}
	out.Reset()
	if code := userCommand([]string{"list"}, nil, &out, &errb, getenv, noLog); code != 0 || !strings.Contains(out.String(), "alice") || !strings.Contains(out.String(), "team:ops") {
		t.Fatalf("list: %d %s", code, out.String())
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("users file: %v %v", st, err)
	}
	if b, _ := os.ReadFile(file); bytes.Contains(b, []byte(fakePassword)) {
		t.Fatal("password stored in clear")
	}
	if strings.Contains(out.String()+errb.String(), fakePassword) {
		t.Fatal("password printed")
	}
	env["K9W_GROUPS"] = "system:masters"
	if code := userCommand([]string{"list"}, nil, &out, &errb, getenv, noLog); code != 1 {
		t.Fatalf("reserved group in K9W_GROUPS accepted: %d", code)
	}
}

func TestUserCommandInClusterAudit(t *testing.T) {
	env := map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}
	getenv := func(k string) string { return env[k] }
	var logb bytes.Buffer
	opened := 0
	cl := func() (io.WriteCloser, error) { opened++; return nopCloser{&logb}, nil }
	var errb bytes.Buffer
	args, deps, done, err := userDeps([]string{"disable", "alice"}, &errb, getenv, cl)
	if err != nil || opened != 1 || hasUsersFile(args) || deps.Auditor == nil {
		t.Fatalf("deps: %v %d %v", err, opened, args)
	}
	deps.Auditor.Record(audit.Event{Action: audit.UserDisable, Resource: "users", Name: "alice", Outcome: audit.Success})
	done()
	for name, b := range map[string]*bytes.Buffer{"container log": &logb, "stderr": &errb} {
		var line map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(b.Bytes()), &line); err != nil || line["action"] != "user_disable" || line["name"] != "alice" {
			t.Fatalf("%s: %q %v", name, b.String(), err)
		}
	}
	// No container log: stderr only, with a note.
	errb.Reset()
	failing := func() (io.WriteCloser, error) { return nil, errors.New("PID 1 is not k9w") }
	_, deps, _, err = userDeps([]string{"list"}, &errb, getenv, failing)
	if err != nil || !strings.Contains(errb.String(), "audit lines go to stderr only") {
		t.Fatalf("fallback: %v %s", err, errb.String())
	}
	deps.Auditor.Record(audit.Event{Action: audit.UserList, Outcome: audit.Success})
	if !strings.Contains(errb.String(), `"action":"user_list"`) {
		t.Fatalf("fallback line: %s", errb.String())
	}
	// With a users file the container log is not used, even in a pod.
	if _, _, _, err := userDeps([]string{"list", "--users-file=/x"}, &errb, getenv, func() (io.WriteCloser, error) {
		t.Fatal("container log opened for a users file")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func TestOpenContainerLog(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	// No reader: the open fails instead of hanging.
	if _, err := openContainerLog(self, "/proc/self/exe", fifo); err == nil {
		t.Fatal("opened a pipe without reader")
	}
	r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	w, err := openContainerLog(self, "/proc/self/exe", fifo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "line\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	buf := make([]byte, 16)
	if n, _ := r.Read(buf); string(buf[:n]) != "line\n" {
		t.Fatalf("read %q", buf[:n])
	}
	// PID 1 running another program, or stdout on /dev/null, is refused.
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openContainerLog(self, other, fifo); err == nil || !strings.Contains(err.Error(), "not k9w") {
		t.Fatalf("other exe: %v", err)
	}
	if _, err := openContainerLog(self, "/proc/self/exe", os.DevNull); err == nil {
		t.Fatal("/dev/null accepted")
	}
	if _, err := openContainerLog(self, "/nonexistent/exe", fifo); err == nil {
		t.Fatal("missing /proc entry accepted")
	}
}
