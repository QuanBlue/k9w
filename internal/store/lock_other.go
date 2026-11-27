//go:build !unix

package store

import "errors"

// lockFile is not implemented off Unix. Writing without a lock could lose
// updates, so the file store refuses to write instead.
func lockFile(string) (func(), error) {
	return nil, errors.New("store: the file store needs a Unix system for file locking")
}
