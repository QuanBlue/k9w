package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4ALog is a log sink that several goroutines may write to.
type c4ALog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *c4ALog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *c4ALog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *c4ALog) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

// c4AUsers is a user store whose calls can be made to fail, or to be preceded
// by a concurrent change.
type c4AUsers struct {
	store.Users
	failGet, failList, failCreate, failUpdate, failDelete error
	// gets counts the Get calls; with failGetFrom > 0 every Get after that many fails.
	gets, failGetFrom int
	// beforeUpdate runs before each Update reaches the real store.
	beforeUpdate func()
}

func (u *c4AUsers) Get(ctx context.Context, name string) (store.User, error) {
	u.gets++
	if u.failGet != nil {
		return store.User{}, u.failGet
	}
	if u.failGetFrom > 0 && u.gets > u.failGetFrom {
		return store.User{}, errors.New("test: store down")
	}
	return u.Users.Get(ctx, name)
}

func (u *c4AUsers) List(ctx context.Context) ([]store.User, error) {
	if u.failList != nil {
		return nil, u.failList
	}
	return u.Users.List(ctx)
}

func (u *c4AUsers) Create(ctx context.Context, usr store.User) error {
	if u.failCreate != nil {
		return u.failCreate
	}
	return u.Users.Create(ctx, usr)
}

func (u *c4AUsers) Update(ctx context.Context, name string, fn func(*store.User) error) (store.User, error) {
	if u.beforeUpdate != nil {
		u.beforeUpdate()
	}
	if u.failUpdate != nil {
		return store.User{}, u.failUpdate
	}
	return u.Users.Update(ctx, name, fn)
}

func (u *c4AUsers) Delete(ctx context.Context, name string) error {
	if u.failDelete != nil {
		return u.failDelete
	}
	return u.Users.Delete(ctx, name)
}

// c4AHarness is a harness whose service reads and writes accounts through a
// c4AUsers over the harness's own store (h.users).
func c4AHarness(t *testing.T, mod func(*Options)) (*harness, *c4AUsers, *c4ALog) {
	t.Helper()
	base := store.NewUserStore(store.NewMemoryBackend())
	w := &c4AUsers{Users: base}
	lg := &c4ALog{}
	h := newHarness(t, func(o *Options) {
		o.Users = w
		o.Logger = lg.logger()
		if mod != nil {
			mod(o)
		}
	})
	h.users = base
	return h, w, lg
}

// c4ASess is a session as the admin handlers get it from the checks of the route.
func c4ASess(name string, groups ...string) Session {
	return Session{Username: name, Groups: groups, p: payload{SID: "sid-" + name, User: name}}
}

// c4AReq is a request as the admin handlers get it after the checks of the
// route: with the scope in its context and the path values set.
func c4AReq(method, body string, sc Scope, pathValues ...string) *http.Request {
	r := httptest.NewRequest(method, "https://k9w.example.test/api/admin/x", strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:40000"
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, sc))
	for i := 0; i+1 < len(pathValues); i += 2 {
		r.SetPathValue(pathValues[i], pathValues[i+1])
	}
	return r
}

// c4AUntil spins, yielding, until cond holds.
func c4AUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

// c4AErrIs fails unless err is an *Error with the status and code of want
// (some answers are copies of the shared value, with a Retry-After).
func c4AErrIs(t *testing.T, err error, want *Error) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != want.Code || e.Status != want.Status {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func c4ABase64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func c4AInt(n int64) string { return strconv.FormatInt(n, 10) }
