package ai

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4AIAHook is a store whose Load and Save can be replaced by a test.
type c4AIAHook struct {
	store.Backend
	load func(context.Context) (store.Snapshot, error)
	save func(context.Context, store.Snapshot, map[string][]byte) error
}

func (h *c4AIAHook) Load(ctx context.Context) (store.Snapshot, error) {
	if h.load != nil {
		return h.load(ctx)
	}
	return h.Backend.Load(ctx)
}

func (h *c4AIAHook) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if h.save != nil {
		return h.save(ctx, base, data)
	}
	return h.Backend.Save(ctx, base, data)
}

// c4AIALog is a slog handler target that tests can read while goroutines write.
type c4AIALog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *c4AIALog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *c4AIALog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

var c4AIANow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func c4AIALedger(b store.Backend) *ledger {
	return newLedger(b, UsageSecret, func() time.Time { return c4AIANow }, slog.New(slog.DiscardHandler))
}

func TestC4AIA_CountsRequestsAndPrune(t *testing.T) {
	var c counts
	c.addRequests("k") // nothing to add: no map is made
	if c.Reqs != nil {
		t.Fatalf("empty add made %v", c.Reqs)
	}
	at := make([]int64, maxReqTimes+5)
	for i := range at {
		at[i] = int64(i + 1)
	}
	c.addRequests("k", at...)
	if got := c.Reqs["k"]; len(got) != maxReqTimes || got[0] != 6 {
		t.Fatalf("the oldest times are dropped: len %d first %d", len(got), got[0])
	}

	// pruneAll forgets refusals older than the block window and keeps the rest.
	d := &usageDoc{Blocks: map[string][]int64{
		"old": {c4AIANow.Add(-blockWindow - time.Minute).UnixMilli()},
		"new": {c4AIANow.Add(-time.Minute).UnixMilli()},
	}}
	d.pruneAll(c4AIANow)
	if _, ok := d.Blocks["old"]; ok || len(d.Blocks["new"]) != 1 {
		t.Fatalf("blocks after prune: %v", d.Blocks)
	}
}

func TestC4AIA_AddTokensIgnoresNonPositive(t *testing.T) {
	l := c4AIALedger(store.NewMemoryBackend())
	l.addTokens("s\x00a", c4AIANow, 0, 100)
	l.addTokens("s\x00a", c4AIANow, -5, 100)
	if got := l.tokensToday("s\x00a", c4AIANow); got != 0 {
		t.Fatalf("tokens %d", got)
	}
	if len(l.kick) != 0 {
		t.Fatal("a kick for nothing")
	}
}

func TestC4AIA_LoopWarnsWhenTheStoreFailsAndCloseSaysLost(t *testing.T) {
	st := &c4AIAHook{Backend: store.NewMemoryBackend(), load: func(context.Context) (store.Snapshot, error) {
		return store.Snapshot{}, errStoreDown
	}}
	var lg c4AIALog
	l := newLedger(st, UsageSecret, func() time.Time { return c4AIANow }, slog.New(slog.NewTextHandler(&lg, nil)))
	l.start()
	// More than a tenth of the limit wakes the loop, whose write fails.
	l.addTokens("s\x00a", c4AIANow, 50, 100)
	eventually(t, "no warning from the loop", func() bool {
		return strings.Contains(lg.String(), "cannot write the usage counters")
	})
	// The batch is not written yet but is still counted.
	if got := l.tokensToday("s\x00a", c4AIANow); got != 50 {
		t.Fatalf("pending tokens %d", got)
	}
	l.close()
	if !strings.Contains(lg.String(), "could not be written and are lost") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AIA_RowsAreCappedAndSinceFollowsTheStore(t *testing.T) {
	l := c4AIALedger(store.NewMemoryBackend())
	for i := range maxUsageRows + 7 {
		l.addRequest(fmt.Sprintf("s\x00u%03d", i), c4AIANow)
	}
	rows := l.rows(c4AIANow)
	if len(rows) != maxUsageRows || rows[0].User != "u000" {
		t.Fatalf("rows %d first %+v", len(rows), rows[0])
	}
	if !l.since().Equal(c4AIANow) {
		t.Fatalf("since before a write: %v", l.since())
	}
	if err := l.flush(); err != nil {
		t.Fatal(err)
	}
	// The document carries when counting started (unix seconds).
	if got := l.since(); got.Unix() != c4AIANow.Unix() {
		t.Fatalf("since %v", got)
	}
}

func TestC4AIA_FlushWithoutAStoreIsANoop(t *testing.T) {
	l := c4AIALedger(nil)
	if err := l.flush(); err != nil {
		t.Fatal(err)
	}
	l.start() // no loop without a store
	l.close()
}

func TestC4AIA_DeferredRefusalsAreBounded(t *testing.T) {
	l := c4AIALedger(store.NewMemoryBackend())
	for i := range maxDeferredBlocks + 20 {
		l.deferBlock(fmt.Sprintf("u%d", i), c4AIANow)
	}
	if len(l.deferred) != maxDeferredBlocks || l.deferred[0].user != "u20" {
		t.Fatalf("deferred %d, first %q", len(l.deferred), l.deferred[0].user)
	}
}

func TestC4AIA_FailedFlushOfRefusalsKeepsThemBounded(t *testing.T) {
	var l *ledger
	st := &c4AIAHook{Backend: store.NewMemoryBackend()}
	l = c4AIALedger(st)
	for i := range maxDeferredBlocks {
		l.deferBlock(fmt.Sprintf("u%d", i), c4AIANow)
	}
	st.load = func(context.Context) (store.Snapshot, error) {
		// More refusals arrive while the write is on its way and failing.
		for i := range 5 {
			l.deferBlock(fmt.Sprintf("late%d", i), c4AIANow)
		}
		return store.Snapshot{}, errStoreDown
	}
	l.writing.Lock()
	err := l.flushBlocks(t.Context())
	l.writing.Unlock()
	if !errors.Is(err, errStoreDown) {
		t.Fatalf("err %v", err)
	}
	if len(l.deferred) != maxDeferredBlocks || l.deferred[0].user != "u5" || l.deferred[len(l.deferred)-1].user != "late4" {
		t.Fatalf("deferred %d first %q last %q", len(l.deferred), l.deferred[0].user, l.deferred[len(l.deferred)-1].user)
	}
}

func TestC4AIA_ChangeGivesUpAfterConflicts(t *testing.T) {
	st := &c4AIAHook{Backend: store.NewMemoryBackend(), save: func(context.Context, store.Snapshot, map[string][]byte) error {
		return store.ErrConflict
	}}
	l := c4AIALedger(st)
	l.writing.Lock()
	defer l.writing.Unlock()
	err := l.change(t.Context(), func(*usageDoc) bool { return true })
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("err %v", err)
	}
}

func TestC4AIA_ChangeStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	st := &c4AIAHook{Backend: store.NewMemoryBackend(), save: func(context.Context, store.Snapshot, map[string][]byte) error {
		cancel() // the first write conflicts and the caller gives up
		return store.ErrConflict
	}}
	l := c4AIALedger(st)
	l.writing.Lock()
	defer l.writing.Unlock()
	if err := l.change(ctx, func(*usageDoc) bool { return true }); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

func TestC4AIA_ChangeRefusesANewerDocumentAndWritesToAnEmptyStore(t *testing.T) {
	newer, err := encodeUsage(&usageDoc{Version: usageVersion + 1})
	if err != nil {
		t.Fatal(err)
	}
	st := &c4AIAHook{Backend: store.NewMemoryBackend(), load: func(context.Context) (store.Snapshot, error) {
		return store.Snapshot{Data: map[string][]byte{usageDataKey: newer}}, nil
	}}
	l := c4AIALedger(st)
	l.addRequest("s\x00a", c4AIANow)
	if err := l.flush(); !errors.Is(err, errNewerUsage) {
		t.Fatalf("flush against a newer document: %v", err)
	}
	if _, err := l.block(t.Context(), "alice", c4AIANow); !errors.Is(err, errNewerUsage) {
		t.Fatalf("block against a newer document: %v", err)
	}

	// A store that returns no map at all is written with a new one.
	var saved map[string][]byte
	st = &c4AIAHook{Backend: store.NewMemoryBackend(),
		load: func(context.Context) (store.Snapshot, error) { return store.Snapshot{}, nil },
		save: func(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
			saved = data
			return nil
		}}
	l = c4AIALedger(st)
	l.addRequest("s\x00a", c4AIANow)
	if err := l.flush(); err != nil {
		t.Fatal(err)
	}
	d, err := decodeUsage(saved[usageDataKey])
	if err != nil || len(d.Reqs["s\x00a"]) != 1 {
		t.Fatalf("saved %+v %v", d, err)
	}
}

func c4AIAGzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestC4AIA_DecodeUsageRefusesDamagedDocuments(t *testing.T) {
	good := c4AIAGzip(t, []byte(`{"version":1}`))
	cases := map[string]struct {
		raw  []byte
		want string
	}{
		"not gzip":        {[]byte("plain"), "EOF"},
		"truncated gzip":  {good[:len(good)-6], "EOF"},
		"too large":       {c4AIAGzip(t, bytes.Repeat([]byte{' '}, maxUsageDecoded+1)), "too large"},
		"not json":        {c4AIAGzip(t, []byte("{")), "unexpected end"},
		"unknown version": {c4AIAGzip(t, []byte(`{"version":0}`)), "unknown version"},
	}
	for name, tc := range cases {
		_, err := decodeUsage(tc.raw)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", name, err, tc.want)
		}
	}
	if _, err := decodeUsage(c4AIAGzip(t, []byte(`{"version":2}`))); !errors.Is(err, errNewerUsage) {
		t.Fatalf("newer: %v", err)
	}
}
