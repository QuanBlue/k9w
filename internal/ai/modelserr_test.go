package ai

import (
	"context"
	"errors"
	"testing"
)

// ai-9 of assessment 1: the model-list probe told refused, no answer, an
// unresolvable name and a failed handshake apart.
func TestModelsTransportMergesFailuresBeforeAnAnswer(t *testing.T) {
	ctx := context.Background()
	for _, err := range []error{
		errors.New("dial tcp 10.0.0.1:443: connect: connection refused"),
		errors.New("dial tcp: lookup nope.example: no such host"),
		errors.New("tls: first record does not look like a TLS handshake"),
		errors.New("http: server gave HTTP response to HTTPS client"),
	} {
		if got := modelsTransport(ctx, err, ""); got != modelsUnreachable {
			t.Errorf("modelsTransport(%q) = %q", err, got)
		}
	}
	dead, cancel := context.WithTimeout(ctx, 0)
	defer cancel()
	<-dead.Done()
	if got := modelsTransport(dead, errors.New("context deadline exceeded"), ""); got != modelsUnreachable {
		t.Errorf("timeout: %q", got)
	}
}
