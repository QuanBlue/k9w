package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/backup"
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
	if err := us.Create(ctx, store.User{Username: admin, PasswordHash: "h", Groups: []string{"k9w:super-admin"}}); err != nil {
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

// k9w backup leaves the stored conversations out unless
// --include-conversations; the manifest and the audit line record the
// choice, and the preview of a backup without them says the current ones go.
func TestBackupCLIConversationsChoice(t *testing.T) {
	getenv := func(string) string { return "" }
	src := localInstall(t, "alice")
	pf := filepath.Join(t.TempDir(), "pass")
	const pass = "a passphrase of some length"
	if err := os.WriteFile(pf, []byte(pass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := func(file string) backup.Manifest {
		t.Helper()
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		p, err := backup.NewPassphrase(pass)
		if err != nil {
			t.Fatal(err)
		}
		b, err := backup.Open(f, p)
		if err != nil {
			t.Fatal(err)
		}
		return b.Manifest
	}
	var so, se bytes.Buffer
	without := filepath.Join(t.TempDir(), "without.k9wb")
	if code := backupCommand([]string{"--users-file", src, "--out", without, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("backup: %d %s", code, se.String())
	}
	if manifest(without).Conversations || !strings.Contains(se.String(), "conversations=excluded") || !strings.Contains(se.String(), "no conversations (not included)") {
		t.Fatalf("default backup: %s", se.String())
	}
	se.Reset()
	with := filepath.Join(t.TempDir(), "with.k9wb")
	if code := backupCommand([]string{"--users-file", src, "--out", with, "--passphrase-file", pf, "--include-conversations"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("backup: %d %s", code, se.String())
	}
	if !manifest(with).Conversations || !strings.Contains(se.String(), "conversations=included") || !strings.Contains(se.String(), "0 conversations") || !strings.Contains(se.String(), "every user's AI conversations") {
		t.Fatalf("--include-conversations: %s", se.String())
	}

	dst := localInstall(t, "bob")
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", without, "--passphrase-file", pf, "--dry-run"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("dry run: %d %s", code, se.String())
	}
	if !strings.Contains(se.String(), "Stored AI conversations: not in this backup; the current ones will be deleted.") || !regexp.MustCompile(`AI conversations +not in this backup +0 \(deleted\)`).MatchString(se.String()) {
		t.Fatalf("dry run of a backup without conversations: %s", se.String())
	}
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--in", with, "--passphrase-file", pf, "--dry-run"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("dry run: %d %s", code, se.String())
	}
	if strings.Contains(se.String(), "not in this backup") || !regexp.MustCompile(`AI conversations +0 +0`).MatchString(se.String()) {
		t.Fatalf("dry run of a backup with conversations: %s", se.String())
	}
}

func TestRestoreNeedsAPlace(t *testing.T) {
	var so, se bytes.Buffer
	if code := restoreCommand([]string{"--in", "x"}, strings.NewReader(""), &so, &se, func(string) string { return "" }, noContainerLog); code != 2 || !strings.Contains(se.String(), "say where") {
		t.Fatalf("%d %s", code, se.String())
	}
}
