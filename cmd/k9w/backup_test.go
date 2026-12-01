package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// localInstall makes a local-mode data directory with one admin.
func localInstall(t *testing.T, admin string) string {
	t.Helper()
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	ctx := context.Background()
	kb := store.NewFileBackend(store.DefaultKeysFile(uf))
	keys, err := store.LoadOrCreateKeys(ctx, kb)
	if err != nil {
		t.Fatal(err)
	}
	us, err := store.NewUserStoreWithKeys(store.NewFileBackend(uf), keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := us.FinishIntegrityMigration(ctx, kb); err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, store.User{Username: admin, PasswordHash: "h", Groups: []string{"k9w:admin"}}); err != nil {
		t.Fatal(err)
	}
	return uf
}

func noContainerLog() (io.WriteCloser, error) { return nil, os.ErrNotExist }

func TestBackupRestoreCLILocal(t *testing.T) {
	getenv := func(string) string { return "" }
	src := localInstall(t, "alice")
	dst := localInstall(t, "bob")
	pf := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(pf, []byte("a passphrase of some length\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "b.k9wb")
	var so, se bytes.Buffer
	if code := backupCommand([]string{"--users-file", src, "--out", out, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("backup: %d %s", code, se.String())
	}
	if st, err := os.Stat(out); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("backup file: %v %v", st, err)
	}
	if !strings.Contains(se.String(), "1 users (1 admins)") || !strings.Contains(se.String(), `"action":"backup_export"`) {
		t.Fatalf("backup output: %s", se.String())
	}
	// It never overwrites a file.
	se.Reset()
	if code := backupCommand([]string{"--users-file", src, "--out", out, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 1 {
		t.Fatalf("second backup to the same file: %d", code)
	}

	// The passphrase on standard input, a short one refused.
	se.Reset()
	if code := backupCommand([]string{"--users-file", src, "--out", "-", "--passphrase-file", "-"}, strings.NewReader("short\n"), &so, &se, getenv, noContainerLog); code != 2 || !strings.Contains(se.String(), "16 characters") {
		t.Fatalf("short passphrase: %d %s", code, se.String())
	}

	// Dry run: preview only.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", out, "--passphrase-file", pf, "--dry-run"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("dry run: %d %s", code, se.String())
	}
	if !strings.Contains(se.String(), "Dry run: nothing was written") || !strings.Contains(se.String(), "users (admins)") {
		t.Fatalf("dry run output: %s", se.String())
	}

	// Wrong confirmation.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", out, "--passphrase-file", pf, "--yes-i-typed", "k9w"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 2 {
		t.Fatalf("wrong confirmation: %d %s", code, se.String())
	}
	// Wrong passphrase.
	bad := filepath.Join(t.TempDir(), "bad")
	_ = os.WriteFile(bad, []byte("another passphrase, wrong\n"), 0o600)
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", out, "--passphrase-file", bad, "--yes-i-typed", "restore"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 1 || !strings.Contains(se.String(), "wrong passphrase") || !strings.Contains(se.String(), "Nothing was written") {
		t.Fatalf("wrong passphrase: %d %s", code, se.String())
	}

	// The restore, with the backup on standard input after the passphrase.
	file, _ := os.ReadFile(out)
	in := append([]byte("a passphrase of some length\n"), file...)
	se.Reset()
	so.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", "-", "--passphrase-file", "-", "--yes-i-typed", "restore"}, bytes.NewReader(in), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("restore: %d %s", code, se.String())
	}
	if !strings.Contains(se.String(), `"action":"backup_restore"`) || !strings.Contains(se.String(), "Safety backup") {
		t.Fatalf("restore output: %s", se.String())
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), "k9w-safety-*.k9wb"))
	if len(matches) != 1 {
		t.Fatalf("safety backups %v", matches)
	}
	if st, _ := os.Stat(matches[0]); st.Mode().Perm() != 0o600 {
		t.Fatalf("safety backup mode %v", st.Mode())
	}
	us := store.NewUserStore(store.NewFileBackend(dst))
	l, err := us.List(context.Background())
	if err != nil || len(l) != 1 || l[0].Username != "alice" {
		t.Fatalf("users after restore %+v %v", l, err)
	}

	// The safety backup brings bob back.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", matches[0], "--passphrase-file", pf, "--yes-i-typed", "restore", "--safety-out", filepath.Join(t.TempDir(), "s2.k9wb")}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("restore of the safety backup: %d %s", code, se.String())
	}
	if l, _ := us.List(context.Background()); len(l) != 1 || l[0].Username != "bob" {
		t.Fatalf("users after the safety restore %+v", l)
	}

	// --unlock without a lock.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--unlock"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 || !strings.Contains(se.String(), "no restore lock") {
		t.Fatalf("unlock: %d %s", code, se.String())
	}
}

func TestRestoreNeedsAPlace(t *testing.T) {
	var so, se bytes.Buffer
	if code := restoreCommand([]string{"--in", "x"}, strings.NewReader(""), &so, &se, func(string) string { return "" }, noContainerLog); code != 2 || !strings.Contains(se.String(), "say where") {
		t.Fatalf("%d %s", code, se.String())
	}
}
