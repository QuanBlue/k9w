//go:build unix

package auth

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestC4AuthB_ReadyWithinRetriesAfterASignal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := w.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	old := pollFn
	defer func() { pollFn = old }()
	calls := 0
	pollFn = func(fds []unix.PollFd, ms int) (int, error) {
		calls++
		if calls == 1 {
			return -1, unix.EINTR
		}
		return old(fds, ms)
	}
	if !readyWithin(r, time.Minute) {
		t.Fatal("a pipe with data is not ready")
	}
	if calls != 2 {
		t.Fatalf("polled %d times, want a retry after the interrupted call", calls)
	}
}

func TestC4AuthB_ReadyWithinPastItsDeadline(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	// Nothing to read and no time left: it answers at once, without blocking.
	if readyWithin(r, -time.Second) {
		t.Fatal("an empty pipe is ready")
	}
	if _, err := w.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	if !readyWithin(r, -time.Second) {
		t.Fatal("a pipe with data is not ready")
	}
}
