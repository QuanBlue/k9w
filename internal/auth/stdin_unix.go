//go:build unix

package auth

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// pollFn is unix.Poll; a variable so that a test can interrupt it.
var pollFn = unix.Poll

// readyWithin reports whether a read of f would not block within d: it has data,
// or its writer is gone (EOF). It never reads.
func readyWithin(f *os.File, d time.Duration) bool {
	deadline := time.Now().Add(d)
	fds := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLIN}}
	for {
		left := time.Until(deadline)
		if left < 0 {
			left = 0
		}
		n, err := pollFn(fds, int(left.Milliseconds()))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err == nil && n > 0 && fds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0
	}
}
