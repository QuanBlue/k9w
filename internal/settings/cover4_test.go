package settings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/filelock"
)

// Off Unix there is no file lock: lock succeeds with a no-op unlock.
func TestLockWithoutFileLocks(t *testing.T) {
	old := lockFile
	lockFile = func(string) (func(), error) { return nil, filelock.ErrUnsupported }
	t.Cleanup(func() { lockFile = old })
	p := filepath.Join(t.TempDir(), FileName)
	unlock, err := lock(p)
	if err != nil || unlock == nil {
		t.Fatalf("lock = %v, unlock nil: %v", err, unlock == nil)
	}
	unlock()
	// Any other lock error is returned.
	want := errors.New("boom")
	lockFile = func(string) (func(), error) { return nil, want }
	if _, err := lock(p); !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
}

// A file whose deadline cannot be encoded is refused before anything is written.
func TestSaveEncodeError(t *testing.T) {
	p := filepath.Join(t.TempDir(), FileName)
	f := &File{Version: Version, Pending: &Pending{Deadline: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}}
	if err := save(p, f, nil); err == nil || !strings.Contains(err.Error(), "year") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file written: %v", err)
	}
}

// failFile is a temp file whose step `fail` errors.
type failFile struct {
	tempFile
	fail string
	err  error
}

func (f *failFile) Chmod(m os.FileMode) error {
	if f.fail == "chmod" {
		return f.err
	}
	return f.tempFile.Chmod(m)
}

func (f *failFile) Write(b []byte) (int, error) {
	if f.fail == "write" {
		return 0, f.err
	}
	return f.tempFile.Write(b)
}

func (f *failFile) Sync() error {
	if f.fail == "sync" {
		return f.err
	}
	return f.tempFile.Sync()
}

func (f *failFile) Close() error {
	err := f.tempFile.Close()
	if f.fail == "close" {
		return f.err
	}
	return err
}

// Every failing step of the write leaves the old file in place and no temp file.
func TestSaveTempFileErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, FileName)
	old := &File{Version: Version, Values: map[string]string{"read-only": "true"}}
	if err := save(p, old, nil); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	orig := createTemp
	t.Cleanup(func() { createTemp = orig })
	for _, step := range []string{"chmod", "write", "sync", "close"} {
		want := errors.New(step + " failed")
		createTemp = func(dir, pattern string) (tempFile, error) {
			f, err := orig(dir, pattern)
			if err != nil {
				return nil, err
			}
			return &failFile{tempFile: f, fail: step, err: want}, nil
		}
		err := save(p, &File{Version: Version, Values: map[string]string{"read-only": "false"}}, nil)
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v", step, err)
		}
		if after, _ := os.ReadFile(p); string(after) != string(before) {
			t.Fatalf("%s: the file changed: %s", step, after)
		}
		left, _ := filepath.Glob(filepath.Join(dir, ".settings-*.tmp"))
		if len(left) != 0 {
			t.Fatalf("%s: temp files left: %v", step, left)
		}
	}
}
