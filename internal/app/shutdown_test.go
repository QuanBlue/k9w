package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/store"
)

// hangProvider answers, except a question that says "hang": that call runs
// until its turn is cancelled.
type hangProvider struct{ started chan struct{} }

func (p hangProvider) Complete(ctx context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	if n := len(req.Messages); n > 0 && strings.Contains(req.Messages[n-1].Text, "hang") {
		select {
		case p.started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return meteredProvider{}.Complete(ctx, req, onText)
}

// hangBackend is a store whose writes, once hang is set, block until release
// closes, whatever their context says: an API server that does not answer.
type hangBackend struct {
	store.Backend
	hang    *atomic.Bool
	release chan struct{}
}

func (b hangBackend) Save(ctx context.Context, s store.Snapshot, data map[string][]byte) error {
	if b.hang.Load() {
		<-b.release
	}
	return b.Backend.Save(ctx, s, data)
}

// shutdown runs what cmd/k9w does on SIGTERM: drain (bounded by drain), then
// close (bounded by closeIn); it returns how long it took and whether the close
// finished.
func shutdown(a *App, drain, closeIn time.Duration) (time.Duration, bool) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	hs := a.Server.HTTPServer(context.Background())
	go a.Flush()
	_ = a.Server.Shutdown(ctx, hs)
	drained := time.Since(start)
	ok := a.CloseWithin(closeIn)
	a.logger().Info("test: shutdown timing", "drain", drained, "close", time.Since(start)-drained)
	return time.Since(start), ok
}

type shutdownSet struct {
	*replicaSet
	started chan struct{}
	hang    atomic.Bool
	release chan struct{}
	logs    *syncBuffer
}

func newShutdownSet(t *testing.T) *shutdownSet {
	t.Helper()
	s := &shutdownSet{started: make(chan struct{}, 1), release: make(chan struct{}), logs: &syncBuffer{}}
	s.replicaSet = newReplicaSet(t, replicaOptions{
		args: []string{"--feature-ai", "--ai-config=/unused/ai.yaml"},
		deps: func(d *Deps) {
			aiDeps(t, d)
			d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return hangProvider{s.started}, nil }
			d.Logger = slog.New(slog.NewTextHandler(s.logs, nil))
			shards := make([]store.Backend, len(d.ConvBackends))
			for i, b := range d.ConvBackends {
				shards[i] = hangBackend{Backend: b, hang: &s.hang, release: s.release}
			}
			d.ConvBackends = shards
		},
	})
	// Registered after the replicas' Close, so it runs before it.
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { s.hang.Store(false); close(s.release) }) })
	return s
}

// openTurn opens an AI WebSocket on the picked replica and starts a turn that
// runs until it is cancelled; the socket stays open.
func (s *shutdownSet) openTurn(t *testing.T, c *client) *websocket.Conn {
	t.Helper()
	ws := c.mustDial()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	turn, _ := json.Marshal(map[string]any{"kind": "ask", "model": "p/m", "text": "hang on"})
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"t2","ai":`+string(turn)+`}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.started:
	case <-ctx.Done():
		t.Fatal("the turn did not reach the provider")
	}
	return ws
}

// A server with an open AI WebSocket, a running turn and a conversation not
// yet saved (its save is on a timer) shuts down within a few seconds, and
// saves the conversation on the way (the other replica has it).
func TestShutdownWithOpenAssistantIsQuick(t *testing.T) {
	s := newShutdownSet(t)
	c := adminClient(t, s.env)
	s.pick.Store(0)
	conv, _, end := askIn(t, c, "", "", "keep me")
	if end != ai.EndAnswer || conv == "" {
		t.Fatalf("turn: %q %q", conv, end)
	}
	s.openTurn(t, c)

	took, ok := shutdown(s.apps[0], 10*time.Second, 15*time.Second)
	if !ok || took > 3*time.Second {
		t.Fatalf("shutdown took %v (close finished: %v); log:\n%s", took, ok, s.logs.String())
	}
	s.pick.Store(1)
	saved := false
	for _, x := range listConvs(t, c) {
		saved = saved || x.ID == conv
	}
	if !saved {
		t.Fatalf("the conversation was not saved at shutdown: %+v", listConvs(t, c))
	}
}

// A store that does not answer holds no shutdown past its bound: the close is
// given up on, and the step that hung is logged.
func TestShutdownGivesUpOnAStuckStore(t *testing.T) {
	s := newShutdownSet(t)
	c := adminClient(t, s.env)
	s.pick.Store(0)
	if _, _, end := askIn(t, c, "", "", "keep me"); end != ai.EndAnswer {
		t.Fatalf("turn: %q", end)
	}
	s.openTurn(t, c)
	s.hang.Store(true)

	took, ok := shutdown(s.apps[0], 2*time.Second, time.Second)
	if ok || took > 4*time.Second {
		t.Fatalf("shutdown took %v (close finished: %v)", took, ok)
	}
	if l := s.logs.String(); !strings.Contains(l, "a step did not finish in time") || !strings.Contains(l, "step=assistant") {
		t.Fatalf("the stuck step is not logged:\n%s", l)
	}
}
