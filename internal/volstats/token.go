package volstats

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// TokenSource gives the bearer token for the kubelets and for listing nodes.
// Its errors never contain the token.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// FileToken reads a token from a file on every call, so a rotated or
// projected token is picked up.
type FileToken string

// Token implements TokenSource.
func (f FileToken) Token(context.Context) (string, error) {
	b, err := os.ReadFile(string(f))
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return "", fmt.Errorf("volume stats token file: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", errors.New("volume stats token file is empty")
	}
	return t, nil
}

// Short-lived tokens of the dedicated ServiceAccount.
const (
	tokenLifetime = 15 * time.Minute
	// tokenRefresh is how long before its end a token is replaced.
	tokenRefresh = 3 * time.Minute
)

const tokenRequestTimeout = 20 * time.Second

type tokenCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int // guarded by r.mu
	token   string
	err     error
}

// RequestedToken asks the API server for short-lived tokens of a ServiceAccount
// (the TokenRequest API) and keeps one until shortly before it expires. The
// client needs only "create" on serviceaccounts/token of that one account.
type RequestedToken struct {
	cs        kubernetes.Interface
	namespace string
	name      string
	now       func() time.Time

	mu    sync.Mutex
	token string
	until time.Time
	call  *tokenCall
}

// NewRequestedToken returns a token source for the ServiceAccount name in namespace.
func NewRequestedToken(cs kubernetes.Interface, namespace, name string) *RequestedToken {
	return &RequestedToken{cs: cs, namespace: namespace, name: name, now: time.Now}
}

// Token implements TokenSource. Concurrent callers share one in-flight
// TokenRequest without holding r.mu across network I/O.
func (r *RequestedToken) Token(ctx context.Context) (string, error) {
	r.mu.Lock()
	if r.token != "" && r.now().Before(r.until.Add(-tokenRefresh)) {
		tok := r.token
		r.mu.Unlock()
		return tok, nil
	}
	call := r.call
	if call == nil {
		tctx, cancel := context.WithTimeout(context.Background(), tokenRequestTimeout)
		call = &tokenCall{done: make(chan struct{}), cancel: cancel, waiters: 1}
		r.call = call
		go func() {
			defer cancel()
			secs := int64(tokenLifetime / time.Second)
			tr, err := r.cs.CoreV1().ServiceAccounts(r.namespace).CreateToken(tctx, r.name,
				&authv1.TokenRequest{Spec: authv1.TokenRequestSpec{ExpirationSeconds: &secs}}, metav1.CreateOptions{})
			var tok string
			var until time.Time
			if err != nil {
				err = fmt.Errorf("requesting a token for ServiceAccount %s/%s: %w", r.namespace, r.name, err)
			} else if tr.Status.Token == "" {
				err = errors.New("the API server returned an empty token")
			} else {
				tok = tr.Status.Token
				until = tr.Status.ExpirationTimestamp.Time
				if until.IsZero() {
					until = r.now().Add(tokenLifetime)
				}
			}
			r.mu.Lock()
			if err == nil {
				r.token, r.until = tok, until
			}
			call.token, call.err = tok, err
			if r.call == call {
				r.call = nil
			}
			r.mu.Unlock()
			close(call.done)
		}()
	} else {
		call.waiters++
	}
	r.mu.Unlock()

	select {
	case <-call.done:
		return call.token, call.err
	case <-ctx.Done():
		r.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			call.cancel()
			if r.call == call {
				r.call = nil
			}
		}
		r.mu.Unlock()
		return "", ctx.Err()
	}
}

// bearer adds the token to every request.
type bearer struct {
	src  TokenSource
	next http.RoundTripper
}

func (b bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	t, err := b.src.Token(req.Context())
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+t)
	return b.next.RoundTrip(r)
}
