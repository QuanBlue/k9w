package alerts

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	nflogpb "github.com/prometheus/alertmanager/nflog/nflogpb"
	"github.com/prometheus/alertmanager/silence/silencepb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/store"
)

// amSaveHookBackend runs afterSave once a write has succeeded.
type amSaveHookBackend struct {
	store.Backend
	afterSave func()
}

func (b amSaveHookBackend) Save(ctx context.Context, s store.Snapshot, d map[string][]byte) error {
	if err := b.Backend.Save(ctx, s, d); err != nil {
		return err
	}
	b.afterSave()
	return nil
}

func TestMutateRawOnAnEmptyStoreAndACancelledRetry(t *testing.T) {
	fs := &faultStore{}
	if err := mutateRaw(t.Context(), fs, "k", false, func([]byte) ([]byte, error) { return []byte("v"), nil }); err != nil || string(fs.get("k")) != "v" {
		t.Fatalf("write to an empty store: %q %v", fs.get("k"), err)
	}
	// Every write conflicts and the caller gives up while waiting to retry.
	fs.reset(nil)
	fs.conflict = true
	ctx, cancel := context.WithCancel(t.Context())
	err := mutateRaw(ctx, fs, "k", false, func([]byte) ([]byte, error) { cancel(); return []byte("v"), nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestMovingTheEngineStateStopsOnStoreErrors(t *testing.T) {
	key := clusterKey(primaryID, keySilences)
	for _, tc := range []struct {
		name  string
		fault func(main, engine *faultStore)
	}{
		{"cannot read the alerts store", func(m, _ *faultStore) { m.failLoad = 1 }},
		{"cannot write the engine store", func(_, a *faultStore) { a.failSave = 1 }},
		{"cannot remove the old key", func(m, _ *faultStore) { m.failSave = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main, engine := &faultStore{}, &faultStore{}
			e := newEnv(t, func(o *Options) { o.Backend, o.AMBackend = main, engine })
			main.reset(map[string][]byte{key: []byte("x")})
			engine.reset(nil)
			tc.fault(main, engine)
			if err := e.s.moveAMState(t.Context()); !errors.Is(err, errStoreDown) {
				t.Fatalf("err = %v", err)
			}
			if string(main.get(key)) != "x" {
				t.Fatalf("the old silences are lost: %q", main.get(key))
			}
		})
	}
	// Migrate goes on, and says the state stayed where it was.
	main, engine := &faultStore{}, &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend, o.AMBackend = main, engine })
	main.reset(map[string][]byte{key: []byte("x")})
	engine.reset(nil)
	engine.failSave = 1
	if _, err := e.s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.logs.String(), "cannot move the engine state") || string(main.get(key)) != "x" {
		t.Fatalf("log: %s", e.logs.String())
	}
}

func TestEnginesFollowTheConfigurationAndAreDropped(t *testing.T) {
	e := newEnv(t, nil)
	c := e.s.amFor(primaryID)
	conf := e.s.amConfigFor(t.Context(), primaryID, DefaultSettings())
	eng := c.engine(conf)
	st := DefaultSettings()
	st.RepeatHours++
	changed := e.s.amConfigFor(t.Context(), primaryID, st)
	if c.engine(changed) != eng || eng.Config() != changed.cfg || c.hash == conf.hash {
		t.Fatal("the engine did not take the new configuration")
	}
	e.s.amFor("prod")
	e.s.dropAllAM()
	if len(e.s.amc) != 0 || c.eng != nil {
		t.Fatalf("engines left: %d", len(e.s.amc))
	}
}

func TestUnreadableNotificationLogStartsEmpty(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	key := clusterKey(primaryID, keyNflog)
	if err := e.s.mutateAM(ctx, key, func([]byte) ([]byte, error) { return []byte("junk"), nil }); err != nil {
		t.Fatal(err)
	}
	c := e.s.amFor(primaryID)
	conf := e.s.amConfigFor(ctx, primaryID, DefaultSettings())
	l, err := c.loadLog(ctx, e.s, primaryID, conf)
	if err != nil || !strings.Contains(e.logs.String(), "notification log cannot be read") {
		t.Fatalf("%v: %s", err, e.logs.String())
	}
	// Saved after every entry is pruned, the key goes away.
	now := e.clock.now()
	if err := l.Set("g", am.Receiver("default", "a"), 1, am.Told{Sent: now}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.saveLog(ctx, e.s, primaryID); err != nil {
		t.Fatal(err)
	}
	l, err = c.loadLog(ctx, e.s, primaryID, conf)
	if err != nil {
		t.Fatal(err)
	}
	c.log = l
	if err := l.Rewrite(keepNoLogEntry); err != nil {
		t.Fatal(err)
	}
	if err := c.saveLog(ctx, e.s, primaryID); err != nil {
		t.Fatal(err)
	}
	if raw, _ := e.s.readAM(ctx, key); len(raw) != 0 {
		t.Fatalf("log left: %q", raw)
	}
}

func TestDroppingChannelsFromTheNotificationLog(t *testing.T) {
	ctx := t.Context()
	key := clusterKey(primaryID, keyNflog)
	now := time.Now()
	snapshot := func(t *testing.T) []byte {
		l, err := am.LoadLog(nil, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		for _, ch := range []string{"a", "b"} {
			if err := l.Set("g", am.Receiver("default", ch), 1, am.Told{Sent: now}, now); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := l.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		drop func(string) bool
		left []string
	}{
		{"every channel", nil, nil, nil},
		{"one channel", nil, func(id string) bool { return id == "a" }, []string{"b"}},
		{"all named channels", nil, func(string) bool { return true }, nil},
		{"none matches", nil, func(string) bool { return false }, []string{"a", "b"}},
		{"unreadable log", []byte("junk"), func(string) bool { return false }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, nil)
			raw := tc.raw
			if raw == nil {
				raw = snapshot(t)
			}
			if err := e.s.mutateAM(ctx, key, func([]byte) ([]byte, error) { return raw, nil }); err != nil {
				t.Fatal(err)
			}
			e.s.dropChannelLog(ctx, primaryID, tc.drop)
			got, err := e.s.readAM(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			l, err := am.LoadLog(got, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			var left []string
			for _, ch := range []string{"a", "b"} {
				if _, ok := l.Get("g", am.Receiver("default", ch), 1); ok {
					left = append(left, ch)
				}
			}
			if strings.Join(left, ",") != strings.Join(tc.left, ",") {
				t.Fatalf("left %v, want %v", left, tc.left)
			}
		})
	}
}

func keepNoLogEntry(*nflogpb.Entry) bool { return false }

// fullSilences is a snapshot with no room for another silence.
func fullSilences(t *testing.T, now time.Time) []byte {
	t.Helper()
	x, err := am.LoadSilences(nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range am.MaxSilences {
		if _, err := x.Add(&silencepb.Silence{
			MatcherSets: []*silencepb.MatcherSet{{Matchers: []*silencepb.Matcher{am.Equal("n", strconv.Itoa(i))}}},
			EndsAt:      timestamppb.New(now.Add(time.Hour)),
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := x.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMuteStoreLimitAndRejectedMatchers(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	err := e.s.muteObjects(ctx, primaryID, []string{"crashloop|web|bad\xff"}, "1h", "root", false)
	if err == nil || errors.Is(err, ErrMuteLimit) {
		t.Fatalf("invalid matcher: %v", err)
	}
	raw := fullSilences(t, e.clock.now())
	if err := e.s.mutateAM(ctx, clusterKey(primaryID, keySilences), func([]byte) ([]byte, error) { return raw, nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.s.muteObjects(ctx, primaryID, []string{"crashloop|web|a"}, "1h", "root", false); !errors.Is(err, ErrMuteLimit) {
		t.Fatalf("full store: %v", err)
	}
	// A mute of before silences cannot move either, and is kept.
	now := e.clock.now()
	obj := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "a"}
	setOpen(t, e, nil, func(rt *runtime) {
		rt.Mutes = map[string]Mute{obj.key(): {AlertObject: obj, By: "root", At: now, Until: now.Add(time.Hour)}}
	})
	if err := e.s.migrateMutes(ctx, primaryID); !errors.Is(err, am.ErrSilenceLimit) {
		t.Fatalf("migrate: %v", err)
	}
	rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rt.Mutes) != 1 {
		t.Fatalf("mutes: %+v", rt.Mutes)
	}
	if err := e.s.Unmute(ctx, "Bad Cluster!", obj); err == nil {
		t.Fatal("unmute in an invalid cluster")
	}
	if err := e.s.MuteOpen(ctx, "Bad Cluster!", obj, "1h", "root"); err == nil {
		t.Fatal("mute in an invalid cluster")
	}
	if err := e.s.Unmute(ctx, primaryID, obj); !errors.Is(err, am.ErrSilenceLimit) {
		t.Fatalf("unmute with a mute that cannot move: %v", err)
	}
}

func TestLegacyMutesMoveOnlyWhatIsMissing(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	now := e.clock.now()
	obj := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "a"}
	mutes := func(m Mute) {
		m.AlertObject = obj
		setOpen(t, e, nil, func(rt *runtime) { rt.Mutes = map[string]Mute{obj.key(): m} })
		if err := e.s.migrateMutes(ctx, primaryID); err != nil {
			t.Fatal(err)
		}
		rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		if len(rt.Mutes) != 0 {
			t.Fatalf("mutes left: %+v", rt.Mutes)
		}
	}
	count := func() int {
		x, err := e.s.loadSilences(ctx, primaryID)
		if err != nil {
			t.Fatal(err)
		}
		all, _ := x.All()
		return len(all)
	}
	mutes(Mute{By: "root", At: now, Until: now.Add(-time.Minute)})
	if count() != 0 {
		t.Fatal("an ended mute became a silence")
	}
	// A time in the future starts now; a second move of it adds nothing.
	mutes(Mute{By: "root", At: now.Add(time.Hour), Until: now.Add(2 * time.Hour)})
	if count() != 1 {
		t.Fatalf("silences: %d", count())
	}
	ms, err := e.s.Mutes(ctx, primaryID)
	if err != nil || len(ms) != 1 || !ms[0].At.Equal(now) {
		t.Fatalf("mutes: %+v %v", ms, err)
	}
	mutes(Mute{By: "root", At: now, Until: now.Add(2 * time.Hour)})
	if count() != 1 {
		t.Fatalf("moved twice: %d", count())
	}
	// Unmuting something that is not muted changes nothing.
	before, _ := e.s.readAM(ctx, clusterKey(primaryID, keySilences))
	if err := e.s.Unmute(ctx, primaryID, AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "other"}); err != nil {
		t.Fatal(err)
	}
	after, _ := e.s.readAM(ctx, clusterKey(primaryID, keySilences))
	if string(before) != string(after) {
		t.Fatal("silences rewritten")
	}
}

func TestLegacyMutesClearedByAnotherReplica(t *testing.T) {
	main := store.NewMemoryBackend()
	engine := &amSaveHookBackend{Backend: store.NewMemoryBackend()}
	e := newEnv(t, func(o *Options) { o.Backend, o.AMBackend = main, engine })
	ctx := t.Context()
	now := e.clock.now()
	obj := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "a"}
	setOpen(t, e, nil, func(rt *runtime) {
		rt.Mutes = map[string]Mute{obj.key(): {AlertObject: obj, By: "root", At: now, Until: now.Add(time.Hour)}}
	})
	var other []byte
	engine.afterSave = func() {
		setOpen(t, e, nil, func(rt *runtime) { rt.Mutes = nil })
		snap, _ := main.Load(ctx)
		other = maps.Clone(snap.Data)[clusterKey(primaryID, keyRuntime)]
	}
	if err := e.s.migrateMutes(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	snap, _ := main.Load(ctx)
	if string(snap.Data[clusterKey(primaryID, keyRuntime)]) != string(other) {
		t.Fatal("the runtime was written again")
	}
}

func TestMuteOfAResourceMatchesItsLabel(t *testing.T) {
	now := time.Now()
	sil := muteSilence("workload|web|api|statefulsets", "root", now, now.Add(time.Hour), false)
	var got []string
	for _, m := range sil.MatcherSets[0].Matchers {
		got = append(got, m.Name+"="+m.Pattern)
	}
	if !strings.Contains(strings.Join(got, ","), "statefulset=api") {
		t.Fatalf("matchers: %v", got)
	}
	if _, _, ok := muteOfSilence(&silencepb.Silence{}); ok {
		t.Fatal("a silence of someone else counts as a mute")
	}
	if o := objectFromKey("junk"); o != (AlertObject{}) {
		t.Fatalf("object: %+v", o)
	}
}

func TestSilenceChangesOnAnEmptyOrUnreadableStore(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	key := clusterKey(primaryID, keySilences)
	if err := e.s.changeSilences(ctx, primaryID, func(*am.Silences) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if raw, _ := e.s.readAM(ctx, key); raw != nil {
		t.Fatalf("an empty set was stored: %q", raw)
	}
	if err := e.s.mutateAM(ctx, key, func([]byte) ([]byte, error) { return []byte("junk"), nil }); err != nil {
		t.Fatal(err)
	}
	if err := e.s.changeSilences(ctx, primaryID, func(*am.Silences) error { t.Fatal("changed"); return nil }); err == nil {
		t.Fatal("unreadable silences accepted")
	}
}
