//go:build unix

package filelock

import (
	"os"
	"syscall"
)

// flock is a package var so tests can exercise EINTR retry and error paths.
var flock = syscall.Flock

// Lock takes an exclusive advisory lock on path, creating it if needed, and
// returns the function that releases it. The lock lives on a separate file
// because a data file is replaced by rename, which would leave a lock on the
// old inode. A process must not take the same lock twice: a second Lock waits
// for the first to be released.
func Lock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
