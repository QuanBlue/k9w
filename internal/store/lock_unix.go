//go:build unix

package store

import "github.com/QuanBlue/k9w/internal/filelock"

// lockFile takes an exclusive advisory lock on path (filelock.Lock).
func lockFile(path string) (func(), error) { return filelock.Lock(path) }
