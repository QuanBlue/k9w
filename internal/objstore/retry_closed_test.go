package objstore

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"testing"
)

func TestClosedConnectionIsRetried(t *testing.T) {
	err := error(&url.Error{Op: "Put", URL: "http://s3", Err: &net.OpError{Op: "write", Net: "tcp", Err: fmt.Errorf("x: %w", net.ErrClosed)}})
	if !retryableErr(context.Background(), err) {
		t.Error("a connection the storage closed is not retried")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if retryableErr(ctx, err) {
		t.Error("retried after the end of ctx")
	}
}
