package app

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fxamacker/cbor/v2"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/stats"
)

// forwardCluster is a fake API server with the pod default/web-0, whose port
// forward reaches a web page. streams counts the port forwards it accepted.
func forwardCluster(t *testing.T) (cfg *rest.Config, streams *atomic.Int32) {
	t.Helper()
	pod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "hello from the pod")
	}))
	t.Cleanup(pod.Close)
	streams = &atomic.Int32{}
	const path = "/api/v1/namespaces/default/pods/web-0"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(code int, body string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
		forbidden := `{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"forbidden by the fake API"}`
		switch r.URL.Path {
		case "/version":
			reply(200, `{"gitVersion":"v1.34.0"}`)
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			reply(201, `{"status":{"allowed":true}}`)
		case path:
			reply(200, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-0","namespace":"default","uid":"uid-1"},"status":{"phase":"Running","podIP":"10.1.2.3"}}`)
		case path + "/portforward":
			// The WebSocket tunnel is a GET, refused here: SPDY follows.
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				reply(403, forbidden)
				return
			}
			streams.Add(1)
			serveForward(w, r, pod.Listener.Addr().String())
		default:
			reply(403, forbidden)
		}
	}))
	t.Cleanup(api.Close)
	return &rest.Config{Host: api.URL}, streams
}

// serveForward is the kubelet's side of a port forward to addr.
func serveForward(w http.ResponseWriter, r *http.Request, addr string) {
	if _, err := httpstream.Handshake(r, w, []string{"portforward.k8s.io"}); err != nil {
		return
	}
	data := make(chan httpstream.Stream, 4)
	conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(s httpstream.Stream, _ <-chan struct{}) error {
		if s.Headers().Get("streamType") == "data" {
			data <- s
		}
		return nil
	})
	if conn == nil {
		return
	}
	defer conn.Close()
	for {
		select {
		case s := <-data:
			go func() {
				c, err := net.Dial("tcp", addr)
				if err != nil {
					return
				}
				defer c.Close()
				go func() { _, _ = io.Copy(c, s); _ = c.Close() }()
				_, _ = io.Copy(s, c)
				_ = s.Close()
			}()
		case <-conn.CloseChan():
			return
		}
	}
}

// testKey is a software passkey: what a browser hands back for the options of
// a begin request.
type testKey struct {
	t      *testing.T
	origin string
	priv   *ecdsa.PrivateKey
	id     []byte
}

func newTestKey(t *testing.T, origin string) *testKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	return &testKey{t: t, origin: origin, priv: priv, id: id}
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (k *testKey) challenge(r resp) string {
	k.t.Helper()
	var o struct {
		PublicKey struct{ Challenge string } `json:"publicKey"`
	}
	if err := json.Unmarshal(r.body, &o); err != nil || r.status != 200 || o.PublicKey.Challenge == "" {
		k.t.Fatalf("begin: %d %s", r.status, r.body)
	}
	return o.PublicKey.Challenge
}

// answer returns the client data and the authenticator data (present and
// verified user) of a ceremony.
func (k *testKey) answer(typ string, begin resp, flags byte) (clientData, authData []byte) {
	k.t.Helper()
	clientData, _ = json.Marshal(map[string]any{"type": typ, "challenge": k.challenge(begin), "origin": k.origin, "crossOrigin": false})
	rp := sha256.Sum256([]byte("localhost"))
	return clientData, binary.BigEndian.AppendUint32(append(rp[:], flags|0x01|0x04), 0)
}

func (k *testKey) body(response map[string]any, extra map[string]any) string {
	m := map[string]any{"credential": map[string]any{
		"id": b64url(k.id), "rawId": b64url(k.id), "type": "public-key",
		"clientExtensionResults": map[string]any{}, "response": response,
	}}
	for key, v := range extra {
		m[key] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// register is the body of register/finish.
func (k *testKey) register(begin resp) string {
	k.t.Helper()
	cd, ad := k.answer("webauthn.create", begin, 0x40) // with the credential
	point, err := k.priv.PublicKey.Bytes()             // 0x04 || X || Y
	if err != nil {
		k.t.Fatal(err)
	}
	em, err := cbor.CTAP2EncOptions().EncMode()
	if err != nil {
		k.t.Fatal(err)
	}
	cose, err := em.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		k.t.Fatal(err)
	}
	ad = append(ad, make([]byte, 16)...) // AAGUID
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(k.id)))
	ad = append(append(ad, k.id...), cose...)
	obj, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	if err != nil {
		k.t.Fatal(err)
	}
	return k.body(map[string]any{"clientDataJSON": b64url(cd), "attestationObject": b64url(obj), "transports": []string{"internal"}},
		map[string]any{"label": "test key"})
}

// assert is the body of login/finish.
func (k *testKey) assert(begin resp) string {
	k.t.Helper()
	cd, ad := k.answer("webauthn.get", begin, 0)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := k.priv.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		k.t.Fatal(err)
	}
	return k.body(map[string]any{"clientDataJSON": b64url(cd), "authenticatorData": b64url(ad), "signature": b64url(sig)}, nil)
}

// meteredProvider answers every call and says it used 80 tokens.
type meteredProvider struct{}

func (meteredProvider) Complete(_ context.Context, _ ai.Request, onText func(string)) (*ai.Response, error) {
	if onText != nil {
		onText("ok")
	}
	return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: "ok"}, Stop: ai.StopEnd,
		Usage: ai.Usage{InputTokens: 50, OutputTokens: 30}}, nil
}

// ask sends one question over a WebSocket and returns how the turn ended: the
// end of the answer, or the code it was refused with.
func ask(t *testing.T, c *client) string {
	t.Helper()
	ws := c.mustDial()
	defer ws.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"t1","ai":{"kind":"ask","model":"p/m","text":"why is it failing"}}`)); err != nil {
		t.Fatal(err)
	}
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var f struct{ T, Ev, End, Code string }
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.Ev == ai.EvDone {
			if f.Code != "" {
				return f.Code
			}
			return f.End
		}
	}
}

// Two replicas behind a load balancer without affinity: every request goes to
// the other replica than the one before, and no answer depends on which gives
// it. The replicas share nothing but their Secrets.
func TestAlternatingReplicas(t *testing.T) {
	cluster, streams := forwardCluster(t)
	r := newReplicaSet(t, replicaOptions{
		host:    "localhost", // passkeys are refused for an IP address
		cluster: cluster,
		args:    []string{"--feature-ai", "--ai-config=/unused/ai.yaml", "--feature-port-forward"},
		deps: func(d *Deps) {
			y := "providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\nlimits:\n  requestsPerMinute: 100\n  tokensPerDay: 100\n"
			cfg, err := ai.ParseConfig([]byte(y), func(string) string { return "fake-key" }, func(string) ([]byte, error) { return nil, errors.New("no files") })
			if err != nil {
				t.Fatal(err)
			}
			d.AIConfig = cfg
			d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return meteredProvider{}, nil }
		},
	})
	r.alternate.Store(true)

	// Enrollment: begun on one replica, confirmed on the other.
	c := adminClient(t, r.env)
	secret := c.totp

	// A passkey: registered across the two.
	key := newTestKey(t, r.origin)
	begin := c.post("/api/auth/webauthn/register/begin", `{}`)
	if res := c.post("/api/auth/webauthn/register/finish", key.register(begin)); res.status != 200 {
		t.Fatalf("register: %d %s", res.status, res.body)
	}

	// Signing in with it: password, begin and finish, each on the next replica.
	r.clock.Advance(time.Minute)
	p := r.client()
	if res := p.login("root", testPassword); res.status != 200 {
		t.Fatalf("login: %d %s", res.status, res.body)
	}
	begin = p.post("/api/auth/webauthn/login/begin", `{}`)
	pending, answer := p.cookie, key.assert(begin)
	if res := p.post("/api/auth/webauthn/login/finish", answer); res.status != 200 {
		t.Fatalf("passkey login: %d %s", res.status, res.body)
	}
	for range 2 {
		if res := p.me(); res.status != 200 {
			t.Fatalf("me after the passkey: %d %s", res.status, res.body)
		}
	}
	// The challenge is spent on both.
	for range 2 {
		replay := &client{e: r.env, cookie: pending}
		if res := replay.post("/api/auth/webauthn/login/finish", answer); res.status < 400 {
			t.Fatalf("a challenge answered twice: %d %s", res.status, res.body)
		}
	}

	// A wait counts the failures of both replicas: neither saw three. Each
	// replica writes its failures within a second and reads the others' when
	// its copy is a second old, so both know of all of them within about two.
	r.clock.Advance(time.Minute)
	r.addUser("bob", "k9w:viewer")
	bob := r.client()
	for range 3 {
		r.clock.Advance(time.Second)
		expect(t, bob.login("bob", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	time.Sleep(3 * time.Second)
	for range 2 {
		expect(t, bob.login("bob", testPassword), http.StatusTooManyRequests, "locked")
	}

	// A port forward made on one replica is served by both, each through a
	// stream of its own.
	r.clock.Advance(time.Minute)
	res := p.post("/api/portforward", `{"namespace":"default","pod":"web-0","port":8080}`)
	url, _ := res.json()["url"].(string)
	i := strings.Index(url, "/_pf/")
	if res.status != 201 || i < 0 {
		t.Fatalf("forward: %d %s", res.status, res.body)
	}
	path := url[i:]
	for n := range 4 {
		if res := p.do(http.MethodGet, path, ""); res.status != 200 || string(res.body) != "hello from the pod" {
			t.Fatalf("request %d through the forward: %d %s", n, res.status, res.body)
		}
	}
	if n := streams.Load(); n < 2 {
		t.Fatalf("%d streams: one replica served every request", n)
	}
	for range 2 {
		res := p.do(http.MethodGet, "/api/portforward", "")
		if l, _ := res.json()["forwards"].([]any); res.status != 200 || len(l) != 1 {
			t.Fatalf("the list of forwards: %d %s", res.status, res.body)
		}
	}

	// The assistant's daily tokens are one budget: 100, and each turn uses 80.
	r.alternate.Store(false)
	turn := func(replica int32) string {
		r.pick.Store(replica)
		end := ask(t, p)
		r.apps[replica].Flush() // else within ten seconds
		r.clock.Advance(3 * time.Second)
		return end
	}
	if end := turn(0); end != ai.EndAnswer {
		t.Fatalf("first turn: %q", end)
	}
	if end := turn(1); end != ai.EndAnswer {
		t.Fatalf("second turn: %q", end)
	}
	// Each replica gave 80 tokens only; together they are over the limit.
	for _, replica := range []int32{0, 1} {
		if end := turn(replica); end != "rate_limited" {
			t.Fatalf("a turn over the shared budget on replica %d: %q", replica, end)
		}
	}
	r.alternate.Store(true)

	// Signing out on one replica ends the session and its forward on both.
	old := p.cookie
	if res := p.post("/api/auth/logout", `{}`); res.status != 200 {
		t.Fatalf("logout: %d %s", res.status, res.body)
	}
	r.clock.Advance(3 * time.Second)
	for range 2 {
		p.cookie = old
		if res := p.me(); res.status != http.StatusUnauthorized {
			t.Fatalf("a replica still accepts the session: %d %s", res.status, res.body)
		}
	}
	for range 2 {
		if res := p.do(http.MethodGet, path, ""); res.status != http.StatusNotFound {
			t.Fatalf("a replica still serves the forward: %d %s", res.status, res.body)
		}
	}

	// One set of statistics, whichever replica is asked.
	r.clock.Advance(30 * time.Second)
	admin := r.client()
	if res := admin.login("root", testPassword); res.status != 200 {
		t.Fatalf("login: %d %s", res.status, res.body)
	}
	if res := admin.post("/api/auth/totp", `{"code":"`+r.code(secret)+`"}`); res.status != 200 {
		t.Fatalf("totp: %d %s", res.status, res.body)
	}
	admin.me()
	for _, a := range r.apps {
		a.Flush()
	}
	totals := func() stats.Totals {
		r.clock.Advance(3 * time.Second)
		res := admin.do(http.MethodGet, "/api/admin/stats?range=24h", "")
		var got stats.Result
		if err := json.Unmarshal(res.body, &got); err != nil || res.status != 200 || got.Store != "secret" || got.Stale {
			t.Fatalf("stats: %d %s (%v)", res.status, res.body, err)
		}
		return got.Totals
	}
	one, two := totals(), totals()
	// The sessions in use of one replica reach the other within a second or so.
	for deadline := time.Now().Add(5 * time.Second); one.ActiveSessions != two.ActiveSessions && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		one, two = totals(), totals()
	}
	for _, s := range []stats.Totals{one, two} {
		// Two questions answered, 80 tokens each; the sign-ins of both
		// replicas; the sessions of the two sign-ins still in use.
		if s.Questions != 2 || s.TokensIn != 100 || s.TokensOut != 60 || s.LoginsFailed != 3 || s.LoginsOK != 3 || s.ActiveSessions != 2 {
			t.Fatalf("totals %+v", s)
		}
	}
	if one.Actions != two.Actions || one.Refused != two.Refused {
		t.Fatalf("the replicas answer differently:\n%+v\n%+v", one, two)
	}
}
