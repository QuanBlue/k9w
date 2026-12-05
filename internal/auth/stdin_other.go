//go:build !unix

package auth

import (
	"os"
	"time"
)

// readyWithin cannot peek at a pipe on this platform without reading it: the
// check of a piped password is skipped rather than risk blocking.
func readyWithin(*os.File, time.Duration) bool { return false }
