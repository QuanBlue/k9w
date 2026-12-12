package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/store"
)

type fixedMMResolver map[string][]netip.Addr

func (r fixedMMResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, errors.New("no such host: " + host)
}

func TestMMGuardedTransportsAndRedirects(t *testing.T) {
	restHC := mmGuardedHTTPClient(nil)
	wsHC := mmGuardedWSClient(nil)

	restTr, ok := restHC.Transport.(*http.Transport)
	if !ok || restTr.DialContext == nil || restTr.Proxy == nil || restTr.TLSClientConfig == nil || restTr.TLSClientConfig.MinVersion != tls.VersionTLS12 || !restTr.ForceAttemptHTTP2 {
		t.Fatalf("unexpected REST guarded transport: %+v", restTr)
	}
	wsTr, ok := wsHC.Transport.(*http.Transport)
	if !ok || wsTr.DialContext == nil || wsTr.Proxy == nil || wsTr.TLSClientConfig == nil || wsTr.TLSClientConfig.MinVersion != tls.VersionTLS12 || wsTr.ForceAttemptHTTP2 {
		t.Fatalf("unexpected WS guarded transport: %+v", wsTr)
	}

	// Redirects must never be followed on REST or WebSocket requests.
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(redir.Close)

	c, err := newMMClientWithPolicy(redir.URL, "", testMMToken, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("newMMClientWithPolicy: %v", err)
	}
	if _, err := c.getMe(t.Context()); err == nil {
		t.Fatal("expected REST redirect to fail")
	} else {
		var me *mmError
		if !errors.As(err, &me) || me.Status != http.StatusFound {
			t.Fatalf("REST redirect err = %v, want HTTP 302 mmError", err)
		}
	}

	wsCtx, wsCancel := context.WithCancel(t.Context())
	defer wsCancel()
	wsErrCh := make(chan error, 1)
	go c.runWS(wsCtx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnError: func(_ context.Context, err error) {
			select {
			case wsErrCh <- err:
				wsCancel()
			default:
			}
		},
	})
	select {
	case err := <-wsErrCh:
		if !strings.Contains(err.Error(), "302") {
			t.Fatalf("WS redirect err = %v, want HTTP 302", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WS redirect error")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times", targetHits.Load())
	}
}

func TestMMClientNetguardRESTAndWebSocket(t *testing.T) {
	fm := newFakeMM(t)

	// 1. In-cluster policy (AllowLoopback: false) blocks loopback REST and WebSocket dials.
	strictPol := &netguard.Policy{
		AllowLoopback: false,
		Own:           []netip.Addr{netip.MustParseAddr("10.96.0.1")},
		AllowFlag:     netguard.NoOption,
	}
	cStrict, err := newMMClientWithPolicy(fm.URL, fm.wsURL(), testMMToken, nil, nil, strictPol, nil)
	if err != nil {
		t.Fatalf("newMMClientWithPolicy strict: %v", err)
	}
	if _, err := cStrict.getMe(t.Context()); !netguard.IsBlocked(err) {
		t.Fatalf("REST loopback under strict policy: err = %v, want netguard.ErrBlocked", err)
	}

	wsCtx, wsCancel := context.WithCancel(t.Context())
	defer wsCancel()
	wsErrCh := make(chan error, 1)
	go cStrict.runWS(wsCtx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnError: func(_ context.Context, err error) {
			select {
			case wsErrCh <- err:
				wsCancel()
			default:
			}
		},
	})
	select {
	case err := <-wsErrCh:
		if !netguard.IsBlocked(err) {
			t.Fatalf("WS loopback under strict policy: err = %v, want netguard.ErrBlocked", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for strict WS block error")
	}
	fm.mu.Lock()
	wsConns := fm.wsConns
	fm.mu.Unlock()
	if wsConns != 0 {
		t.Fatalf("fakeMM received %d WS connections despite netguard block", wsConns)
	}

	// 2. DNS rebinding to metadata (169.254.169.254) or Own cluster IP is blocked on REST and WS even with AllowLoopback: true.
	rebindPol := &netguard.Policy{
		AllowLoopback: true,
		Own:           []netip.Addr{netip.MustParseAddr("10.96.0.1")},
		AllowFlag:     netguard.NoOption,
		Resolver: fixedMMResolver{
			"meta.example.test": {netip.MustParseAddr("169.254.169.254")},
			"own.example.test":  {netip.MustParseAddr("10.96.0.1")},
		},
	}
	cMeta, err := newMMClientWithPolicy("https://meta.example.test", "wss://meta.example.test/api/v4/websocket", testMMToken, nil, nil, rebindPol, nil)
	if err != nil {
		t.Fatalf("newMMClientWithPolicy meta: %v", err)
	}
	if _, err := cMeta.getMe(t.Context()); !netguard.IsBlocked(err) {
		t.Fatalf("REST DNS->metadata: err = %v, want netguard.ErrBlocked", err)
	}

	wsMetaCtx, wsMetaCancel := context.WithCancel(t.Context())
	defer wsMetaCancel()
	wsMetaCh := make(chan error, 1)
	go cMeta.runWS(wsMetaCtx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnError: func(_ context.Context, err error) {
			select {
			case wsMetaCh <- err:
				wsMetaCancel()
			default:
			}
		},
	})
	select {
	case err := <-wsMetaCh:
		if !netguard.IsBlocked(err) {
			t.Fatalf("WS DNS->metadata: err = %v, want netguard.ErrBlocked", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WS metadata block error")
	}

	cOwn, err := newMMClientWithPolicy("https://own.example.test", "", testMMToken, nil, nil, rebindPol, nil)
	if err != nil {
		t.Fatalf("newMMClientWithPolicy own: %v", err)
	}
	if _, err := cOwn.getMe(t.Context()); !netguard.IsBlocked(err) {
		t.Fatalf("REST DNS->Own: err = %v, want netguard.ErrBlocked", err)
	}

	// 3. Default policy (AllowLoopback: true, hc == nil) connects to loopback fakeMM on both REST and WebSocket.
	cLocal, err := newMMClientWithPolicy(fm.URL, fm.wsURL(), testMMToken, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("newMMClientWithPolicy local: %v", err)
	}
	me, err := cLocal.getMe(t.Context())
	if err != nil || me.Username != "k9w_mm_bot" {
		t.Fatalf("REST loopback under default policy: me=%+v err=%v", me, err)
	}
	wsLocalCtx, wsLocalCancel := context.WithCancel(t.Context())
	defer wsLocalCancel()
	helloCh := make(chan string, 1)
	go cLocal.runWS(wsLocalCtx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnHello: func(_ context.Context, botID string) (string, error) {
			select {
			case helloCh <- botID:
				wsLocalCancel()
			default:
			}
			return botID, nil
		},
	})
	select {
	case id := <-helloCh:
		if id != testMMBotID {
			t.Fatalf("WS hello botID = %q, want %q", id, testMMBotID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WS hello under default policy")
	}
}

func TestMMServiceNetguardSaveTestAndInternalNetworks(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)

	// 1. In-cluster policy (Options.HTTPClient == nil, Options.Net with AllowLoopback: false & Own).
	clusterPol := &netguard.Policy{
		AllowLoopback: false,
		Own:           []netip.Addr{netip.MustParseAddr("10.96.0.1")},
		AllowFlag:     netguard.NoOption,
	}
	svcCluster, err := New(Options{
		Backend:  store.NewMemoryBackend(),
		TokenKey: bytes.Repeat([]byte{0x42}, store.KeySize),
		Net:      clusterPol,
	})
	if err != nil {
		t.Fatalf("New cluster svc: %v", err)
	}
	svcCluster.Start()
	defer svcCluster.Close()

	blockedCases := []struct {
		name string
		in   MMConfigInput
	}{
		{"metadata api", MMConfigInput{APIURL: "https://169.254.169.254", Token: testMMToken}},
		{"azure metadata api", MMConfigInput{APIURL: "https://168.63.129.16", Token: testMMToken}},
		{"unspecified api", MMConfigInput{APIURL: "https://0.0.0.0", Token: testMMToken}},
		{"loopback http api in cluster", MMConfigInput{APIURL: fm.URL, Token: testMMToken}},
		{"loopback https api in cluster", MMConfigInput{APIURL: "https://127.0.0.1:8443", Token: testMMToken}},
		{"own cluster api", MMConfigInput{APIURL: "https://10.96.0.1:443", Token: testMMToken}},
		{"metadata wsUrl", MMConfigInput{APIURL: "https://10.20.30.40", WSURL: "wss://169.254.169.254/api/v4/websocket", Token: testMMToken}},
		{"loopback wsUrl in cluster", MMConfigInput{APIURL: "https://10.20.30.40", WSURL: fm.wsURL(), Token: testMMToken}},
		{"own cluster wsUrl", MMConfigInput{APIURL: "https://10.20.30.40", WSURL: "wss://10.96.0.1/api/v4/websocket", Token: testMMToken}},
	}
	for _, tc := range blockedCases {
		if err := svcCluster.SetMattermost(ctx, primaryID, tc.in, "root"); !errors.Is(err, ErrInvalid) || !netguard.IsBlocked(err) {
			t.Errorf("SetMattermost(%s) = %v, want ErrInvalid + netguard.ErrBlocked", tc.name, err)
		}
		if _, err := svcCluster.TestMattermost(ctx, primaryID, tc.in); !errors.Is(err, ErrInvalid) || !netguard.IsBlocked(err) {
			t.Errorf("TestMattermost(%s) = %v, want ErrInvalid + netguard.ErrBlocked", tc.name, err)
		}
	}

	// Private internal chat server IP (RFC 1918) is ALLOWED to be saved in cluster mode.
	if err := svcCluster.SetMattermost(ctx, primaryID, MMConfigInput{
		APIURL: "https://10.20.30.40",
		WSURL:  "wss://192.168.10.20/api/v4/websocket",
		Token:  testMMToken,
	}, "root"); err != nil {
		t.Fatalf("SetMattermost private internal network failed: %v", err)
	}

	// 2. Local/test policy (Options.HTTPClient == nil, Options.Net == nil -> defaultMMNetPolicy with AllowLoopback: true).
	svcLocal, err := New(Options{
		Backend:  store.NewMemoryBackend(),
		TokenKey: bytes.Repeat([]byte{0x43}, store.KeySize),
	})
	if err != nil {
		t.Fatalf("New local svc: %v", err)
	}
	svcLocal.Start()
	defer svcLocal.Close()

	// Metadata still refused even in local mode.
	if err := svcLocal.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: "https://169.254.169.254", Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) || !netguard.IsBlocked(err) {
		t.Fatalf("SetMattermost metadata in local mode = %v, want ErrInvalid + netguard.ErrBlocked", err)
	}
	// Loopback fakeMM works in local mode for both save and test with Options.HTTPClient == nil.
	if err := svcLocal.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatalf("SetMattermost loopback in local mode: %v", err)
	}
	res, err := svcLocal.TestMattermost(ctx, primaryID, MMConfigInput{})
	if err != nil || !res.OK || res.BotName != "k9w_mm_bot" {
		t.Fatalf("TestMattermost loopback in local mode: res=%+v err=%v", res, err)
	}
}
