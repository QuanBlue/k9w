package clusters

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// authz-8 of assessment 1: the test told "refused", "no answer", "does not
// resolve" and "TLS handshake failed" apart, a port-scan oracle.
func TestErrorClassMergesFailuresBeforeTLS(t *testing.T) {
	for _, err := range []error{
		errors.New("dial tcp 10.0.0.1:443: connect: connection refused"),
		fmt.Errorf("get: %w", context.DeadlineExceeded),
		errors.New("dial tcp: lookup nope.example: no such host"),
		errors.New("tls: first record does not look like a TLS handshake"),
		errors.New("http: server gave HTTP response to HTTPS client"),
		errors.New("remote error: tls: handshake failure"),
		errors.New("EOF"),
	} {
		if got := errorClass(err); got != Unreachable {
			t.Errorf("errorClass(%q) = %q, want the one unreachable answer", err, got)
		}
	}
	if got := errorClass(errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority")); got == Unreachable {
		t.Error("an untrusted certificate (a TLS server answered) is reported as unreachable")
	}
}
