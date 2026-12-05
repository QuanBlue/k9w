package store

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// c4StoreTemp is a tempFile whose steps fail on demand. name points at a real
// file so that the clean-up after a failure can be observed.
type c4StoreTemp struct {
	name                                  string
	chmodErr, writeErr, syncErr, closeErr error
}

func (f *c4StoreTemp) Name() string            { return f.name }
func (f *c4StoreTemp) Chmod(os.FileMode) error { return f.chmodErr }
func (f *c4StoreTemp) Write(b []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(b), nil
}
func (f *c4StoreTemp) Sync() error  { return f.syncErr }
func (f *c4StoreTemp) Close() error { return f.closeErr }

func c4StoreSetCreateTemp(t *testing.T, fn func(dir, pattern string) (tempFile, error)) {
	t.Helper()
	old := createTemp
	createTemp = fn
	t.Cleanup(func() { createTemp = old })
}

func TestC4Store_WriteFileAtomicStepFailures(t *testing.T) {
	boom := errors.New("boom")
	steps := map[string]*c4StoreTemp{
		"chmod": {chmodErr: boom},
		"write": {writeErr: boom},
		"sync":  {syncErr: boom},
		"close": {closeErr: boom},
	}
	for name, ft := range steps {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			tmpName := filepath.Join(dir, "tmpfile")
			if err := os.WriteFile(tmpName, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			ft.name = tmpName
			c4StoreSetCreateTemp(t, func(string, string) (tempFile, error) { return ft, nil })
			err := writeFileAtomic(filepath.Join(dir, "out.json"), []byte("data"))
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want boom", err)
			}
			if _, err := os.Stat(tmpName); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("temporary file was not removed: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "out.json")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("target was written: %v", err)
			}
		})
	}
}

func TestC4Store_WriteFileAtomicRenameAndCreateFailures(t *testing.T) {
	dir := t.TempDir()
	// Rename fails: the temporary file the fake reports does not exist.
	c4StoreSetCreateTemp(t, func(string, string) (tempFile, error) {
		return &c4StoreTemp{name: filepath.Join(dir, "missing", "tmp")}, nil
	})
	if err := writeFileAtomic(filepath.Join(dir, "out.json"), []byte("d")); err == nil {
		t.Fatal("expected a rename error")
	}
	// Creating the temporary file fails: the directory does not exist.
	c4StoreSetCreateTemp(t, func(d, p string) (tempFile, error) { return os.CreateTemp(d, p) })
	if err := writeFileAtomic(filepath.Join(dir, "nodir", "out.json"), []byte("d")); err == nil {
		t.Fatal("expected a create error")
	}
}

func TestC4Store_FileReadFailures(t *testing.T) {
	dir := t.TempDir()
	boom := errors.New("boom")

	// A path below a regular file cannot be opened (ENOTDIR, not "missing").
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewFileBackend(filepath.Join(plain, "x.json")).Load(context.Background())
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want a non-ErrNotExist open error", err)
	}

	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oldStat, oldRead := statOpenFile, readAll
	t.Cleanup(func() { statOpenFile, readAll = oldStat, oldRead })

	statOpenFile = func(*os.File) (fs.FileInfo, error) { return nil, boom }
	if _, err := NewFileBackend(good).Load(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("stat err = %v", err)
	}
	statOpenFile = oldStat

	readAll = func(io.Reader) ([]byte, error) { return nil, boom }
	if _, err := NewFileBackend(good).Load(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("read err = %v", err)
	}
}

func TestC4Store_FileSaveFailures(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	boom := errors.New("boom")

	// The lock file cannot be created: the directory does not exist.
	missing := NewFileBackend(filepath.Join(dir, "nodir", "u.json"))
	if err := missing.Save(ctx, Snapshot{Version: "0"}, nil); err == nil {
		t.Fatal("expected a lock error")
	}

	// A file open to group and others is refused before anything is written.
	loose := filepath.Join(dir, "loose.json")
	if err := os.WriteFile(loose, []byte(`{"version":0}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	err := NewFileBackend(loose).Save(ctx, Snapshot{Version: "0"}, map[string][]byte{"a": {1}})
	if err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("err = %v, want the mode refusal", err)
	}

	// Encoding fails.
	old := jsonMarshalIndent
	jsonMarshalIndent = func(any, string, string) ([]byte, error) { return nil, boom }
	t.Cleanup(func() { jsonMarshalIndent = old })
	ok := NewFileBackend(filepath.Join(dir, "ok.json"))
	if err := ok.Save(ctx, Snapshot{Version: "0"}, nil); !errors.Is(err, boom) {
		t.Fatalf("marshal err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ok.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file written despite the error: %v", err)
	}
}
