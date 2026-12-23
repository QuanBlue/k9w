package objstore

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"syscall"
	"time"
)

// retryDelays are the waits before the second and the third attempt of a
// request that failed in a way worth trying again (retryable): about 200 ms,
// then 600 ms, each ±25 %. A variable for the tests.
var retryDelays = []time.Duration{200 * time.Millisecond, 600 * time.Millisecond}

// jitter spreads d over [0.75 d, 1.25 d], so replicas that failed together do
// not ask again together.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return d*3/4 + rand.N(d/2+1) //nolint:gosec // a spread of waits, not a secret
}

// retryableErr reports a transport error that a second attempt may not meet:
// a connection reset or cut short (net.ErrClosed: the storage closed an idle
// connection just as the request went out), or a timeout. A refused certificate, an
// address the policy refuses, or the end of ctx are not.
func retryableErr(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// retryableStatus reports an answer of the storage that a second attempt may
// not get: too many requests, or a server error other than 501 (an unknown
// feature, which Put handles).
func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status/100 == 5 && status != http.StatusNotImplemented)
}

// sleepCtx waits d, or less when ctx ends (false then).
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
