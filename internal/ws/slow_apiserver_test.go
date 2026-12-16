package ws

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"k8s.io/client-go/rest"
)

// TestSlowWSSubscriptionIsolationAndRecovery proves against a real hanging fake
// apiserver that:
//   - a hung subscription (even when discovery /api and /apis also hang!) never
//     head-of-line blocks another subscription's snapshot, watch diffs, or WS
//     pings on the same socket or another socket;
//   - the hung subscription emits a per-subscription stale frame with code 504
//     and reason "apiserver_timeout" (keeping the subscription alive, no err);
//   - the hung subscription keeps retrying in the background with backoff and
//     automatically sends cols + rows as soon as the apiserver recovers.
func TestSlowWSSubscriptionIsolationAndRecovery(t *testing.T) {
	release := make(chan struct{})
	var podsUnblocked atomic.Bool
	cmWatchPush := make(chan string, 4)

	const podTable = `{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{"resourceVersion":"10"},` +
		`"columnDefinitions":[{"name":"Name","type":"string","priority":0}],` +
		`"rows":[{"cells":["recovered-pod"],"object":{"metadata":{"uid":"p1","namespace":"default","name":"recovered-pod","resourceVersion":"10"}}}]}`
	const cmTable = `{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{"resourceVersion":"20"},` +
		`"columnDefinitions":[{"name":"Name","type":"string","priority":0}],` +
		`"rows":[{"cells":["fast-cm"],"object":{"metadata":{"uid":"c1","namespace":"default","name":"fast-cm","resourceVersion":"20"}}}]}`

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/default/pods":
			if !podsUnblocked.Load() {
				select {
				case <-release:
				case <-r.Context().Done():
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("watch") == "1" {
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
				return
			}
			_, _ = io.WriteString(w, podTable)
			return

		case "/api/v1/namespaces/default/configmaps":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("watch") == "1" {
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				for {
					select {
					case ev := <-cmWatchPush:
						_, _ = io.WriteString(w, ev+"\n")
						if fl, ok := w.(http.Flusher); ok {
							fl.Flush()
						}
					case <-release:
						return
					case <-r.Context().Done():
						return
					}
				}
			}
			_, _ = io.WriteString(w, cmTable)
			return

		default:
			// /api and /apis hang: proves Subscribe never blocks the WS read loop on discovery.
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(func() {
		close(release)
		api.Close()
	})

	f := kube.NewDevFactoryForConfig(&rest.Config{Host: api.URL})
	hub := NewHub(ClientSource(f), HubOptions{
		Linger:      50 * time.Millisecond,
		Tick:        20 * time.Millisecond,
		RetryBase:   40 * time.Millisecond,
		ListTimeout: 200 * time.Millisecond,
		SlowList:    100 * time.Millisecond,
		MaxRetries:  0, // production default: keep retrying with backoff
	})
	t.Cleanup(hub.Close)

	url, _ := limitServer(t, hub, func(h *Handler) {
		h.Dev = true
		h.Identify = func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil }
	})

	c, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })

	// Send the hanging subscription FIRST (with ns="default" while discovery hangs),
	// immediately followed by the healthy subscription on the SAME socket.
	start := time.Now()
	write(t, c, `{"op":"sub","id":"hung","gvr":"v1/pods","ns":"default"}`)
	write(t, c, `{"op":"sub","id":"fast","gvr":"v1/configmaps","ns":"default"}`)

	// Collect frames asynchronously so we can assert ordering and deadlines cleanly.
	frames := make(chan frame, 64)
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, data, err := c.Read(ctx)
			cancel()
			if err != nil {
				close(frames)
				return
			}
			var fr frame
			if err := json.Unmarshal(data, &fr); err == nil {
				frames <- fr
			}
		}
	}()

	var gotFastRows, gotHungStale bool
	deadline := time.After(2 * time.Second)
	for !(gotFastRows && gotHungStale) {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatal("websocket closed unexpectedly while pods subscription hung")
			}
			switch {
			case fr.ID == "fast" && fr.T == "rows":
				if time.Since(start) >= time.Second {
					t.Fatalf("fast subscription delayed by hung subscription: %v", time.Since(start))
				}
				if len(fr.Rows) != 1 || fr.Rows[0].Name != "fast-cm" {
					t.Fatalf("unexpected fast rows: %+v", fr.Rows)
				}
				gotFastRows = true
			case fr.ID == "hung" && fr.T == "stale":
				if fr.Code != http.StatusGatewayTimeout || fr.Reason != ReasonAPIServerTimeout {
					t.Fatalf("hung stale frame = %+v, want code=504 reason=%s", fr, ReasonAPIServerTimeout)
				}
				gotHungStale = true
			case fr.ID == "hung" && fr.T == "err":
				t.Fatalf("hung subscription must keep retrying, not terminate with err: %+v", fr)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for fast rows (%v) and hung stale (%v)", gotFastRows, gotHungStale)
		}
	}

	// While "hung" is still retrying in the background, WS Ping and a live diff
	// on "fast" must both complete quickly (< 500ms).
	pctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	if err := c.Ping(pctx); err != nil {
		cancel()
		t.Fatalf("WS ping blocked while subscription hung: %v", err)
	}
	cancel()

	cmWatchPush <- `{"type":"ADDED","object":{"kind":"Table","apiVersion":"meta.k8s.io/v1","rows":[{"cells":["cm-2"],"object":{"metadata":{"uid":"c2","namespace":"default","name":"cm-2","resourceVersion":"21"}}}]}}`
	diffDeadline := time.After(time.Second)
	for {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatal("websocket closed before fast diff arrived")
			}
			if fr.ID == "hung" && fr.T == "err" {
				t.Fatalf("hung subscription terminated unexpectedly: %+v", fr)
			}
			if fr.ID == "fast" && fr.T == "diff" && len(fr.Add) == 1 && fr.Add[0].Name == "cm-2" {
				goto recovered
			}
		case <-diffDeadline:
			t.Fatal("fast watch diff delayed while hung subscription retried")
		}
	}

recovered:
	// Unblock pods: the background retry must recover and deliver cols + rows.
	podsUnblocked.Store(true)
	recDeadline := time.After(3 * time.Second)
	var gotRecoveredCols, gotRecoveredRows bool
	for !(gotRecoveredCols && gotRecoveredRows) {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatal("websocket closed before hung subscription recovered")
			}
			if fr.ID == "hung" {
				switch fr.T {
				case "err":
					t.Fatalf("hung subscription terminated with err instead of recovering: %+v", fr)
				case "cols":
					gotRecoveredCols = true
				case "rows":
					if len(fr.Rows) != 1 || fr.Rows[0].Name != "recovered-pod" {
						t.Fatalf("unexpected recovered rows: %+v", fr.Rows)
					}
					gotRecoveredRows = true
				}
			}
		case <-recDeadline:
			t.Fatalf("hung subscription did not recover after apiserver unblocked (cols=%v rows=%v)", gotRecoveredCols, gotRecoveredRows)
		}
	}
}

// TestWSUnreachableStaleAndRecover proves that when the apiserver is
// unreachable (connection refused), a subscription emits stale 503
// apiserver_unavailable and keeps retrying in the background until it recovers.
func TestWSUnreachableStaleAndRecover(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "p1", "Running")})
	src.setListErr(io.ErrUnexpectedEOF)
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{
		Linger:     50 * time.Millisecond,
		Tick:       20 * time.Millisecond,
		RetryBase:  20 * time.Millisecond,
		MaxRetries: 0, // production default: never give up on retryable outage
	})
	defer h.Close()

	s, r := newSub(t, "u")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	f := r.next(t)
	if f.T != "stale" || f.Code != http.StatusServiceUnavailable || f.Reason != ReasonAPIServerUnavailable {
		t.Fatalf("got %+v, want stale 503 %s", f, ReasonAPIServerUnavailable)
	}
	// Let it retry more than the old MaxRetries=5 cap to prove it never gives up.
	for deadline := time.Now().Add(2 * time.Second); src.listCount() < 7; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("subscription stopped retrying: only %d lists", src.listCount())
		}
	}
	// Recover and confirm snapshot arrives.
	src.setListErr(nil)
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("after recovery got %+v, want cols", f)
	}
	if f := r.next(t); f.T != "rows" || len(f.Rows) != 1 || f.Rows[0].Name != "p1" {
		t.Fatalf("after recovery got %+v, want rows with p1", f)
	}
}
