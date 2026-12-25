package alerts

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// Mattermost-compatible API v4 REST + WebSocket client (ADR 0026).
// Every outbound REST call goes through a per-token-hash rate limiter and
// suspension gate shared across all clusters that use the same bot token.
// The token is never returned or logged (see scrub).

const (
	defaultMMReqsPerMin   = 60
	defaultMMBurst        = 10
	defaultMMPostsPerMin  = 20
	defaultMMEditInterval = 10 * time.Second
	defaultMMSuspendFor   = 15 * time.Minute
	defaultMMWSPing       = 20 * time.Second
	mmTypingInterval      = 8 * time.Second

	mmSuspend429Count  = 3
	mmSuspend429Window = 5 * time.Minute
	mmWSBackoffMin     = time.Second
	mmWSBackoffMax     = 2 * time.Minute
	mmWSReadLimit      = 1 << 20
)

// Mattermost-compatible channel status states shown in Admin.
const (
	MMStateOK           = "ok"
	MMStateError        = "error"
	MMStateUnauthorized = "unauthorized"
	MMStateForbidden    = "forbidden"
	MMStateSuspended    = "suspended"
	MMStateOff          = "off"
)

var mmChannelIDRE = regexp.MustCompile(`^[a-z0-9]{26}$`)

func isLoopbackHostName(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

// validateMMAPIURL validates the Mattermost-compatible REST base URL: https only,
// except http://127.0.0.1, http://localhost or http://[::1] for tests.
func validateMMAPIURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", invalidf("Mattermost-compatible API URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", invalidf("Mattermost-compatible API URL must be a valid https URL without credentials or query")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopbackHostName(u.Hostname())) {
		return "", invalidf("Mattermost-compatible API URL must use https")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.Path = strings.TrimSuffix(u.Path, "/api/v4")
	return strings.TrimRight(u.String(), "/"), nil
}

// validateMMWSURL validates an optional WebSocket URL: wss only, except ws://
// on loopback hosts for tests. Empty means derive from the API URL.
func validateMMWSURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", invalidf("Mattermost-compatible WebSocket URL must be a valid wss URL without credentials or query")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "wss" && !(scheme == "ws" && isLoopbackHostName(u.Hostname())) {
		return "", invalidf("Mattermost-compatible WebSocket URL must use wss")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// deriveMMWSURL returns the full WebSocket endpoint URL for apiURL and optional wsURL.
func deriveMMWSURL(apiURL, wsURL string) string {
	if wsURL != "" {
		u, err := url.Parse(wsURL)
		if err != nil {
			return wsURL
		}
		if u.Path == "" || u.Path == "/" {
			u.Path = "/api/v4/websocket"
		}
		return u.String()
	}
	u, err := url.Parse(apiURL)
	if err != nil {
		return ""
	}
	if strings.EqualFold(u.Scheme, "http") {
		u.Scheme = "ws"
	} else {
		u.Scheme = "wss"
	}
	basePath := strings.TrimRight(u.Path, "/")
	basePath = strings.TrimSuffix(basePath, "/api/v4")
	u.Path = basePath + "/api/v4/websocket"
	return u.String()
}

// validateMMChannelID validates an optional 26-character channel ID.
// Empty means direct-message-only mode (no cluster alert channel).
func validateMMChannelID(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !mmChannelIDRE.MatchString(raw) {
		return "", invalidf("channel ID must be 26 lowercase letters and digits")
	}
	return raw, nil
}

func validateMMToken(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", invalidf("bot token is required")
	}
	if len(raw) > 512 || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", invalidf("bot token contains invalid characters or is too long")
	}
	return raw, nil
}

// mmError is a typed Mattermost-compatible API error. It never carries the token.
type mmError struct {
	Status     int
	ID         string
	Message    string
	RetryAfter time.Duration
	Suspended  bool
}

func (e *mmError) Error() string {
	if e.Suspended {
		if e.Message != "" {
			return "mattermost: bot suspended: " + e.Message
		}
		return "mattermost: bot suspended"
	}
	switch e.Status {
	case http.StatusUnauthorized:
		return "mattermost: token rejected or bot disabled"
	case http.StatusForbidden:
		if e.ID == "" {
			// Mattermost-compatible servers always answer with a JSON error id;
			// a bare 403 comes from a proxy or web firewall in front of the server.
			return "mattermost: HTTP 403 without a server error id (a proxy or web firewall in front of the server refused the request)"
		}
		return "mattermost: missing capability: " + e.ID
	case http.StatusTooManyRequests:
		if e.RetryAfter > 0 {
			return fmt.Sprintf("mattermost: rate limited (retry after %s)", e.RetryAfter.Round(time.Second))
		}
		return "mattermost: rate limited"
	default:
		if e.Message != "" {
			return fmt.Sprintf("mattermost: HTTP %d %s", e.Status, e.Message)
		}
		return fmt.Sprintf("mattermost: HTTP %d", e.Status)
	}
}

func (e *mmError) rateLimitRetryAfter() (time.Duration, bool) {
	if e.Status == http.StatusTooManyRequests && !e.Suspended {
		return e.RetryAfter, true
	}
	return 0, false
}

// mmStateOf maps an error from the Mattermost-compatible API/WS to an Admin state.
func mmStateOf(err error) string {
	if err == nil {
		return MMStateOK
	}
	var me *mmError
	if errors.As(err, &me) {
		if me.Suspended {
			return MMStateSuspended
		}
		switch me.Status {
		case http.StatusUnauthorized:
			return MMStateUnauthorized
		case http.StatusForbidden:
			return MMStateForbidden
		}
	}
	return MMStateError
}

// mmTokenGate enforces per-token request rate limits, new-post rate limits,
// 429 backoff, and 15-minute suspension across all clusters sharing a token.
type mmTokenGate struct {
	mu          sync.Mutex
	reqsPerMin  int
	burst       int
	postsPerMin int
	suspendFor  time.Duration
	now         func() time.Time
	onSuspend   func(until time.Time)

	tokens         float64
	lastRefill     time.Time
	postTimes      []time.Time
	rateHits       []time.Time
	retryUntil     time.Time
	suspendedUntil time.Time
}

type mmGateLimits struct {
	ReqsPerMin  int
	Burst       int
	PostsPerMin int
	SuspendFor  time.Duration
	Now         func() time.Time
	OnSuspend   func(until time.Time)
}

func newMMTokenGate(lim mmGateLimits) *mmTokenGate {
	if lim.ReqsPerMin <= 0 {
		lim.ReqsPerMin = defaultMMReqsPerMin
	}
	if lim.Burst <= 0 {
		lim.Burst = defaultMMBurst
	}
	if lim.PostsPerMin <= 0 {
		lim.PostsPerMin = defaultMMPostsPerMin
	}
	if lim.SuspendFor <= 0 {
		lim.SuspendFor = defaultMMSuspendFor
	}
	if lim.Now == nil {
		lim.Now = time.Now
	}
	return &mmTokenGate{
		reqsPerMin:  lim.ReqsPerMin,
		burst:       lim.Burst,
		postsPerMin: lim.PostsPerMin,
		suspendFor:  lim.SuspendFor,
		now:         lim.Now,
		onSuspend:   lim.OnSuspend,
		tokens:      float64(lim.Burst),
		lastRefill:  lim.Now(),
	}
}

func (g *mmTokenGate) suspended() (bool, time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.now().Before(g.suspendedUntil) {
		return true, g.suspendedUntil
	}
	return false, time.Time{}
}

func (g *mmTokenGate) seedSuspension(until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if until.After(g.suspendedUntil) && g.now().Before(until) {
		g.suspendedUntil = until
	}
}

func (g *mmTokenGate) recordSuspended() time.Time {
	g.mu.Lock()
	until := g.now().Add(g.suspendFor)
	if until.After(g.suspendedUntil) {
		g.suspendedUntil = until
	} else {
		until = g.suspendedUntil
	}
	g.rateHits = nil
	cb := g.onSuspend
	g.mu.Unlock()
	if cb != nil {
		cb(until)
	}
	return until
}

func (g *mmTokenGate) record429(retryAfter time.Duration) (suspended bool, until time.Time) {
	g.mu.Lock()
	now := g.now()
	kept := g.rateHits[:0]
	for _, t := range g.rateHits {
		if now.Sub(t) < mmSuspend429Window {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	g.rateHits = kept
	if len(g.rateHits) >= mmSuspend429Count {
		g.rateHits = nil
		until = now.Add(g.suspendFor)
		if until.After(g.suspendedUntil) {
			g.suspendedUntil = until
		} else {
			until = g.suspendedUntil
		}
		cb := g.onSuspend
		g.mu.Unlock()
		if cb != nil {
			cb(until)
		}
		return true, until
	}
	if retryAfter <= 0 {
		retryAfter = time.Second
	}
	if next := now.Add(retryAfter); next.After(g.retryUntil) {
		g.retryUntil = next
	}
	g.mu.Unlock()
	return false, time.Time{}
}

func (g *mmTokenGate) wait(ctx context.Context, isNewPost bool) error {
	for {
		g.mu.Lock()
		now := g.now()
		if now.Before(g.suspendedUntil) {
			until := g.suspendedUntil
			g.mu.Unlock()
			return &mmError{
				Status:    http.StatusTooManyRequests,
				Suspended: true,
				Message:   "paused until " + until.UTC().Format(time.RFC3339),
			}
		}
		var wait time.Duration
		if now.Before(g.retryUntil) {
			wait = g.retryUntil.Sub(now)
		} else {
			if elapsed := now.Sub(g.lastRefill).Seconds(); elapsed > 0 {
				g.tokens = min(float64(g.burst), g.tokens+elapsed*float64(g.reqsPerMin)/60.0)
				g.lastRefill = now
			}
			if g.tokens < 1.0 {
				need := (1.0 - g.tokens) * 60.0 / float64(g.reqsPerMin)
				wait = max(time.Duration(need*float64(time.Second)), time.Millisecond)
			} else if isNewPost {
				kept := g.postTimes[:0]
				for _, t := range g.postTimes {
					if now.Sub(t) < time.Minute {
						kept = append(kept, t)
					}
				}
				g.postTimes = kept
				if len(g.postTimes) >= g.postsPerMin {
					wait = max(g.postTimes[0].Add(time.Minute).Sub(now), time.Millisecond)
				}
			}
		}
		if wait <= 0 {
			g.tokens -= 1.0
			if isNewPost {
				g.postTimes = append(g.postTimes, now)
			}
			g.mu.Unlock()
			return nil
		}
		g.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func noMMRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// defaultMMNetPolicy is the fallback outbound policy when Options.Net is nil:
// link-local, cloud metadata, unspecified and multicast addresses are always
// refused; private ranges and loopback are allowed (local mode and tests).
// In-cluster runs pass a policy with AllowLoopback: false and Own populated.
func defaultMMNetPolicy() *netguard.Policy {
	return &netguard.Policy{AllowLoopback: true, AllowFlag: netguard.NoOption}
}

// mmGuardedHTTPClient returns a netguard-protected REST client for
// Mattermost-compatible API calls: dial-time address checks (including socket
// Control), proxy-destination checks (GuardProxy), TLS 1.2+, and no redirects.
func mmGuardedHTTPClient(pol *netguard.Policy) *http.Client {
	if pol == nil {
		pol = defaultMMNetPolicy()
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 pol.GuardProxy(http.ProxyFromEnvironment),
			DialContext:           pol.DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: callTimeout,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: noMMRedirect,
	}
}

// mmGuardedWSClient returns a netguard-protected HTTP/1.1 client for
// Mattermost-compatible WebSocket upgrades (RFC 6455 requires HTTP/1.1;
// ForceAttemptHTTP2 stays false). Redirects are not followed.
func mmGuardedWSClient(pol *netguard.Policy) *http.Client {
	if pol == nil {
		pol = defaultMMNetPolicy()
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               pol.GuardProxy(http.ProxyFromEnvironment),
			DialContext:         pol.DialContext,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 15 * time.Second,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: noMMRedirect,
	}
}

type mmClient struct {
	apiURL  string
	wsURL   string
	token   string
	hc      *http.Client
	wsHC    *http.Client
	gate    *mmTokenGate
	now     func() time.Time
	pingInt time.Duration
	// postLimit is a smaller post size learnt from a server that refused a
	// longer post (0: mmMaxPostChars). Some servers and gateways keep 4000.
	postLimit atomic.Int32
}

// mmSafePostChars is the post size of servers that keep the old 4000 limit.
const mmSafePostChars = 4000

// limit is the post size to split at.
func (c *mmClient) limit() int {
	if c == nil {
		return mmMaxPostChars
	}
	if n := int(c.postLimit.Load()); n > 0 {
		return n
	}
	return mmMaxPostChars
}

// tooLong reports whether err refused a post of n characters for its size:
// a 400 or 413 for a post longer than the 4000 a server may still keep.
func tooLong(err error, n int) bool {
	var me *mmError
	return n > mmSafePostChars && errors.As(err, &me) && (me.Status == http.StatusBadRequest || me.Status == http.StatusRequestEntityTooLarge)
}

func newMMClient(apiURL, wsURL, token string, hc *http.Client, gate *mmTokenGate) (*mmClient, error) {
	return newMMClientWithPolicy(apiURL, wsURL, token, hc, nil, nil, gate)
}

func newMMClientWithPolicy(apiURL, wsURL, token string, hc, wsHC *http.Client, pol *netguard.Policy, gate *mmTokenGate) (*mmClient, error) {
	api, err := validateMMAPIURL(apiURL)
	if err != nil {
		return nil, err
	}
	ws, err := validateMMWSURL(wsURL)
	if err != nil {
		return nil, err
	}
	tok, err := validateMMToken(token)
	if err != nil {
		return nil, err
	}
	var restClient, wsClient *http.Client
	if hc != nil {
		rc := *hc
		rc.CheckRedirect = noMMRedirect
		restClient = &rc
		if wsHC != nil {
			wc := *wsHC
			wc.CheckRedirect = noMMRedirect
			wsClient = &wc
		} else {
			wsClient = restClient
		}
	} else {
		restClient = mmGuardedHTTPClient(pol)
		wsClient = mmGuardedWSClient(pol)
	}
	if gate == nil {
		gate = newMMTokenGate(mmGateLimits{})
	}
	return &mmClient{
		apiURL:  api,
		wsURL:   deriveMMWSURL(api, ws),
		token:   tok,
		hc:      restClient,
		wsHC:    wsClient,
		gate:    gate,
		now:     gate.now,
		pingInt: defaultMMWSPing,
	}, nil
}

func (c *mmClient) scrub(s string) string {
	if c.token != "" {
		s = strings.ReplaceAll(s, c.token, "***")
	}
	return clipRunes(s, 300)
}

func parseMMRetryAfter(h http.Header, now time.Time) time.Duration {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			return min(time.Duration(secs)*time.Second, defaultMMSuspendFor)
		}
		if t, err := http.ParseTime(v); err == nil {
			if d := t.Sub(now); d > 0 {
				return min(d, defaultMMSuspendFor)
			}
		}
	}
	if v := strings.TrimSpace(h.Get("X-Ratelimit-Reset")); v != "" {
		if secs, err := strconv.ParseInt(v, 10, 64); err == nil && secs > 0 {
			if secs > 1_000_000_000 {
				if d := time.Unix(secs, 0).Sub(now); d > 0 {
					return min(d, defaultMMSuspendFor)
				}
			} else {
				return min(time.Duration(secs)*time.Second, defaultMMSuspendFor)
			}
		}
	}
	return 0
}

func (c *mmClient) call(ctx context.Context, method, path string, body, out any, isNewPost bool) error {
	if err := c.gate.wait(ctx, isNewPost); err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return errors.New("mattermost: cannot encode the request")
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiURL+path, reader)
	if err != nil {
		return errors.New("mattermost: cannot build the request")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", "k9w")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		var be *netguard.BlockedError
		if errors.As(err, &be) {
			return fmt.Errorf("mattermost: %s %s failed: %w", method, path, be)
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("mattermost: %s %s failed: %s", method, path, c.scrub(err.Error()))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse))
	if err != nil {
		return fmt.Errorf("mattermost: %s %s: cannot read response", method, path)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			ID         string `json:"id"`
			Message    string `json:"message"`
			StatusCode int    `json:"status_code"`
		}
		_ = json.Unmarshal(raw, &apiErr)
		msg := c.scrub(apiErr.Message)
		if msg == "" {
			msg = c.scrub(strings.TrimSpace(string(raw)))
		}
		low := strings.ToLower(apiErr.ID + " " + apiErr.Message + " " + string(raw))
		if strings.Contains(low, "suspend") {
			c.gate.recordSuspended()
			return &mmError{
				Status:    resp.StatusCode,
				ID:        c.scrub(apiErr.ID),
				Message:   msg,
				Suspended: true,
			}
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			ra := parseMMRetryAfter(resp.Header, c.now())
			susp, _ := c.gate.record429(ra)
			return &mmError{
				Status:     http.StatusTooManyRequests,
				ID:         c.scrub(apiErr.ID),
				Message:    msg,
				RetryAfter: ra,
				Suspended:  susp,
			}
		}
		return &mmError{
			Status:  resp.StatusCode,
			ID:      c.scrub(apiErr.ID),
			Message: msg,
		}
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("mattermost: %s %s: unexpected answer", method, path)
	}
	return nil
}

type mmUser struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Locale    string `json:"locale"`
	IsBot     bool   `json:"is_bot"`
}

type mmChannel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
}

func (ch mmChannel) title() string {
	if ch.Type == "D" {
		return "direct message"
	}
	if s := strings.TrimSpace(ch.DisplayName); s != "" {
		return s
	}
	return strings.TrimSpace(ch.Name)
}

type mmPost struct {
	ID        string         `json:"id"`
	CreateAt  int64          `json:"create_at"`
	DeleteAt  int64          `json:"delete_at"`
	ChannelID string         `json:"channel_id"`
	UserID    string         `json:"user_id"`
	RootID    string         `json:"root_id"`
	ReplyToID string         `json:"reply_to_id"`
	Message   string         `json:"message"`
	Props     map[string]any `json:"props"`
	question  *questionSource
}

func (c *mmClient) getMe(ctx context.Context) (mmUser, error) {
	var u mmUser
	err := c.call(ctx, http.MethodGet, "/api/v4/users/me", nil, &u, false)
	return u, err
}

func (c *mmClient) getUser(ctx context.Context, id string) (mmUser, error) {
	var u mmUser
	err := c.call(ctx, http.MethodGet, "/api/v4/users/"+url.PathEscape(id), nil, &u, false)
	return u, err
}

func (c *mmClient) getChannel(ctx context.Context, id string) (mmChannel, error) {
	var ch mmChannel
	err := c.call(ctx, http.MethodGet, "/api/v4/channels/"+url.PathEscape(id), nil, &ch, false)
	return ch, err
}

func (c *mmClient) getPost(ctx context.Context, id string) (mmPost, error) {
	var p mmPost
	err := c.call(ctx, http.MethodGet, "/api/v4/posts/"+url.PathEscape(id), nil, &p, false)
	return p, err
}

func (c *mmClient) createPost(ctx context.Context, channelID, message, rootID string, props map[string]any) (mmPost, error) {
	body := map[string]any{
		"channel_id": channelID,
		"message":    message,
	}
	if rootID != "" {
		body["root_id"] = rootID
	}
	if len(props) > 0 {
		body["props"] = props
	}
	var p mmPost
	err := c.call(ctx, http.MethodPost, "/api/v4/posts?set_online=true", body, &p, true)
	return p, err
}

func (c *mmClient) updatePost(ctx context.Context, postID, message string, props map[string]any) (mmPost, error) {
	body := map[string]any{
		"id":      postID,
		"message": message,
	}
	if len(props) > 0 {
		body["props"] = props
	}
	var p mmPost
	err := c.call(ctx, http.MethodPut, "/api/v4/posts/"+url.PathEscape(postID), body, &p, false)
	return p, err
}

func (c *mmClient) deletePost(ctx context.Context, postID string) error {
	return c.call(ctx, http.MethodDelete, "/api/v4/posts/"+url.PathEscape(postID), nil, nil, false)
}

func (c *mmClient) directChannel(ctx context.Context, botUserID, userID string) (mmChannel, error) {
	var ch mmChannel
	err := c.call(ctx, http.MethodPost, "/api/v4/channels/direct", []string{botUserID, userID}, &ch, false)
	return ch, err
}

func (c *mmClient) typing(ctx context.Context, botUserID, channelID, parentID string) error {
	body := map[string]any{"channel_id": channelID}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	return c.call(ctx, http.MethodPost, "/api/v4/users/"+url.PathEscape(botUserID)+"/typing", body, nil, false)
}

// ---- WebSocket event parsing & connection loop ----

type mmWSEvent struct {
	Event     string          `json:"event"`
	Data      json.RawMessage `json:"data"`
	Broadcast struct {
		ChannelID string `json:"channel_id"`
		UserID    string `json:"user_id"`
	} `json:"broadcast"`
	Seq int64 `json:"seq"`
}

type mmPostedEvent struct {
	ChannelType string
	SenderName  string
	Post        mmPost
	Edited      bool
}

func parseMMPostedEvent(raw json.RawMessage) (mmPostedEvent, bool) {
	var d struct {
		ChannelType string          `json:"channel_type"`
		SenderName  string          `json:"sender_name"`
		Post        json.RawMessage `json:"post"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return mmPostedEvent{}, false
	}
	postRaw := bytes.TrimSpace(d.Post)
	if len(postRaw) == 0 {
		return mmPostedEvent{}, false
	}
	if postRaw[0] == '"' {
		var s string
		if err := json.Unmarshal(postRaw, &s); err != nil {
			return mmPostedEvent{}, false
		}
		postRaw = []byte(s)
	}
	var p mmPost
	if err := json.Unmarshal(postRaw, &p); err != nil {
		return mmPostedEvent{}, false
	}
	return mmPostedEvent{
		ChannelType: d.ChannelType,
		SenderName:  strings.TrimPrefix(strings.TrimSpace(d.SenderName), "@"),
		Post:        p,
	}, true
}

func mmIsBotPost(p mmPost) bool {
	if p.Props == nil {
		return false
	}
	switch v := p.Props["from_bot"].(type) {
	case string:
		return strings.EqualFold(v, "true")
	case bool:
		return v
	}
	return false
}

// mmParentID resolves the parent post ID of an incoming post:
// root_id, else reply_to_id, else props.reply_post.id (ADR 0026 decision 4).
func mmParentID(p mmPost) string {
	if p.RootID != "" {
		return p.RootID
	}
	if p.ReplyToID != "" {
		return p.ReplyToID
	}
	id, _, _ := mmReplyPostInfo(p)
	return id
}

func mmReplyPostInfo(p mmPost) (id, userID, message string) {
	if p.Props == nil {
		return "", "", ""
	}
	rp, ok := p.Props["reply_post"].(map[string]any)
	if !ok {
		return "", "", ""
	}
	id, _ = rp["id"].(string)
	userID, _ = rp["user_id"].(string)
	message, _ = rp["message"].(string)
	return id, userID, message
}

func jitterDuration(base time.Duration) time.Duration {
	var b [8]byte
	_, _ = rand.Read(b[:])
	// Jitter factor in [0.80, 1.20].
	frac := float64(binary.LittleEndian.Uint64(b[:])%401) / 1000.0 // 0.000 .. 0.400
	d := time.Duration(float64(base) * (0.8 + frac))
	if d > mmWSBackoffMax {
		return mmWSBackoffMax
	}
	return max(d, time.Millisecond)
}

type mmWSHandlers struct {
	OnHello  func(ctx context.Context, botUserID string) (resolvedBotID string, err error)
	OnPosted func(ctx context.Context, ev mmPostedEvent)
	OnError  func(ctx context.Context, err error)
	// BackoffMin/Max allow fast unit tests when non-zero.
	BackoffMin time.Duration
	BackoffMax time.Duration
}

// runWS maintains the Mattermost-compatible WebSocket connection with header
// auth, 20 s pings, jittered exponential backoff (1 s -> 2 min), and stops on
// HTTP 401.
func (c *mmClient) runWS(ctx context.Context, h mmWSHandlers) {
	minB := h.BackoffMin
	if minB <= 0 {
		minB = mmWSBackoffMin
	}
	maxB := h.BackoffMax
	if maxB <= 0 {
		maxB = mmWSBackoffMax
	}
	backoff := minB

	for ctx.Err() == nil {
		if susp, until := c.gate.suspended(); susp {
			wait := max(until.Sub(c.now()), time.Millisecond)
			if h.OnError != nil {
				h.OnError(ctx, &mmError{
					Status:    http.StatusTooManyRequests,
					Suspended: true,
					Message:   "paused until " + until.UTC().Format(time.RFC3339),
				})
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, callTimeout)
		conn, resp, err := websocket.Dial(dialCtx, c.wsURL, &websocket.DialOptions{
			HTTPClient: c.wsHC,
			HTTPHeader: http.Header{
				"Authorization": {"Bearer " + c.token},
				"User-Agent":    {"k9w"},
			},
		})
		dialCancel()

		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if resp != nil {
				switch resp.StatusCode {
				case http.StatusUnauthorized:
					if h.OnError != nil {
						h.OnError(ctx, &mmError{Status: http.StatusUnauthorized})
					}
					return // Stop on 401: do not retry in a loop.
				case http.StatusForbidden:
					if h.OnError != nil {
						h.OnError(ctx, &mmError{Status: http.StatusForbidden, ID: "websocket"})
					}
					return // Missing capability: do not retry in a loop.
				case http.StatusTooManyRequests:
					ra := parseMMRetryAfter(resp.Header, c.now())
					susp, _ := c.gate.record429(ra)
					if h.OnError != nil {
						h.OnError(ctx, &mmError{Status: http.StatusTooManyRequests, RetryAfter: ra, Suspended: susp})
					}
					if susp {
						continue
					}
					if ra > backoff {
						backoff = min(ra, maxB)
					}
				default:
					if h.OnError != nil {
						h.OnError(ctx, fmt.Errorf("mattermost: websocket HTTP %d: %s", resp.StatusCode, c.scrub(err.Error())))
					}
				}
			} else if h.OnError != nil {
				var be *netguard.BlockedError
				if errors.As(err, &be) {
					h.OnError(ctx, fmt.Errorf("mattermost: websocket connect failed: %w", be))
				} else {
					h.OnError(ctx, fmt.Errorf("mattermost: websocket connect failed: %s", c.scrub(err.Error())))
				}
			}
			wait := min(jitterDuration(backoff), maxB)
			backoff = min(backoff*2, maxB)
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}

		conn.SetReadLimit(mmWSReadLimit)
		connectedOK, stopLoop, readErr := c.serveWSConn(ctx, conn, h)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if stopLoop || ctx.Err() != nil {
			return
		}
		if connectedOK {
			backoff = minB
		}
		if readErr != nil && h.OnError != nil {
			h.OnError(ctx, readErr)
		}
		wait := min(jitterDuration(backoff), maxB)
		backoff = min(backoff*2, maxB)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *mmClient) serveWSConn(ctx context.Context, conn *websocket.Conn, h mmWSHandlers) (gotHello, stopLoop bool, readErr error) {
	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	pingEvery := c.pingInt
	if pingEvery <= 0 {
		pingEvery = defaultMMWSPing
	}
	// A pong is seen only while the loop below reads. An event handled for longer
	// than the ping waits is not a dead connection: closing it would cancel that
	// event and lose the next ones. The count is odd while one is handled.
	var handling atomic.Int64
	var pingWG sync.WaitGroup
	pingWG.Add(1)
	go func() {
		defer pingWG.Done()
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-t.C:
				pctx, pcancel := context.WithTimeout(connCtx, min(10*time.Second, pingEvery))
				before := handling.Load()
				err := conn.Ping(pctx)
				pcancel()
				if err != nil && (before%2 == 1 || handling.Load() != before) {
					continue // the next ping tells
				}
				if err != nil {
					connCancel()
					return
				}
			}
		}
	}()
	defer func() {
		connCancel()
		pingWG.Wait()
	}()

	var botUserID string
	for {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			if ctx.Err() != nil {
				return gotHello, true, nil
			}
			return gotHello, false, fmt.Errorf("mattermost: websocket closed: %s", c.scrub(err.Error()))
		}
		var ev mmWSEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		switch ev.Event {
		case "hello":
			gotHello = true
			botUserID = ev.Broadcast.UserID
			if h.OnHello != nil {
				handling.Add(1)
				resolved, herr := h.OnHello(connCtx, botUserID)
				handling.Add(1)
				if herr != nil {
					var me *mmError
					if errors.As(herr, &me) && (me.Status == http.StatusUnauthorized || me.Status == http.StatusForbidden) {
						if h.OnError != nil {
							h.OnError(ctx, herr)
						}
						return gotHello, true, nil
					}
					return gotHello, false, herr
				}
				if resolved != "" {
					botUserID = resolved
				}
			}
		case "posted", "post_edited":
			pe, ok := parseMMPostedEvent(ev.Data)
			if !ok {
				continue
			}
			if pe.Post.UserID == "" || (botUserID != "" && pe.Post.UserID == botUserID) || mmIsBotPost(pe.Post) {
				continue
			}
			if h.OnPosted != nil {
				pe.Edited = ev.Event == "post_edited"
				handling.Add(1)
				h.OnPosted(connCtx, pe)
				handling.Add(1)
			}
		}
	}
}

// ---- mmMessenger: messenger implementation for Mattermost-compatible channels ----

type mmMessenger struct {
	c            *mmClient
	botUserID    string
	editInterval time.Duration
}

func (m *mmMessenger) Kind() string { return ChannelMattermost }

func (m *mmMessenger) Send(ctx context.Context, chatID, body, replyTo string, buttons []button) (string, error) {
	chunks := splitMMMarkdown(body, m.c.limit())
	if len(chunks) == 0 {
		chunks = []string{body}
	}
	chunks[len(chunks)-1] = appendMMButtons(chunks[len(chunks)-1], buttons)
	var lastID string
	for _, ch := range chunks {
		p, err := m.c.createPost(ctx, chatID, ch, replyTo, nil)
		if err != nil && tooLong(err, utf8.RuneCountInString(ch)) {
			// The server keeps a smaller post size: post this part in pieces of
			// that size, and split at it from now on.
			m.c.postLimit.Store(mmSafePostChars)
			for _, part := range splitMMMarkdown(ch, mmSafePostChars) {
				if p, err = m.c.createPost(ctx, chatID, part, replyTo, nil); err != nil {
					return lastID, err
				}
				lastID = p.ID
			}
			continue
		}
		if err != nil {
			return lastID, err
		}
		lastID = p.ID
	}
	return lastID, nil
}

func (m *mmMessenger) SendPlain(ctx context.Context, chatID, text, replyTo string, buttons []button) (string, error) {
	return m.Send(ctx, chatID, text, replyTo, buttons)
}

func (m *mmMessenger) Edit(ctx context.Context, _, msgID, body string, buttons []button) error {
	text := appendMMButtons(body, buttons)
	if n := utf8.RuneCountInString(text); n > m.c.limit() {
		// Too long for one post here: the caller sends it with Send, which splits.
		return fmt.Errorf("mattermost: answer of %d characters is over the post size %d", n, m.c.limit())
	}
	_, err := m.c.updatePost(ctx, msgID, text, nil)
	if err != nil && tooLong(err, utf8.RuneCountInString(text)) {
		m.c.postLimit.Store(mmSafePostChars)
	}
	return err
}

func (m *mmMessenger) EditRaw(ctx context.Context, _, msgID, text string, _ bool) error {
	_, err := m.c.updatePost(ctx, msgID, clipRunes(text, m.c.limit()), nil)
	return err
}

func (m *mmMessenger) Delete(ctx context.Context, _, msgID string) bool {
	if msgID == "" {
		return false
	}
	return m.c.deletePost(ctx, msgID) == nil
}

func (m *mmMessenger) Typing(ctx context.Context, chatID, parentID string) {
	if m.botUserID == "" {
		return
	}
	_ = m.c.typing(ctx, m.botUserID, chatID, parentID)
}

func (m *mmMessenger) RenderAnswer(md string) []string {
	chunks := splitMMMarkdown(md, m.c.limit()-240)
	if len(chunks) > maxChunks {
		chunks = chunks[:maxChunks]
		chunks[maxChunks-1] = appendMMTail(chunks[maxChunks-1], "\n\n*… the answer was cut. Open k9w for the rest.*")
	}
	return chunks
}

func (m *mmMessenger) AppendTail(chunk, tailHTML string) string {
	return appendMMTail(chunk, HTMLToMarkdown(tailHTML))
}

func (m *mmMessenger) FromHTML(htmlStr string) string { return HTMLToMarkdown(htmlStr) }

func (m *mmMessenger) EditInterval() time.Duration {
	if m.editInterval > 0 {
		return m.editInterval
	}
	return defaultMMEditInterval
}

func (m *mmMessenger) TypingInterval() time.Duration { return mmTypingInterval }
