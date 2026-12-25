package amingest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// countBackend counts the writes.
type countBackend struct {
	store.Backend
	mu    sync.Mutex
	saves int
}

func (c *countBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	err := c.Backend.Save(ctx, base, data)
	// Only the writes of the alerts count, not those of the tokens' last use.
	if err == nil && !bytes.Equal(base.Data[extKey("default")], data[extKey("default")]) {
		c.mu.Lock()
		c.saves++
		c.mu.Unlock()
	}
	return err
}

func (c *countBackend) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.saves }

func newSvc(t *testing.T, b store.Backend, clk *clock, mod func(*Options)) *Service {
	t.Helper()
	o := Options{Backend: b, Now: clk.now}
	if mod != nil {
		mod(&o)
	}
	return New(o)
}

func mkToken(t *testing.T, s *Service, cluster, kind string) string {
	t.Helper()
	_, secret, err := s.CreateToken(context.Background(), cluster, kind, "test", "admin")
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func post(t *testing.T, h http.Handler, path, tok string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const v2Path = "/alertmanager/default/api/v2/alerts"

func alertJSON(name string, extra ...string) string {
	s := fmt.Sprintf(`{"labels":{"alertname":%q,"severity":"critical"`, name)
	for i := 0; i+1 < len(extra); i += 2 {
		s += fmt.Sprintf(`,%q:%q`, extra[i], extra[i+1])
	}
	return s + `},"annotations":{"summary":"s"},"startsAt":"2026-12-18T09:59:00Z"}`
}

func TestParseBodies(t *testing.T) {
	rs, err := parseV2([]byte(`[` + alertJSON("A") + `,` + alertJSON("B") + `]`))
	if err != nil || len(rs) != 2 || rs[0].Labels["alertname"] != "A" {
		t.Fatalf("v2: %v %v", rs, err)
	}
	if _, err := parseV2([]byte(`[] x`)); err == nil {
		t.Error("trailing data accepted")
	}
	if _, err := parseV2([]byte(`{`)); err == nil {
		t.Error("bad json accepted")
	}
	wh := `{"version":"4","groupKey":"k","status":"firing","receiver":"r","alerts":[{"status":"resolved","labels":{"alertname":"A"},"annotations":{},"startsAt":"2026-12-18T09:00:00Z","endsAt":"0001-01-01T00:00:00Z","generatorURL":"http://p","fingerprint":"abc"}]}`
	rs, err = parseWebhook([]byte(wh))
	if err != nil || len(rs) != 1 || rs[0].Status != "resolved" || rs[0].Generator != "http://p" {
		t.Fatalf("webhook: %v %v", rs, err)
	}
	if _, err := parseWebhook([]byte(`{"version":"3","alerts":[]}`)); err == nil {
		t.Error("webhook version 3 accepted")
	}
}

func TestNormalizeLimitsAndTimes(t *testing.T) {
	now := newClock().now()
	good := raw{Labels: map[string]string{"alertname": "A"}}
	e, err := normalize(good, now, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !e.StartsAt.Equal(now) || !e.EndsAt.Equal(now.Add(5*time.Minute)) || !e.Timeout {
		t.Errorf("defaults: starts %v ends %v timeout %v", e.StartsAt, e.EndsAt, e.Timeout)
	}
	// A given end is kept, and in the past it is resolved.
	past := raw{Labels: map[string]string{"alertname": "A"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(-time.Minute)}
	if e, err = normalize(past, now, time.Minute); err != nil || !e.resolved(now) || e.Timeout {
		t.Errorf("past end: %+v %v", e, err)
	}
	// Webhook status resolved with no end ends now.
	if e, err = normalize(raw{Labels: map[string]string{"alertname": "A"}, Status: "resolved"}, now, time.Minute); err != nil || !e.resolved(now) {
		t.Errorf("status resolved: %+v %v", e, err)
	}
	cases := map[string]raw{
		"no labels":         {},
		"no alertname":      {Labels: map[string]string{"a": "b"}},
		"empty alertname":   {Labels: map[string]string{"alertname": ""}},
		"bad label name":    {Labels: map[string]string{"alertname": "A", "bad name": "x"}},
		"empty label name":  {Labels: map[string]string{"alertname": "A", "": "x"}},
		"bad annotation":    {Labels: map[string]string{"alertname": "A"}, Annotations: map[string]string{"a b": "x"}},
		"end before start":  {Labels: map[string]string{"alertname": "A"}, StartsAt: now, EndsAt: now.Add(-time.Hour)},
		"too long a name":   {Labels: map[string]string{"alertname": "A", strings.Repeat("a", MaxLabelName+1): "x"}},
		"too many labels":   {Labels: manyLabels(MaxLabels + 1)},
		"too many annotats": {Labels: map[string]string{"alertname": "A"}, Annotations: manyLabels(MaxAnnotations + 1)},
	}
	for name, r := range cases {
		if _, err := normalize(r, now, time.Minute); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := normalize(raw{Labels: manyLabels(MaxLabels)}, now, time.Minute); err == nil {
		t.Error("40 labels without alertname accepted")
	}
	l := manyLabels(MaxLabels - 1)
	l["alertname"] = "A"
	if _, err := normalize(raw{Labels: l}, now, time.Minute); err != nil {
		t.Errorf("40 labels refused: %v", err)
	}
}

func manyLabels(n int) map[string]string {
	m := map[string]string{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("l%d", i)] = "v"
	}
	return m
}

func TestNormalizeClips(t *testing.T) {
	now := newClock().now()
	r := raw{
		Labels:      map[string]string{"alertname": "A", "big": strings.Repeat("é", 2000)},
		Annotations: map[string]string{"description": strings.Repeat("x", 10000)},
		Generator:   strings.Repeat("g", 5000),
	}
	e, err := normalize(r, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(e.Labels["big"]); n > MaxLabelValue || n < MaxLabelValue-1 {
		t.Errorf("label value %d bytes", n)
	}
	if !strings.HasSuffix(e.Labels["big"], "é") {
		t.Error("clip cut a character")
	}
	if len(e.Annotations["description"]) != MaxAnnotationValue || len(e.Generator) != MaxGeneratorURL {
		t.Errorf("annotation %d generator %d", len(e.Annotations["description"]), len(e.Generator))
	}
	// An alert that is still too big after clipping is refused.
	r = raw{Labels: map[string]string{"alertname": "A"}, Annotations: map[string]string{}}
	for i := 0; i < MaxAnnotations; i++ {
		r.Annotations[fmt.Sprintf("a%d", i)] = strings.Repeat("x", MaxAnnotationValue)
	}
	_, err = normalize(r, now, time.Minute)
	if err == nil || reasonOf(err) != ReasonSize {
		t.Errorf("huge alert: %v", err)
	}
}

func TestHandlerAuth(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	body := `[` + alertJSON("A") + `]`

	if r := post(t, h, v2Path, tok, body); r.Code != 200 || r.Body.Len() != 0 {
		t.Fatalf("bearer: %d %q", r.Code, r.Body.String())
	}
	// Basic authentication: any user, the token as the password.
	req := httptest.NewRequest(http.MethodPost, v2Path, strings.NewReader(body))
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("prom:"+tok)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("basic: %d", rec.Code)
	}
	for name, tk := range map[string]string{"none": "", "wrong": "k9wa_" + strings.Repeat("A", 43), "no prefix": "abc", "huge": strings.Repeat("a", 500)} {
		r := post(t, h, v2Path, tk, body)
		if r.Code != 401 || r.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: %d", name, r.Code)
		}
		var e errBodyJSON
		if json.Unmarshal(r.Body.Bytes(), &e) != nil || e.Code != 401 || e.Message == "" {
			t.Errorf("%s: body %q", name, r.Body.String())
		}
	}
	// A token is bound to its cluster, and an unknown cluster is just 401.
	if r := post(t, h, "/alertmanager/prod/api/v2/alerts", tok, body); r.Code != 401 {
		t.Errorf("other cluster: %d", r.Code)
	}
	if r := post(t, h, "/alertmanager/Not_Valid/api/v2/alerts", tok, body); r.Code != 401 {
		t.Errorf("invalid cluster: %d", r.Code)
	}
	prod := mkToken(t, s, "prod", KindIngest)
	if r := post(t, h, v2Path, prod, body); r.Code != 401 {
		t.Errorf("prod token on default: %d", r.Code)
	}
	if r := post(t, h, "/alertmanager/prod/api/v2/alerts", prod, body); r.Code != 200 {
		t.Errorf("prod token on prod: %d", r.Code)
	}
	// Other kinds cannot send.
	rd := mkToken(t, s, "default", KindRead)
	if r := post(t, h, v2Path, rd, body); r.Code != 403 {
		t.Errorf("read token: %d", r.Code)
	}
	// Methods and paths.
	req = httptest.NewRequest(http.MethodGet, v2Path, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 405 {
		t.Errorf("GET: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Errorf("UI path: %d", rec.Code)
	}
}

func TestRevokeAndRotate(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	h := s.Handler()
	ctx := context.Background()
	v, tok, err := s.CreateToken(ctx, "default", KindIngest, "prom", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, "k9wa_") || v.Prefix == "" || !strings.Contains(tok, v.Prefix) {
		t.Errorf("token %q view %+v", tok, v)
	}
	body := `[` + alertJSON("A") + `]`
	if r := post(t, h, v2Path, tok, body); r.Code != 200 {
		t.Fatal(r.Code)
	}
	nv, ntok, err := s.RotateToken(ctx, "default", v.ID, "admin2")
	if err != nil || nv.ID == v.ID || nv.Name != "prom" || nv.Kind != KindIngest || nv.CreatedBy != "admin2" {
		t.Fatalf("rotate: %+v %v", nv, err)
	}
	// The old secret stops at once, on this replica.
	if r := post(t, h, v2Path, tok, body); r.Code != 401 {
		t.Errorf("old token after rotate: %d", r.Code)
	}
	if r := post(t, h, v2Path, ntok, body); r.Code != 200 {
		t.Errorf("new token: %d", r.Code)
	}
	if err := s.RevokeToken(ctx, "default", nv.ID); err != nil {
		t.Fatal(err)
	}
	if r := post(t, h, v2Path, ntok, body); r.Code != 401 {
		t.Errorf("revoked token: %d", r.Code)
	}
	if err := s.RevokeToken(ctx, "default", nv.ID); err != ErrTokenUnknown {
		t.Errorf("second revoke: %v", err)
	}
	if _, _, err := s.RotateToken(ctx, "default", "nope", "x"); err != ErrTokenUnknown {
		t.Errorf("rotate unknown: %v", err)
	}
}

func TestRevokeOnAnotherReplicaWithinTTL(t *testing.T) {
	clk := newClock()
	b := store.NewMemoryBackend()
	a := newSvc(t, b, clk, nil)
	c := newSvc(t, b, clk, nil)
	_, tok, err := a.CreateToken(context.Background(), "default", KindIngest, "p", "admin")
	if err != nil {
		t.Fatal(err)
	}
	body := `[` + alertJSON("A") + `]`
	if r := post(t, c.Handler(), v2Path, tok, body); r.Code != 200 {
		t.Fatal(r.Code)
	}
	list, _ := a.Tokens(context.Background(), "default")
	if err := a.RevokeToken(context.Background(), "default", list[0].ID); err != nil {
		t.Fatal(err)
	}
	clk.add(DefaultTokenTTL + time.Second)
	if r := post(t, c.Handler(), v2Path, tok, body); r.Code != 401 {
		t.Errorf("after the cache lapsed: %d", r.Code)
	}
}

func TestTokenLimitsAndNames(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	ctx := context.Background()
	if _, _, err := s.CreateToken(ctx, "default", "admin", "x", "a"); err != ErrTokenKind {
		t.Errorf("kind: %v", err)
	}
	for _, n := range []string{"", strings.Repeat("a", 65), "a\nb"} {
		if _, _, err := s.CreateToken(ctx, "default", KindIngest, n, "a"); err != ErrTokenName {
			t.Errorf("name %q: %v", n, err)
		}
	}
	for i := range MaxTokens {
		if _, _, err := s.CreateToken(ctx, "default", KindIngest, fmt.Sprintf("t%d", i), "a"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.CreateToken(ctx, "default", KindIngest, "one more", "a"); err != ErrTokenLimit {
		t.Errorf("11th: %v", err)
	}
	// Another cluster has its own ten, and a rotation at the limit still works.
	if _, _, err := s.CreateToken(ctx, "prod", KindIngest, "p", "a"); err != nil {
		t.Errorf("other cluster: %v", err)
	}
	list, _ := s.Tokens(ctx, "default")
	if _, _, err := s.RotateToken(ctx, "default", list[0].ID, "a"); err != nil {
		t.Errorf("rotate at the limit: %v", err)
	}
}

func TestSecretsAreStoredHashed(t *testing.T) {
	b := store.NewMemoryBackend()
	s := newSvc(t, b, newClock(), nil)
	_, tok, err := s.CreateToken(context.Background(), "default", KindIngest, "p", "a")
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Load(context.Background())
	raw := string(snap.Data[tokenKey("default")])
	if strings.Contains(raw, tok) || strings.Contains(raw, strings.TrimPrefix(tok, "k9wa_")) {
		t.Error("the secret is stored")
	}
	if !strings.Contains(raw, hashToken(tok)) {
		t.Error("the hash is not stored")
	}
}

func TestLastUsedAtMostOncePerMinute(t *testing.T) {
	clk := newClock()
	cb := &countBackend{Backend: store.NewMemoryBackend()}
	s := newSvc(t, cb, clk, nil)
	ctx := context.Background()
	_, tok, _ := s.CreateToken(ctx, "default", KindIngest, "p", "a")
	h := s.Handler()
	body := `[` + alertJSON("A") + `]`
	post(t, h, v2Path, tok, body)
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	list, _ := s.Tokens(ctx, "default")
	first := list[0].LastUsed
	if first.IsZero() {
		t.Fatal("lastUsed not set")
	}
	saves := cb.count()
	// Ten seconds later: the use is remembered but not written.
	clk.add(10 * time.Second)
	post(t, h, v2Path, tok, body)
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	snap, _ := cb.Load(ctx)
	if got := decodeTokens(snap.Data[tokenKey("default")])[0].LastUsed; !got.Equal(first) {
		t.Errorf("stored lastUsed moved within a minute: %v -> %v", first, got)
	}
	_ = saves
	clk.add(time.Minute)
	post(t, h, v2Path, tok, body)
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	snap, _ = cb.Load(ctx)
	if got := decodeTokens(snap.Data[tokenKey("default")])[0].LastUsed; !got.After(first) {
		t.Errorf("stored lastUsed did not move after a minute: %v", got)
	}
}

func TestRateLimit(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, func(o *Options) { o.RatePerSec, o.Burst = 20, 40 })
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	other := mkToken(t, s, "default", KindIngest)
	body := `[` + alertJSON("A") + `]`
	ok, limited := 0, 0
	for range 60 {
		switch post(t, h, v2Path, tok, body).Code {
		case 200:
			ok++
		case 429:
			limited++
		}
	}
	if ok != 40 || limited != 20 {
		t.Errorf("burst: %d ok, %d limited", ok, limited)
	}
	if r := post(t, h, v2Path, tok, body); r.Code != 429 || r.Header().Get("Retry-After") == "" {
		t.Errorf("still limited: %d", r.Code)
	}
	// Another token has its own bucket.
	if r := post(t, h, v2Path, other, body); r.Code != 200 {
		t.Errorf("other token: %d", r.Code)
	}
	clk.add(time.Second)
	n := 0
	for range 30 {
		if post(t, h, v2Path, tok, body).Code == 200 {
			n++
		}
	}
	if n != 20 {
		t.Errorf("refill after 1s: %d", n)
	}
	st, _ := s.Status(context.Background(), "default", true)
	if st.DroppedPerMinute[ReasonRateLimited] == 0 {
		t.Errorf("rate limited requests not counted: %+v", st.DroppedPerMinute)
	}
}

func TestRequestLimits(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, func(o *Options) { o.RatePerSec, o.Burst = 1000, 1000 })
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)

	// Body over 1 MiB, by length and by streaming.
	big := `[` + alertJSON("A", "pad", "x") + strings.Repeat(" ", MaxBodyBytes) + `]`
	if r := post(t, h, v2Path, tok, big); r.Code != 413 {
		t.Errorf("big body: %d", r.Code)
	}
	req := httptest.NewRequest(http.MethodPost, v2Path, io.MultiReader(strings.NewReader("["), strings.NewReader(strings.Repeat(" ", MaxBodyBytes+10))))
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Errorf("streamed big body: %d", rec.Code)
	}
	// 1001 alerts in one request are refused whole; 1000 are fine.
	mk := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = `{"labels":{"alertname":"A","i":"` + fmt.Sprint(i) + `"}}`
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	if r := post(t, h, v2Path, tok, mk(MaxAlertsPerRequest+1)); r.Code != 400 {
		t.Errorf("1001 alerts: %d", r.Code)
	}
	if r := post(t, h, v2Path, tok, mk(MaxAlertsPerRequest)); r.Code != 200 {
		t.Errorf("1000 alerts: %d %s", r.Code, r.Body.String())
	}
	if r := post(t, h, v2Path, tok, `not json`); r.Code != 400 {
		t.Errorf("not json: %d", r.Code)
	}
	// An invalid alert is dropped, the valid ones are kept, the answer is 400.
	body := `[{"labels":{"noname":"x"}},` + alertJSON("Good") + `]`
	r := post(t, h, v2Path, tok, body)
	if r.Code != 400 || !strings.Contains(r.Body.String(), "1 of 2") {
		t.Errorf("mixed: %d %s", r.Code, r.Body.String())
	}
	snap, err := s.Snapshot(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range snap {
		if a.Labels["alertname"] == "Good" {
			found = true
		}
	}
	if !found {
		t.Error("the valid alert of a mixed request is lost")
	}
	st, _ := s.Status(context.Background(), "default", true)
	for _, reason := range []string{ReasonBodyTooBig, ReasonTooMany, ReasonBadJSON, ReasonInvalid} {
		if st.DroppedTotal[reason] == 0 {
			t.Errorf("reason %s not counted: %+v", reason, st.DroppedTotal)
		}
	}
	if st.LastError == "" {
		t.Error("no last error")
	}
}

func TestWebhookEndpoint(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	wh := `{"version":"4","groupKey":"k","status":"firing","receiver":"r","alerts":[` +
		`{"status":"firing","labels":{"alertname":"Down"},"annotations":{"summary":"x"},"startsAt":"2026-12-18T09:00:00Z","endsAt":"0001-01-01T00:00:00Z"},` +
		`{"status":"resolved","labels":{"alertname":"Old"},"annotations":{},"startsAt":"2026-12-18T08:00:00Z","endsAt":"2026-12-18T09:59:30Z"}]}`
	if r := post(t, h, "/alertmanager/default/webhook", tok, wh); r.Code != 200 {
		t.Fatalf("webhook: %d %s", r.Code, r.Body.String())
	}
	snap, _ := s.Snapshot(context.Background(), "default")
	if len(snap) != 2 {
		t.Fatalf("%d alerts", len(snap))
	}
	for _, a := range snap {
		switch a.Labels["alertname"] {
		case "Down":
			if a.ResolvedAt(clk.now()) || !a.EndsAt.Equal(clk.now().Add(DefaultResolveTimeout)) || !a.Timeout {
				t.Errorf("Down: ends %v timeout %v", a.EndsAt, a.Timeout)
			}
		case "Old":
			if !a.ResolvedAt(clk.now()) {
				t.Error("Old should be resolved")
			}
		}
	}
	if r := post(t, h, "/alertmanager/default/webhook", tok, `{"version":"3","alerts":[]}`); r.Code != 400 {
		t.Errorf("version 3: %d", r.Code)
	}
}

func TestEndsAtResolutionAndExpiry(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	ctx := context.Background()
	post(t, h, v2Path, tok, `[`+alertJSON("A")+`]`)
	count := func() (act, res int) {
		l, err := s.Snapshot(ctx, "default")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range l {
			if a.ResolvedAt(clk.now()) {
				res++
			} else {
				act++
			}
		}
		return
	}
	if a, r := count(); a != 1 || r != 0 {
		t.Fatalf("active %d resolved %d", a, r)
	}
	// Prometheus resolves it by sending an end in the past.
	res := `[{"labels":{"alertname":"A","severity":"critical"},"annotations":{"summary":"s"},"startsAt":"2026-12-18T09:59:00Z","endsAt":"2026-12-18T10:00:00Z"}]`
	clk.add(time.Second)
	if r := post(t, h, v2Path, tok, res); r.Code != 200 {
		t.Fatal(r.Code)
	}
	if a, r := count(); a != 0 || r != 1 {
		t.Errorf("after resolve: active %d resolved %d", a, r)
	}
	// It is kept for the engine to see, then dropped.
	clk.add(ResolvedKeep + time.Minute)
	if a, r := count(); a != 0 || r != 0 {
		t.Errorf("after keep: active %d resolved %d", a, r)
	}
	// An alert without an end lapses on its own after resolve_timeout.
	post(t, h, v2Path, tok, `[`+alertJSON("B")+`]`)
	clk.add(DefaultResolveTimeout + time.Second)
	if a, r := count(); a != 0 || r != 1 {
		t.Errorf("after resolve_timeout: active %d resolved %d", a, r)
	}
	// An alert that ended long ago is not kept.
	stale := `[{"labels":{"alertname":"C"},"startsAt":"2026-12-17T00:00:00Z","endsAt":"2026-12-17T01:00:00Z"}]`
	if r := post(t, h, v2Path, tok, stale); r.Code != 400 {
		t.Errorf("stale: %d", r.Code)
	}
}

func TestClusterLabelDoesNotSelect(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	post(t, h, v2Path, tok, `[`+alertJSON("A", "cluster", "prod")+`]`)
	if l, _ := s.Snapshot(context.Background(), "prod"); len(l) != 0 {
		t.Error("a cluster label moved the alert to another cluster")
	}
	if l, _ := s.Snapshot(context.Background(), "default"); len(l) != 1 || l[0].Labels["cluster"] != "prod" {
		t.Errorf("default: %v", l)
	}
}

func TestBatchingWritesOnlyOnChange(t *testing.T) {
	clk := newClock()
	cb := &countBackend{Backend: store.NewMemoryBackend()}
	s := newSvc(t, cb, clk, nil)
	h := s.Handler()
	ctx := context.Background()
	tok := mkToken(t, s, "default", KindIngest)
	base := cb.count()
	send := func(ends time.Time, summary string) {
		body := fmt.Sprintf(`[{"labels":{"alertname":"A"},"annotations":{"summary":%q},"startsAt":"2026-12-18T09:00:00Z","endsAt":%q}]`, summary, ends.Format(time.RFC3339))
		if r := post(t, h, v2Path, tok, body); r.Code != 200 {
			t.Fatal(r.Code)
		}
	}
	// Nothing happens to the store while requests arrive, only at the sync.
	send(clk.now().Add(4*time.Minute), "one")
	send(clk.now().Add(4*time.Minute), "one")
	if cb.count() != base {
		t.Fatal("a request wrote to the store")
	}
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if cb.count() != base+1 {
		t.Fatalf("first sync: %d writes", cb.count()-base)
	}
	// Re-sent unchanged, with a later end that is still far off: no write.
	for range 3 {
		clk.add(30 * time.Second)
		send(clk.now().Add(4*time.Minute), "one")
		if err := s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// 90 s in; the stored end is 4 min after the start: 2.5 min left. No write.
	if cb.count() != base+1 {
		t.Fatalf("unchanged re-sends wrote %d times", cb.count()-base-1)
	}
	// Another sync with nothing pending does not write either.
	if err := s.Sync(ctx); err != nil || cb.count() != base+1 {
		t.Fatalf("idle sync: %v %d", err, cb.count()-base)
	}
	// Close to the stored end, the extension is written.
	clk.add(time.Minute) // 2.5 min in: 1.5 left of the stored end... re-send once more
	send(clk.now().Add(4*time.Minute), "one")
	clk.add(40 * time.Second) // stored end now less than a minute away
	send(clk.now().Add(4*time.Minute), "one")
	if err := s.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if cb.count() != base+2 {
		t.Fatalf("refresh near expiry: %d writes", cb.count()-base)
	}
	snap, _ := cb.Load(ctx)
	stored, _ := decodeAlerts(snap.Data[extKey("default")])
	for _, e := range stored {
		if e.EndsAt.Sub(clk.now()) < 3*time.Minute {
			t.Errorf("stored end %v not extended (now %v)", e.EndsAt, clk.now())
		}
	}
	// A changed annotation is written at the next sync.
	send(clk.now().Add(4*time.Minute), "two")
	if err := s.Sync(ctx); err != nil || cb.count() != base+3 {
		t.Fatalf("changed annotation: %v %d", err, cb.count()-base)
	}
	// So is a resolution.
	body := fmt.Sprintf(`[{"labels":{"alertname":"A"},"annotations":{"summary":"two"},"startsAt":"2026-12-18T09:00:00Z","endsAt":%q}]`, clk.now().Add(-time.Second).Format(time.RFC3339))
	post(t, h, v2Path, tok, body)
	if err := s.Sync(ctx); err != nil || cb.count() != base+4 {
		t.Fatalf("resolution: %v %d", err, cb.count()-base)
	}
}

func TestCapOf2000ActiveAlerts(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, func(o *Options) { o.RatePerSec, o.Burst = 1000, 1000 })
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	mk := func(from, n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf(`{"labels":{"alertname":"A","i":"%d"}}`, from+i)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	for from := 0; from < MaxActive; from += 500 {
		if r := post(t, h, v2Path, tok, mk(from, 500)); r.Code != 200 {
			t.Fatalf("batch %d: %d %s", from, r.Code, r.Body.String())
		}
	}
	// New ones beyond the cap are dropped, with an answer that says so.
	r := post(t, h, v2Path, tok, mk(MaxActive, 10))
	if r.Code != 400 || !strings.Contains(r.Body.String(), "2000") {
		t.Errorf("over the cap: %d %s", r.Code, r.Body.String())
	}
	// Alerts already known are still updated.
	if r := post(t, h, v2Path, tok, mk(0, 5)); r.Code != 200 {
		t.Errorf("known alerts at the cap: %d", r.Code)
	}
	l, _ := s.Snapshot(context.Background(), "default")
	if len(l) != MaxActive {
		t.Errorf("%d alerts held", len(l))
	}
	st, _ := s.Status(context.Background(), "default", true)
	if st.Active != MaxActive || st.DroppedTotal[ReasonCap] != 10 {
		t.Errorf("status: active %d dropped %v", st.Active, st.DroppedTotal)
	}
	// A cluster of its own is not affected.
	prod := mkToken(t, s, "prod", KindIngest)
	if r := post(t, h, "/alertmanager/prod/api/v2/alerts", prod, mk(0, 10)); r.Code != 200 {
		t.Errorf("prod: %d", r.Code)
	}
	// When some resolve, room is made.
	res := `[{"labels":{"alertname":"A","i":"0"},"endsAt":"2026-12-18T09:59:59Z"}]`
	post(t, h, v2Path, tok, res)
	if r := post(t, h, v2Path, tok, mk(MaxActive, 1)); r.Code != 200 {
		t.Errorf("after a resolve: %d %s", r.Code, r.Body.String())
	}
}

func TestStoredSizeStaysSmall(t *testing.T) {
	clk := newClock()
	cb := &countBackend{Backend: store.NewMemoryBackend()}
	s := newSvc(t, cb, clk, func(o *Options) { o.RatePerSec, o.Burst = 1000, 1000 })
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	parts := make([]string, 1000)
	for i := range parts {
		parts[i] = fmt.Sprintf(`{"labels":{"alertname":"KubePodCrashLooping","namespace":"ns-%d","pod":"app-%d-7d9f8c6b5-x2x2x","severity":"warning","job":"kube-state-metrics"},"annotations":{"description":"Pod ns/app is in waiting state (reason: CrashLoopBackOff).","summary":"Pod is crash looping."},"startsAt":"2026-12-18T09:00:00Z","generatorURL":"http://prometheus:9090/graph?g0.expr=x"}`, i, i)
	}
	post(t, h, v2Path, tok, "["+strings.Join(parts, ",")+"]")
	if err := s.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, _ := cb.Load(context.Background())
	if n := len(snap.Data[extKey("default")]); n > 64<<10 {
		t.Errorf("1000 typical alerts take %d bytes", n)
	}
}

func TestMultiReplica(t *testing.T) {
	clk := newClock()
	b := store.NewMemoryBackend()
	a := newSvc(t, b, clk, nil)
	c := newSvc(t, b, clk, nil)
	ctx := context.Background()
	tok := mkToken(t, a, "default", KindIngest)
	// The token made on a is read by c within the cache time.
	post(t, a.Handler(), v2Path, tok, `[`+alertJSON("FromA")+`]`)
	post(t, c.Handler(), v2Path, tok, `[`+alertJSON("FromC")+`]`)
	if err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	// A fires its Changed after the write, C because its write merged A's.
	drain := func(s *Service) []string {
		var out []string
		for {
			select {
			case id := <-s.Changed():
				out = append(out, id)
			default:
				return out
			}
		}
	}
	if got := drain(a); len(got) == 0 || got[0] != "default" {
		t.Errorf("a changed: %v", got)
	}
	names := func(s *Service) map[string]bool {
		l, err := s.Snapshot(ctx, "default")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, x := range l {
			m[string(x.Labels["alertname"])] = true
		}
		return m
	}
	for _, s := range []*Service{a, c} {
		if m := names(s); !m["FromA"] || !m["FromC"] {
			t.Errorf("snapshot misses an alert: %v", m)
		}
	}
	// A third replica that only reads (the leader) is told by its poll.
	r := newSvc(t, b, clk, nil)
	drain(r)
	if err := r.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := drain(r); len(got) != 1 || got[0] != "default" {
		t.Errorf("reader changed: %v", got)
	}
	if m := names(r); !m["FromA"] || !m["FromC"] {
		t.Errorf("reader snapshot: %v", m)
	}
	// Nothing changed: no event.
	if err := r.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := drain(r); len(got) != 0 {
		t.Errorf("spurious change: %v", got)
	}
	// A change on C reaches the reader's poll, and Snapshot sees it at once.
	post(t, c.Handler(), v2Path, tok, `[`+alertJSON("More")+`]`)
	if err := c.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := drain(r); len(got) != 1 {
		t.Errorf("reader after a change on c: %v", got)
	}
	if !names(r)["More"] {
		t.Error("reader misses More")
	}
	// A resolve on one replica of an alert the other sent reaches both.
	res := `[{"labels":{"alertname":"FromA","severity":"critical"},"annotations":{"summary":"s"},"startsAt":"2026-12-18T09:59:00Z","endsAt":"2026-12-18T09:59:59Z"}]`
	post(t, c.Handler(), v2Path, tok, res)
	if err := c.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	l, _ := a.Snapshot(ctx, "default")
	for _, x := range l {
		if x.Labels["alertname"] == "FromA" && !x.ResolvedAt(clk.now()) {
			t.Error("FromA is still firing on a")
		}
	}
}

func TestChangedNeverBlocks(t *testing.T) {
	s := newSvc(t, nil, newClock(), func(o *Options) { o.RatePerSec, o.Burst = 100000, 100000 })
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 500 {
			post(t, h, v2Path, tok, `[`+alertJSON(fmt.Sprintf("A%d", i))+`]`)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the sender blocked on a full Changed channel")
	}
}

func TestPanicIsAnswered(t *testing.T) {
	s := newSvc(t, nil, newClock(), nil)
	h := s.recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(nil)))
	if rec.Code != 500 {
		t.Errorf("panic: %d", rec.Code)
	}
}

func TestStatus(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, func(o *Options) { o.Listen = ":9094" })
	h := s.Handler()
	ctx := context.Background()
	tok := mkToken(t, s, "default", KindIngest)
	post(t, h, v2Path, tok, `[`+alertJSON("A")+`,`+alertJSON("B")+`]`)
	st, err := s.Status(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Port != 9094 || st.ReceivedPerMinute != 2 || st.Active != 2 || st.LastReceivedAt.IsZero() || len(st.Tokens) != 1 || st.Tokens[0].LastUsed.IsZero() {
		t.Errorf("status: %+v", st)
	}
	clk.add(61 * time.Second)
	st, _ = s.Status(ctx, "default", true)
	if st.ReceivedPerMinute != 0 {
		t.Errorf("rate did not decay: %d", st.ReceivedPerMinute)
	}
	if st, _ := s.Status(ctx, "other", false); st.Enabled || st.Tokens == nil || st.DroppedPerMinute == nil {
		t.Errorf("empty status: %+v", st)
	}
}

func TestSyncFailureKeepsAlerts(t *testing.T) {
	clk := newClock()
	fb := &failBackend{Backend: store.NewMemoryBackend()}
	s := newSvc(t, fb, clk, nil)
	tok := mkToken(t, s, "default", KindIngest)
	post(t, s.Handler(), v2Path, tok, `[`+alertJSON("A")+`]`)
	fb.fail = true
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("no error")
	}
	st, _ := s.Status(context.Background(), "default", true)
	if st.LastError == "" || st.Active != 1 {
		t.Errorf("status after a failed write: %+v", st)
	}
	fb.fail = false
	if err := s.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	l, err := s.Snapshot(context.Background(), "default")
	if err != nil || len(l) != 1 {
		t.Errorf("after recovery: %v %v", l, err)
	}
}

type failBackend struct {
	store.Backend
	fail bool
}

func (f *failBackend) Save(ctx context.Context, b store.Snapshot, d map[string][]byte) error {
	if f.fail {
		return fmt.Errorf("store down")
	}
	return f.Backend.Save(ctx, b, d)
}

func TestPort(t *testing.T) {
	for in, want := range map[string]int{":9094": 9094, "0.0.0.0:80": 80, "x": 0, "": 0} {
		if got := Port(in); got != want {
			t.Errorf("Port(%q) = %d, want %d", in, got, want)
		}
	}
}

func memBackend() store.Backend { return store.NewMemoryBackend() }

type loadCountBackend struct {
	store.Backend
	mu    sync.Mutex
	loads int
}

func (b *loadCountBackend) Load(ctx context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	b.loads++
	b.mu.Unlock()
	return b.Backend.Load(ctx)
}

func (b *loadCountBackend) loadCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loads
}

func TestDefensiveTokenScopesAndAuthEdgeCases(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, nil)
	h := s.Handler()
	ingestTok := mkToken(t, s, "default", KindIngest)
	readTok := mkToken(t, s, "default", KindRead)
	silTok := mkToken(t, s, "default", KindSilence)
	v2Body := `[` + alertJSON("A", "cluster", "prod") + `]`
	whBody := `{"version":"4","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"W","cluster":"prod"},"startsAt":"2026-12-18T09:59:00Z"}]}`
	const whPath = "/alertmanager/default/webhook"

	// Read and silence tokens MUST be refused 403 on both ingest endpoints,
	// via both Bearer and Basic auth.
	for _, ep := range []struct{ path, body string }{{v2Path, v2Body}, {whPath, whBody}} {
		for _, tc := range []struct{ name, tok string }{{"read", readTok}, {"silence", silTok}} {
			if r := post(t, h, ep.path, tc.tok, ep.body); r.Code != http.StatusForbidden {
				t.Errorf("bearer %s on %s: %d, want 403", tc.name, ep.path, r.Code)
			}
			req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(ep.body))
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+tc.tok)))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("basic %s on %s: %d, want 403", tc.name, ep.path, rec.Code)
			}
		}
		// Wrong-cluster read/silence tokens MUST return 401 (not 403) with WWW-Authenticate.
		otherPath := strings.Replace(ep.path, "/default/", "/prod/", 1)
		for _, tok := range []string{ingestTok, readTok, silTok} {
			r := post(t, h, otherPath, tok, ep.body)
			if r.Code != http.StatusUnauthorized || r.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("default token on %s: %d, want 401 with WWW-Authenticate", otherPath, r.Code)
			}
		}
	}

	// Basic auth with empty username and token as password succeeds; token as username with empty password fails 401.
	for _, tc := range []struct {
		creds string
		want  int
	}{
		{":" + ingestTok, http.StatusOK},
		{ingestTok + ":", http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodPost, v2Path, strings.NewReader(v2Body))
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(tc.creds)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("basic creds %q: %d, want %d", tc.creds, rec.Code, tc.want)
		}
	}

	// Webhook forged cluster label stays bound to the path/token cluster only.
	if r := post(t, h, whPath, ingestTok, whBody); r.Code != http.StatusOK {
		t.Fatalf("webhook ingest: %d %s", r.Code, r.Body.String())
	}
	if l, _ := s.Snapshot(context.Background(), "prod"); len(l) != 0 {
		t.Errorf("forged webhook cluster label leaked into prod: %v", l)
	}

	// Non-POST methods and non-ingest /alertmanager/ routes on the receiver listener return 405 with Allow: POST.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, whPath},
		{http.MethodDelete, v2Path},
		{http.MethodGet, "/alertmanager/default/api/v2/silences"},
		{http.MethodPost, "/alertmanager/default/api/v2/silences"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
			t.Errorf("%s %s on receiver: %d Allow=%q, want 405 POST", tc.method, tc.path, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestUnauthenticatedClusterFloodBounded(t *testing.T) {
	clk := newClock()
	lb := &loadCountBackend{Backend: store.NewMemoryBackend()}
	s := newSvc(t, lb, clk, nil)
	h := s.Handler()
	_ = mkToken(t, s, "default", KindIngest)
	beforeLoads := lb.loadCount()

	body := `[` + alertJSON("A") + `]`
	for i := range 100 {
		path := fmt.Sprintf("/alertmanager/fake-%d/api/v2/alerts", i)
		if r := post(t, h, path, "k9wa_wrongsecret", body); r.Code != http.StatusUnauthorized {
			t.Fatalf("fake-%d: %d, want 401", i, r.Code)
		}
	}
	if got := lb.loadCount() - beforeLoads; got > 1 {
		t.Errorf("100 unauthenticated requests across fake clusters did %d store loads, want <= 1", got)
	}
	s.mu.Lock()
	nClusters := len(s.clusters)
	s.mu.Unlock()
	if nClusters != 0 {
		t.Errorf("unauthenticated requests allocated %d cluster entries, want 0", nClusters)
	}
}

func TestIngestUpdateEnforcesMaxClusterBytes(t *testing.T) {
	clk := newClock()
	s := newSvc(t, nil, clk, func(o *Options) { o.RatePerSec, o.Burst = 1000, 1000 })
	h := s.Handler()
	tok := mkToken(t, s, "default", KindIngest)

	// Insert 120 small alerts (well below MaxClusterBytes).
	small := make([]string, 120)
	for i := range small {
		small[i] = fmt.Sprintf(`{"labels":{"alertname":"A","i":"%d"},"startsAt":"2026-12-18T09:59:00Z"}`, i)
	}
	if r := post(t, h, v2Path, tok, "["+strings.Join(small, ",")+"]"); r.Code != http.StatusOK {
		t.Fatalf("small insert: %d %s", r.Code, r.Body.String())
	}

	// Attempt to grow all 120 existing alerts to ~12 KiB each (~1.44 MiB > MaxClusterBytes)
	// across three <1 MiB batches so every batch passes the request body limit.
	bigVal := strings.Repeat("x", MaxAnnotationValue)
	gotDrop := false
	for start := 0; start < 120; start += 40 {
		grow := make([]string, 40)
		for i := range grow {
			grow[i] = fmt.Sprintf(`{"labels":{"alertname":"A","i":"%d"},"annotations":{"a0":%q,"a1":%q,"a2":%q},"startsAt":"2026-12-18T09:59:00Z"}`, start+i, bigVal, bigVal, bigVal)
		}
		r := post(t, h, v2Path, tok, "["+strings.Join(grow, ",")+"]")
		if r.Code == http.StatusBadRequest {
			gotDrop = true
		} else if r.Code != http.StatusOK {
			t.Fatalf("batch %d unexpected status: %d %s", start, r.Code, r.Body.String())
		}
	}
	if !gotDrop {
		t.Fatal("oversize updates never hit MaxClusterBytes")
	}
	s.mu.Lock()
	used := s.clusters["default"].bytes
	s.mu.Unlock()
	if used > MaxClusterBytes {
		t.Errorf("cluster bytes grew to %d, exceeding MaxClusterBytes (%d)", used, MaxClusterBytes)
	}
	st, _ := s.Status(context.Background(), "default", true)
	if st.DroppedTotal[ReasonSize] == 0 {
		t.Errorf("oversize update not counted under ReasonSize: %+v", st.DroppedTotal)
	}

	// Resolving an existing alert (shrinking or equal size) still succeeds at the cap.
	resolve := `[{"labels":{"alertname":"A","i":"0"},"startsAt":"2026-12-18T09:59:00Z","endsAt":"2026-12-18T09:59:30Z"}]`
	if r := post(t, h, v2Path, tok, resolve); r.Code != http.StatusOK {
		t.Errorf("resolving alert at byte cap failed: %d %s", r.Code, r.Body.String())
	}
}

// Only k9w sets the labels that mark its own alerts.
func TestNormalizeDropsReservedLabels(t *testing.T) {
	e, err := normalize(raw{Labels: map[string]string{"alertname": "K9wClusterUnreachable", "k9w_source": "builtin", "k9w_cluster": "prod", "team": "a"}}, time.Unix(1000, 0), time.Minute)
	if err != nil || len(e.Labels) != 2 || e.Labels["team"] != "a" {
		t.Fatalf("%+v %v", e, err)
	}
}
