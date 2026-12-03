//go:build unix

package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/filelock"
)

// A writer that holds the settings lock (a restore) and replaces the file
// cannot be overwritten by UpdateIf: the token check waits for the lock, so it
// sees the new file and refuses. Before, the check and the rename were not
// covered by a lock another process shares, and a restore landing between them
// was overwritten.
func TestUpdateIfWaitsForTheFileLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s := NewStore(path)
	if _, err := s.Update(func(f *File) error { f.Values = map[string]string{"read-only": "true"}; return nil }); err != nil {
		t.Fatal(err)
	}
	_, token, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	unlock, err := filelock.Lock(LockPath(path))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.UpdateIf(token, func(f *File) error { f.Values["read-only"] = "false"; return nil })
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("UpdateIf did not wait for the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	// The "restore" replaces the file while it holds the lock.
	restored := &File{Values: map[string]string{"read-only": "true", "log-level": "debug"}}
	if err := save(path, restored, nil); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-done; !errors.Is(err, ErrChanged) {
		t.Fatalf("UpdateIf after a restore: %v, want ErrChanged", err)
	}
	got, err := s.Load()
	if err != nil || got.Values["log-level"] != "debug" || got.Values["read-only"] != "true" {
		t.Fatalf("the restored file was overwritten: %+v %v", got, err)
	}
	if _, err := os.Stat(LockPath(path)); err != nil {
		t.Fatalf("lock file: %v", err)
	}
}
