package stats

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// faulty answers reads and writes with what the test says.
type faulty struct {
	store.Backend
	load, save error
	noData     bool
	stuck      chan struct{}
}

func (f *faulty) Load(ctx context.Context) (store.Snapshot, error) {
	if f.stuck != nil {
		<-f.stuck
	}
	if f.load != nil {
		return store.Snapshot{}, f.load
	}
	s, err := f.Backend.Load(ctx)
	if f.noData {
		s.Data = nil
	}
	return s, err
}

func (f *faulty) Save(ctx context.Context, s store.Snapshot, d map[string][]byte) error {
	if f.save != nil {
		return f.save
	}
	return f.Backend.Save(ctx, s, d)
}

func TestCommitOfTheCountersPerUser(t *testing.T) {
	c := NewShared(store.NewMemoryBackend(), nil, nil)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		b    faulty
		ctx  context.Context
		want error
	}{
		{"cannot read", faulty{load: errDown}, context.Background(), errDown},
		{"cannot write", faulty{save: errDown}, context.Background(), errDown},
		{"always a conflict", faulty{save: store.ErrConflict}, context.Background(), store.ErrConflict},
		{"given up while waiting", faulty{save: store.ErrConflict}, cancelled, context.Canceled},
		{"empty store", faulty{noData: true}, context.Background(), nil},
	} {
		tc.b.Backend = store.NewMemoryBackend()
		p := &perUser{b: &tc.b}
		d, err := c.commitUsers(tc.ctx, p, &userBatch{seq: 1})
		if !errors.Is(err, tc.want) || (d != nil) != (tc.want == nil) {
			t.Errorf("%s: %v %v", tc.name, d, err)
		}
	}
}

func TestDamagedCountersPerUserDocument(t *testing.T) {
	if _, err := UsersForSecret([]byte("junk")); err == nil || errors.Is(err, store.ErrNewerSchema) {
		t.Error(err)
	}
	for _, doc := range []string{"nope", `{"version":1,"hours":5}`} {
		if _, err := decodeUsers(gzipped(t, doc)); err == nil {
			t.Error("no error for", doc)
		}
	}
	c := NewShared(store.NewMemoryBackend(), nil, nil)
	p := &perUser{b: store.NewMemoryBackend(), limit: 1}
	b := &userBatch{seq: 1, seen: map[string]int64{"alice": 1}}
	if _, err := c.commitUsers(context.Background(), p, b); err == nil || !strings.Contains(err.Error(), "do not fit") {
		t.Error(err)
	}
}

func TestReadsThatAreGivenUpAreStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		c := NewShared(&faulty{Backend: store.NewMemoryBackend(), stuck: release}, nil, nil)
		c.TrackUsers(store.NewMemoryBackend(), KindSecret)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if !c.refresh(ctx) {
			t.Error("totals: not stale")
		}
		// Another read holds the counters per user.
		c.per.reading <- struct{}{}
		if !c.refreshUsers(ctx) {
			t.Error("per user: not stale")
		}
		close(release)

		// The one that held it brought them up to date.
		got := make(chan bool)
		go func() { got <- c.refreshUsers(context.Background()) }()
		synctest.Wait()
		c.mu.Lock()
		c.per.base, c.per.baseAt = &userDocument{}, c.now()
		c.mu.Unlock()
		<-c.per.reading
		if <-got {
			t.Error("stale after a fresh read")
		}
	})
}

func TestTimeZoneNamesWithControlCharacters(t *testing.T) {
	if _, err := ParseLocation("Asia/\x01"); err == nil {
		t.Fatal("accepted")
	}
}

func TestSecurityLinesAreBoundedBySubject(t *testing.T) {
	c := NewShared(store.NewMemoryBackend(), (&clock{time.Unix(1e9, 0)}).now, nil)
	c.TrackUsers(store.NewMemoryBackend(), KindSecret)
	c.Security(SecFeature, "alice", "")
	if got := c.userLocked("alice").Refused["feature_disabled"]; got != 1 {
		t.Error("feature refusal", got)
	}
	for i := range maxSecSubjects {
		if !c.secLineLocked(SecCSRF, strconv.Itoa(i), "") {
			t.Fatal("refused early", i)
		}
	}
	if c.secLineLocked(SecCSRF, "one too many", "") {
		t.Error("not bounded")
	}
	var none *Collector
	none.SetSecurityLog(nil)
}

func TestLoopWritesEveryInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &flaky{Backend: store.NewMemoryBackend()}
		c := NewShared(b, nil, slog.New(slog.DiscardHandler))
		c.Start(nil)
		synctest.Wait()
		ask(c, "alice")
		time.Sleep(FlushEvery)
		synctest.Wait()
		if count(stored(t, b)) != 1 {
			t.Error("not written")
		}
		c.Close()
	})
}

func TestViewIncludesWhatIsStillToBeWritten(t *testing.T) {
	b := &flaky{Backend: store.NewMemoryBackend()}
	c := NewShared(b, nil, nil)
	c.TrackUsers(b, KindSecret)
	ask(c, "alice")
	b.set(true, 0)
	if c.Flush() == nil || c.per.pending == nil {
		t.Fatal("nothing pending")
	}
	b.set(false, 0)
	r, err := c.Users(t.Context(), "24h", time.UTC, nil)
	if err != nil || len(r.Users) != 1 || r.Users[0].Questions != 1 {
		t.Fatalf("%+v %v", r.Users, err)
	}
}

func TestMarksFromBeforeTheCountersPerUser(t *testing.T) {
	totals := store.NewMemoryBackend()
	before := NewShared(totals, nil, nil)
	for range 200 {
		before.Security(SecForbidden, "alice", "")
	}
	ask(before, "alice")
	flush(t, before)
	c := NewShared(totals, nil, nil)
	c.TrackUsers(store.NewMemoryBackend(), KindSecret)
	r, err := c.Users(t.Context(), "24h", time.UTC, nil)
	if err != nil || len(r.Users) != 1 || len(r.Users[0].Flags) != 1 || r.Users[0].Flags[0] != "flagged" {
		t.Fatalf("%+v %v", r.Users, err)
	}
}

func TestDestructiveMarkFromTheAuditLogCountsAsSecurity(t *testing.T) {
	now := time.Now()
	c := ByUserFromEntries([]audit.Entry{{
		Time: now.Format(time.RFC3339Nano), User: "alice",
		Action: audit.SuspectedAttack.String(), Detail: "signal=" + SignalDestructive,
	}}, now)
	r, err := c.Users(t.Context(), "24h", time.UTC, nil)
	if err != nil || len(r.Users) != 1 || r.Users[0].Security != 1 {
		t.Fatalf("%+v %v", r.Users, err)
	}
}

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write([]byte(s))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
