package main

import (
	"bytes"
	"io"
)

// unsolicited starts the one line of the standard library's HTTP client that
// quotes bytes it received.
const unsolicited = "Unsolicited response received on idle HTTP channel"

// stdLogFilter is where the standard logger writes. Behind a port forward the
// bytes that line quotes are a pod's, and k9w logs no bodies: the line is
// written without them.
type stdLogFilter struct{ w io.Writer }

func (f stdLogFilter) Write(p []byte) (int, error) {
	i := bytes.Index(p, []byte(unsolicited))
	if i < 0 {
		return f.w.Write(p)
	}
	line := append(bytes.Clone(p[:i+len(unsolicited)]), " (content not logged)\n"...)
	if _, err := f.w.Write(line); err != nil {
		return 0, err
	}
	return len(p), nil
}
