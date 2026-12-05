//go:build unix

package filelock

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
)

func TestLockAcquireReleaseAndExclusion(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "data.lock")

	unlock1, err := Lock(lockPath)
	if err != nil {
		t.Fatalf("first Lock failed: %v", err)
	}

	acquired := make(chan struct{})
	var secondHeld atomic.Bool
	done := make(chan error, 1)
	go func() {
		unlock2, err := Lock(lockPath)
		if err != nil {
			done <- err
			return
		}
		secondHeld.Store(true)
		close(acquired)
		unlock2()
		done <- nil
	}()

	// Verify second goroutine has not acquired while first holds the lock (non-blocking check).
	if secondHeld.Load() {
		t.Fatal("second Lock acquired while first lock was still held")
	}
	unlock1()

	<-acquired
	if err := <-done; err != nil {
		t.Fatalf("second Lock failed: %v", err)
	}
}

func TestLockOpenError(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "no-such-dir", "data.lock")
	unlock, err := Lock(missingDir)
	if err == nil {
		unlock()
		t.Fatal("expected error opening lock file in missing directory")
	}
}

func TestLockRetriesOnEINTR(t *testing.T) {
	orig := flock
	t.Cleanup(func() { flock = orig })

	var calls int
	flock = func(fd int, how int) error {
		calls++
		if calls == 1 && how == syscall.LOCK_EX {
			return syscall.EINTR
		}
		return orig(fd, how)
	}

	lockPath := filepath.Join(t.TempDir(), "eintr.lock")
	unlock, err := Lock(lockPath)
	if err != nil {
		t.Fatalf("Lock failed after EINTR: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 flock calls (EINTR + success), got %d", calls)
	}
	unlock()
}

func TestLockFlockError(t *testing.T) {
	orig := flock
	t.Cleanup(func() { flock = orig })

	want := errors.New("flock failed")
	flock = func(fd int, how int) error {
		return want
	}

	lockPath := filepath.Join(t.TempDir(), "err.lock")
	unlock, err := Lock(lockPath)
	if !errors.Is(err, want) {
		if unlock != nil {
			unlock()
		}
		t.Fatalf("expected error %v, got %v", want, err)
	}
}
