package stats

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

type stubBackend struct {
	loadFn func(context.Context) (store.Snapshot, error)
	saveFn func(context.Context, store.Snapshot, map[string][]byte) error
}

func (s *stubBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if s.loadFn != nil {
		return s.loadFn(ctx)
	}
	return store.Snapshot{}, nil
}

func (s *stubBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if s.saveFn != nil {
		return s.saveFn(ctx, base, data)
	}
	return nil
}

func TestBackupForSecretAndCheck(t *testing.T) {
	raw, err := ForSecret([]byte(`{"version":1}`))
	if err != nil || len(raw) == 0 {
		t.Fatalf("ForSecret valid: len=%d err=%v", len(raw), err)
	}
	if err := Check(raw); err != nil {
		t.Fatalf("Check valid: %v", err)
	}
	if _, err := ForSecret([]byte(`{"version":999}`)); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("ForSecret newer: got %v, want ErrNewerSchema", err)
	}
	if err := Check([]byte(`{invalid`)); err == nil {
		t.Fatal("Check invalid: expected error")
	}
}

func TestCentralCollectorEdgeCases(t *testing.T) {
	// WrapBackend on nil and non-nil
	var nilC *Collector
	nilC.WrapBackend(func(b store.Backend) store.Backend { return b })
	nilC.Start(nil)
	if added, err := nilC.Import(context.Background(), "/nonexistent"); added || err != nil {
		t.Fatalf("nil Import = (%v, %v)", added, err)
	}

	var wrapped bool
	c := open(store.NewMemoryBackend(), KindMemory, 0, nil, slog.New(slog.DiscardHandler))
	c.WrapBackend(func(b store.Backend) store.Backend {
		wrapped = true
		return b
	})
	if !wrapped {
		t.Fatal("WrapBackend did not invoke wrap")
	}

	// change: CASBackoff cancelled context on retry
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	cCancel := open(&stubBackend{
		loadFn: func(context.Context) (store.Snapshot, error) {
			return store.Snapshot{Data: nil}, nil // also covers snap.Data == nil
		},
		saveFn: func(context.Context, store.Snapshot, map[string][]byte) error {
			if calls.Add(1) == 1 {
				cancel()
			}
			return store.ErrConflict
		},
	}, KindMemory, 0, nil, slog.New(slog.DiscardHandler))
	if _, err := cCancel.change(ctx, func(*document) bool { return true }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// change: encode error when limit is impossibly small
	cTiny := open(&stubBackend{
		loadFn: func(context.Context) (store.Snapshot, error) { return store.Snapshot{}, nil },
	}, KindSecret, 1, nil, slog.New(slog.DiscardHandler))
	if _, err := cTiny.change(context.Background(), func(*document) bool { return true }); err == nil {
		t.Fatal("expected encode limit error")
	}

	// change: exhausted CASAttempts -> ErrConflict
	cConflict := open(&stubBackend{
		loadFn: func(context.Context) (store.Snapshot, error) { return store.Snapshot{}, nil },
		saveFn: func(context.Context, store.Snapshot, map[string][]byte) error { return store.ErrConflict },
	}, KindMemory, 0, nil, slog.New(slog.DiscardHandler))
	if _, err := cConflict.change(context.Background(), func(*document) bool { return true }); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// Import errors: ReadFile non-NotExist (directory), decode error, change error, Rename warning
	dir := t.TempDir()
	if _, err := c.Import(context.Background(), dir); err == nil {
		t.Fatal("expected Import ReadFile error on directory")
	}
	badJSON := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badJSON, []byte("{bad"), 0o600)
	if _, err := c.Import(context.Background(), badJSON); err == nil {
		t.Fatal("expected Import decode error")
	}
	goodJSON := filepath.Join(dir, "good.json")
	_ = os.WriteFile(goodJSON, []byte(`{"version":1}`), 0o600)
	cFail := open(&stubBackend{
		loadFn: func(context.Context) (store.Snapshot, error) { return store.Snapshot{}, errors.New("load fail") },
	}, KindMemory, 0, nil, slog.New(slog.DiscardHandler))
	if _, err := cFail.Import(context.Background(), goodJSON); err == nil {
		t.Fatal("expected Import change error")
	}
	// Rename warning when <path>.imported is a non-empty directory
	if err := os.MkdirAll(filepath.Join(goodJSON+".imported", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	added, err := c.Import(context.Background(), goodJSON)
	if err != nil || !added {
		t.Fatalf("Import with rename warning: added=%v err=%v", added, err)
	}

	// shrink Applied > 1
	d := &document{
		Version: fileVersion,
		Applied: map[string]applied{"a": {Seq: 1}, "b": {Seq: 2}},
	}
	if !d.shrink() || d.Applied != nil {
		t.Fatalf("shrink Applied failed: %+v", d.Applied)
	}

	// decode edge cases: corrupt gzip body, too large, unknown version, bad document schema
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	_, _ = zw.Write([]byte("hello world"))
	_ = zw.Close()
	// Truncate gzip bytes after header so gzip.NewReader succeeds but io.ReadAll fails.
	gzBytes := gzBuf.Bytes()
	if _, err := decode(gzBytes[:len(gzBytes)-4]); err == nil {
		t.Fatal("expected corrupt gzip ReadAll error")
	}
	if _, err := decode(bytes.Repeat([]byte(" "), maxDecoded+1)); err == nil {
		t.Fatal("expected maxDecoded error")
	}
	if _, err := decode([]byte(`{"version":0}`)); err == nil || !strings.Contains(err.Error(), "unknown version") {
		t.Fatalf("expected unknown version error, got %v", err)
	}
	if _, err := decode([]byte(`{"version":1,"hours":"not-an-array"}`)); err == nil {
		t.Fatal("expected document unmarshal error")
	}
}

func TestFileBackendEdgeCases(t *testing.T) {
	dir := t.TempDir()
	// Make stats.json a directory so read() returns EISDIR.
	statDir := filepath.Join(dir, FileName)
	if err := os.Mkdir(statDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fb := newFileBackend(dir)
	if _, err := fb.Load(context.Background()); err == nil {
		t.Fatal("expected Load error when stats.json is a directory")
	}
	if err := fb.Save(context.Background(), store.Snapshot{}, map[string][]byte{dataKey: []byte("{}")}); err == nil {
		t.Fatal("expected Save error when stats.json is a directory")
	}

	// Save conflict
	dir2 := t.TempDir()
	fb2 := newFileBackend(dir2)
	if err := fb2.Save(context.Background(), store.Snapshot{Version: "stale"}, map[string][]byte{dataKey: []byte("{}")}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// writeAtomic CreateTemp error (missing dir) and Rename error (target is non-empty dir)
	if err := writeAtomic(filepath.Join(dir, "missing", "stats.json"), []byte("{}")); err == nil {
		t.Fatal("expected CreateTemp error")
	}
	if err := os.MkdirAll(filepath.Join(statDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(statDir, []byte("{}")); err == nil {
		t.Fatal("expected Rename error over non-empty dir")
	}
}

func TestQueryAndStatsHelpers(t *testing.T) {
	if !ParseRange("24h") || ParseRange("invalid") {
		t.Fatal("ParseRange unexpected result")
	}
	if got := quantile([]int{1}, 2.0); got != durBounds[len(durBounds)-1] {
		t.Fatalf("quantile fallback = %d", got)
	}

	// rows tie-breaker on Questions when tokens match
	rs := rows(map[string]*Row{
		"a": {Name: "a", TokensIn: 10, Questions: 1},
		"b": {Name: "b", TokensIn: 10, Questions: 5},
	}, 10)
	if len(rs) != 2 || rs[0].Name != "b" {
		t.Fatalf("rows tie-break = %+v", rs)
	}

	// clean: multi-byte UTF-8 boundary truncation + control-only -> "-"
	s := strings.Repeat("a", MaxName-1) + "é"
	if got := clean(s); len(got) != MaxName-1 {
		t.Fatalf("clean utf8 = %q (len=%d)", got, len(got))
	}
	if got := clean("\x00\x01\x7f"); got != "-" {
		t.Fatalf("clean control = %q, want -", got)
	}

	// Bucket.pair when >= MaxPairs and (Other, m) already exists
	b := &Bucket{}
	for i := range MaxPairs {
		b.Pairs = append(b.Pairs, Pair{U: "u" + string(rune('0'+i%10)) + strings.Repeat("x", i/10), M: "m"})
	}
	p1 := b.pair("new1", "m")
	p2 := b.pair("new2", "m")
	if p1 != p2 || p1.U != Other || p1.M != "m" {
		t.Fatalf("expected existing (other, m) pair, got %+v vs %+v", p1, p2)
	}

	// durIndex overflow
	if got := durIndex(durBounds[len(durBounds)-1] + 1000); got != nDur-1 {
		t.Fatalf("durIndex overflow = %d, want %d", got, nDur-1)
	}

	// Refuse + Start twice + failing Flush in Start & Close
	var flushes atomic.Int32
	c := open(&stubBackend{
		loadFn: func(context.Context) (store.Snapshot, error) {
			flushes.Add(1)
			return store.Snapshot{}, errors.New("store down")
		},
	}, KindFile, 0, nil, slog.New(slog.DiscardHandler))
	c.Refuse("ann", "forbidden")
	c.Start(func() int { return 3 })
	c.Start(nil) // second Start is a no-op
	// Close stops loop and logs warning on final Flush failure
	if err := c.Close(); err == nil {
		t.Fatal("expected Close error when Flush fails")
	}
	if flushes.Load() == 0 {
		t.Fatal("expected at least one flush attempt")
	}
}
