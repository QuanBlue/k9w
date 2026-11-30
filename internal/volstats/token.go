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
}

// NewRequestedToken returns a token source for the ServiceAccount name in namespace.
func NewRequestedToken(cs kubernetes.Interface, namespace, name string) *RequestedToken {
	return &RequestedToken{cs: cs, namespace: namespace, name: name, now: time.Now}
}

// Token implements TokenSource.
func (r *RequestedToken) Token(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.token != "" && r.now().Before(r.until.Add(-tokenRefresh)) {
		return r.token, nil
	}
	secs := int64(tokenLifetime / time.Second)
	tr, err := r.cs.CoreV1().ServiceAccounts(r.namespace).CreateToken(ctx, r.name,
		&authv1.TokenRequest{Spec: authv1.TokenRequestSpec{ExpirationSeconds: &secs}}, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("requesting a token for ServiceAccount %s/%s: %w", r.namespace, r.name, err)
	}
	if tr.Status.Token == "" {
		return "", errors.New("the API server returned an empty token")
	}
	r.token = tr.Status.Token
	r.until = tr.Status.ExpirationTimestamp.Time
	if r.until.IsZero() {
		r.until = r.now().Add(tokenLifetime)
	}
	return r.token, nil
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
