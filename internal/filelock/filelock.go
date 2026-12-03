// Package filelock takes an exclusive advisory lock on a file, so that the
// processes and goroutines that write one data file take turns.
package filelock

import "errors"

// ErrUnsupported is returned by Lock off Unix.
var ErrUnsupported = errors.New("filelock: file locking needs a Unix system")
