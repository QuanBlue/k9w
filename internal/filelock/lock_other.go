//go:build !unix

package filelock

// Lock is not implemented off Unix.
func Lock(string) (func(), error) { return nil, ErrUnsupported }
