package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func key32() []byte { return bytes.Repeat([]byte{7}, store.KeySize) }

// webEnv has no token file: the token is the admin console's.
func webEnv(t *testing.T, change func(*Options)) *env {
	return newEnv(t, func(o *Options) {
		o.TokenFile, o.TokenKey = "", key32()
		o.Tick, o.PollTimeout, o.LeaseTTL = 20*time.Millisecond, time.Second, 600*time.Millisecond
		o.Now = time.Now
		if change != nil {
			change(o)
		}
	})
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out: " + what)
		}
	}
}

func TestWebTokenIsSealedAndNeverShown(t *testing.T) {
	e := webEnv(t, nil)
	ctx := t.Context()
	v, err := e.s.View(ctx)
	if err != nil || v.TokenSet || !v.TokenStorable || v.TokenSource != "" || !strings.Contains(v.TokenProblem, "Admin > Alerts") {
		t.Fatalf("before: %+v %v", v, err)
	}
	for _, bad := range []string{"", "nope", "12:short", testToken + " x"} {
		if err := e.s.SetToken(ctx, bad, "root"); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "nope") {
			t.Fatalf("token %q: %v", bad, err)
		}
	}
	if err := e.s.SetToken(ctx, "  "+testToken+"\n", "root"); err != nil {
		t.Fatal(err)
	}
	v, err = e.s.View(ctx)
	if err != nil || !v.TokenSet || v.TokenSource != SourceWeb || v.TokenProblem != "" {
		t.Fatalf("after: %+v %v", v, err)
	}
	out, _ := json.Marshal(v)
	if strings.Contains(string(out), testToken) || strings.Contains(string(out), "SECRET-token") {
		t.Fatalf("the view holds the token: %s", out)
	}
	// At rest: sealed, in no key as plain text.
	snap, _ := e.s.o.Backend.Load(ctx)
	for k, raw := range snap.Data {
		if strings.Contains(string(raw), "SECRET-token") {
			t.Fatalf("key %s holds the token in plain text", k)
		}
	}
	if len(snap.Data[keyToken]) == 0 {
		t.Fatal("no token record")
	}
	if c, err := e.s.client(); err != nil || c.token != testToken {
		t.Fatalf("client %v", err)
	}
	// Another key cannot open it: it counts as unset, with a reason.
	other := webEnv(t, func(o *Options) { o.Backend, o.TokenKey = e.s.o.Backend, bytes.Repeat([]byte{9}, store.KeySize) })
	v, _ = other.s.View(ctx)
	if v.TokenSet || !strings.Contains(v.TokenProblem, "set it again") {
		t.Fatalf("wrong key: %+v", v)
	}
	if err := e.s.ClearToken(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ = e.s.View(ctx); v.TokenSet {
		t.Fatalf("cleared: %+v", v)
	}
	if err := e.s.ClearToken(ctx); err != nil { // nothing to clear
		t.Fatal(err)
	}
}

func TestTokenFileWinsOverTheWebToken(t *testing.T) {
	ctx := t.Context()
	shared := store.NewMemoryBackend()
	web := webEnv(t, func(o *Options) { o.Backend = shared })
	if err := web.s.SetToken(ctx, "999999:another-token-0123456789", "root"); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Backend, o.TokenKey = shared, key32() }) // with a token file
	v, err := e.s.View(ctx)
	if err != nil || !v.TokenSet || v.TokenSource != SourceFile || v.TokenStorable {
		t.Fatalf("view %+v %v", v, err)
	}
	if c, err := e.s.client(); err != nil || c.token != testToken {
		t.Fatalf("the file's token must be used: %v", err)
	}
	if err := e.s.SetToken(ctx, testToken, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("set: %v", err)
	}
	if err := e.s.ClearToken(ctx); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("clear: %v", err)
	}
	// A file that cannot be used does not fall back to the web token.
	if err := os.WriteFile(e.s.o.TokenFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.client(); err == nil {
		t.Fatal("an empty file fell back to the web token")
	}
}

func TestNoKeyNoWebToken(t *testing.T) {
	e := webEnv(t, func(o *Options) { o.TokenKey = nil })
	if err := e.s.SetToken(t.Context(), testToken, "root"); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("%v", err)
	}
	if v, _ := e.s.View(t.Context()); v.TokenStorable {
		t.Fatal("storable without a key")
	}
}

func TestSwitchDefaultAndOverride(t *testing.T) {
	ctx := t.Context()
	for _, def := range []bool{false, true} {
		e := webEnv(t, func(o *Options) { o.Enabled = def })
		v, err := e.s.View(ctx)
		if err != nil || v.Enabled != def || v.EnabledSource != SourceDeployment || v.DeploymentEnabled != def {
			t.Fatalf("default %v: %+v %v", def, v, err)
		}
		if err := e.s.SetEnabled(ctx, !def, "root"); err != nil {
			t.Fatal(err)
		}
		v, _ = e.s.View(ctx)
		if v.Enabled != !def || v.EnabledSource != SourceWeb || v.DeploymentEnabled != def {
			t.Fatalf("override of %v: %+v", def, v)
		}
	}
}

func TestSwitchStartsAndStopsThePollerWithoutRestart(t *testing.T) {
	ctx := t.Context()
	e := webEnv(t, func(o *Options) { o.Enabled = false })
	if err := e.s.SetToken(ctx, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()

	time.Sleep(300 * time.Millisecond)
	if n := e.tg.pollCount(); n != 0 {
		t.Fatalf("polled %d times while off", n)
	}
	// Events are not collected while off.
	e.s.Notify(Event{Kind: KindSecurity, Name: "x"})
	if len(e.s.events) != 0 {
		t.Fatal("an event was taken while off")
	}

	if err := e.s.SetEnabled(ctx, true, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "polling after the switch is on", func() bool { return e.tg.pollCount() > 0 })

	if err := e.s.SetEnabled(ctx, false, "root"); err != nil {
		t.Fatal(err)
	}
	// The claim is given up, and polling stops.
	waitFor(t, "the claim is released", func() bool {
		l, _ := read[lease](ctx, e.s.o.Backend, keyLease)
		return l.Holder == ""
	})
	time.Sleep(100 * time.Millisecond)
	n := e.tg.pollCount()
	time.Sleep(400 * time.Millisecond)
	if m := e.tg.pollCount(); m > n+1 {
		t.Fatalf("still polling after the switch was turned off: %d -> %d", n, m)
	}
}

func TestSwitchReachesAnotherReplicaThroughTheStore(t *testing.T) {
	ctx := t.Context()
	shared := store.NewMemoryBackend()
	a := webEnv(t, func(o *Options) { o.Backend = shared })
	b := webEnv(t, func(o *Options) { o.Backend = shared })
	b.s.o.APIBase = a.tg.URL // b talks to a's Telegram stub
	b.s.Start()              // b is never told here: it reads the store
	defer b.s.Close()
	if err := a.s.SetToken(ctx, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := a.s.SetEnabled(ctx, true, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "b polls with the token and the switch set through a", func() bool { return a.tg.pollCount() > 0 })
}

func TestPollerPicksUpANewWebToken(t *testing.T) {
	ctx := t.Context()
	e := webEnv(t, func(o *Options) { o.Enabled = true })
	e.s.Start()
	defer e.s.Close()
	time.Sleep(200 * time.Millisecond)
	if n := e.tg.pollCount(); n != 0 {
		t.Fatalf("polled %d times without a token", n)
	}
	v, _ := e.s.View(ctx)
	if v.TokenSet || v.Status.LastError == "" {
		t.Fatalf("status without a token: %+v", v)
	}
	if err := e.s.SetToken(ctx, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "polling with the new token", func() bool { return e.tg.pollCount() > 0 })
	if v, _ = e.s.View(ctx); !v.TokenSet || v.Status.BotName == "" {
		t.Fatalf("view %+v", v)
	}
	// Clearing it stops the polling; the logs never hold the token.
	if err := e.s.ClearToken(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1300 * time.Millisecond)
	n := e.tg.pollCount()
	time.Sleep(300 * time.Millisecond)
	if m := e.tg.pollCount(); m != n {
		t.Fatalf("polling went on without a token: %d -> %d", n, m)
	}
	if strings.Contains(e.logs.String(), "SECRET-token") {
		t.Fatal("the log holds the token")
	}
}

func TestCheckAcceptsTheNewKeys(t *testing.T) {
	data := map[string][]byte{keySwitch: []byte(`{"set":true,"enabled":true}`), keyToken: []byte(`{"sealed":"AAEC"}`)}
	if err := Check(data); err != nil {
		t.Fatal(err)
	}
	data[keySwitch] = []byte(`{`)
	if err := Check(data); err == nil {
		t.Fatal("a broken switch passed")
	}
}
