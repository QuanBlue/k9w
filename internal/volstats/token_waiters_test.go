package volstats

import (
	"context"
	"errors"
	"testing"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// A token request that several callers wait on is abandoned only when the last
// of them gives up.
func TestTokenRequestIsDroppedWithItsLastWaiter(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	cs := fake.NewClientset()
	cs.PrependReactor("create", "serviceaccounts", func(k8stesting.Action) (bool, runtime.Object, error) {
		<-release
		return true, &authv1.TokenRequest{}, nil
	})
	r := NewRequestedToken(cs, "k9w", "k9w-volstats")
	waiters := func(want int) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			r.mu.Lock()
			got := 0
			if r.call != nil {
				got = r.call.waiters
			}
			r.mu.Unlock()
			if got == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%d waiters, want %d", got, want)
			}
		}
	}
	errs := make(chan error)
	ask := func() context.CancelFunc {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			_, err := r.Token(ctx)
			errs <- err
		}()
		return cancel
	}
	first := ask()
	waiters(1)
	second := ask()
	waiters(2)
	for _, cancel := range []context.CancelFunc{first, second} {
		cancel()
		if err := <-errs; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	waiters(0)
}
