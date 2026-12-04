//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

// `k9w user delete` removes the account's rows from the access tables of the
// clusters, like the admin console, so that an account created later under the
// same name does not inherit them.
func TestUserDeleteDropsAccessRows(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "users.json")
	env := map[string]string{"K9W_USERS_FILE": file, "K9W_GROUPS": "k9w:viewer,team:ops"}
	getenv := func(k string) string { return env[k] }
	noLog := func() (io.WriteCloser, error) { return nil, nil }
	run := func(stdin string, args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := userCommand(args, strings.NewReader(stdin), &out, &errb, getenv, noLog)
		return code, out.String() + errb.String()
	}
	for _, n := range []string{"alice", "bob"} {
		if code, out := run(fakePassword+"\n", "add", n, "--password", "--group", "team:ops"); code != 0 {
			t.Fatalf("add %s: %d %s", n, code, out)
		}
	}

	// The installation has a clusters store with a table that names both.
	keys, err := store.LoadOrCreateKeys(ctx, store.NewFileBackend(store.DefaultKeysFile(file)))
	if err != nil {
		t.Fatal(err)
	}
	st, err := clusters.NewStore(store.NewFileBackend(store.DefaultClustersFile(file)), keys.TOTP, nil)
	if err != nil {
		t.Fatal(err)
	}
	table := []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleEditor, Namespaces: []string{}},
		{Subject: clusters.SubjectUser, Name: "bob", Role: clusters.RoleViewer, Namespaces: []string{}},
	}
	if err := st.SavePrimaryAccess(ctx, table, clusters.AppliedBaseline, time.Now()); err != nil {
		t.Fatal(err)
	}

	if code, out := run("", "delete", "alice"); code != 0 || strings.Contains(out, "not all removed") {
		t.Fatalf("delete: %d %s", code, out)
	}
	got, _, found, err := st.LoadPrimaryAccess(ctx)
	if err != nil || !found {
		t.Fatalf("%v %v", found, err)
	}
	for _, e := range got {
		if e.Name == "alice" {
			t.Fatalf("the deleted account's row is still in the table: %+v", got)
		}
	}
	if len(got) != 1 || got[0].Name != "bob" {
		t.Fatalf("the others' rows were changed: %+v", got)
	}
}

// An installation with no clusters store has no rows, and deleting is quiet.
func TestUserDeleteWithoutClustersStore(t *testing.T) {
	file := filepath.Join(t.TempDir(), "users.json")
	env := map[string]string{"K9W_USERS_FILE": file, "K9W_GROUPS": "team:ops"}
	getenv := func(k string) string { return env[k] }
	noLog := func() (io.WriteCloser, error) { return nil, nil }
	var out, errb bytes.Buffer
	if code := userCommand([]string{"add", "carol", "--password", "--group", "team:ops"}, strings.NewReader(fakePassword+"\n"), &out, &errb, getenv, noLog); code != 0 {
		t.Fatalf("add: %d %s", code, errb.String())
	}
	errb.Reset()
	if code := userCommand([]string{"delete", "carol"}, nil, &out, &errb, getenv, noLog); code != 0 || strings.Contains(errb.String(), "not all removed") {
		t.Fatalf("delete: %d %s", code, errb.String())
	}
}
