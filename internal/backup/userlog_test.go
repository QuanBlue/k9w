package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// eventLog opens the event log of env with the keys env has now.
func eventLog(t *testing.T, env *Env) *events.Log {
	t.Helper()
	keys, err := store.LoadOrCreateKeys(context.Background(), env.Backends[PartKeys])
	if err != nil {
		t.Fatal(err)
	}
	shards := make([]store.Backend, store.EventsShards)
	for i := range shards {
		shards[i] = env.Backends[eventsPrefix+strconv.Itoa(i)]
	}
	l := events.New(events.Options{Redact: func(s string) string { return s }})
	if err := l.Open(shards, keys.Conv); err != nil {
		t.Fatal(err)
	}
	return l
}

func seedUserLog(t *testing.T, env *Env, tag string) {
	t.Helper()
	put(t, env.Backends[PartUserStats], map[string][]byte{stats.DataKey: []byte(`{"version":1,"seen":{"` + tag + `":1}}`)})
	l := eventLog(t, env)
	l.Add(events.Event{Time: time.Now(), User: tag, Type: events.TypeAIBlocked, Question: "question of " + tag})
	if err := l.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// userLog returns who the stored counters and the stored questions are of.
func userLog(t *testing.T, env *Env) (counters, log string) {
	t.Helper()
	raw := load(t, env.Backends[PartUserStats])[stats.DataKey]
	if zr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
		if raw, err = io.ReadAll(zr); err != nil {
			t.Fatal(err)
		}
	}
	var d struct {
		Seen map[string]int64 `json:"seen"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	list, _, err := eventLog(t, env).Search(context.Background(), events.Query{})
	if err != nil {
		t.Fatal(err)
	}
	var qs []string
	for _, e := range list {
		qs = append(qs, e.Question)
	}
	slices.Sort(qs)
	return strings.Join(slices.Sorted(maps.Keys(d.Seen)), ","), strings.Join(qs, ",")
}

func TestUserStatsAlwaysAndEventsWithConversations(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	seedUserLog(t, src, "a")

	file, _ := export(t, src, ExportOptions{Conversations: true})
	dst := clusterEnv("b")
	seed(t, dst, "b")
	seedUserLog(t, dst, "b")
	if _, err := Restore(ctx, open(t, file), dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	if c, l := userLog(t, dst); c != "a" || l != "question of a" {
		t.Fatalf("with conversations: %q %q", c, l)
	}

	file, _ = export(t, src, ExportOptions{})
	b := open(t, file)
	for name := range b.Parts {
		if isEvents(name) {
			t.Fatalf("%s in a backup without conversations", name)
		}
	}
	actions := func(env *Env) (out []string) {
		t.Helper()
		pv, err := MakePreview(ctx, b, env, PreviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pv.Parts {
			if isEvents(p.Name) && !slices.Contains(out, p.Action) {
				out = append(out, p.Action)
			}
		}
		return out
	}
	// Another installation: the log cannot be read with the new keys.
	dst = clusterEnv("b")
	seed(t, dst, "b")
	seedUserLog(t, dst, "b")
	if got := actions(dst); !slices.Equal(got, []string{"clear"}) {
		t.Fatalf("another installation: %v", got)
	}
	if _, err := Restore(ctx, b, dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	if c, l := userLog(t, dst); c != "a" || l != "" {
		t.Fatalf("another installation: %q %q", c, l)
	}
	// The same keys: what was recorded since stays.
	seedUserLog(t, src, "later")
	if got := actions(src); !slices.Equal(got, []string{"skip"}) {
		t.Fatalf("the same installation: %v", got)
	}
	if _, err := Restore(ctx, b, src, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	if c, l := userLog(t, src); c != "a" || l != "question of a,question of later" {
		t.Fatalf("the same installation: %q %q", c, l)
	}
}

// A backup of a k9w before the event log, conversations included.
func TestRestoreOfAnOlderBackupKeepsTheUserLog(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	seedUserLog(t, src, "a")
	file, _ := export(t, src, ExportOptions{Conversations: true})
	b := open(t, file)
	maps.DeleteFunc(b.Parts, func(n string, _ map[string][]byte) bool { return n == PartUserStats || isEvents(n) })
	if _, err := Restore(ctx, b, src, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	if c, l := userLog(t, src); c != "a" || l != "question of a" {
		t.Fatalf("%q %q", c, l)
	}
}

// refusing answers as the API server does for a Secret the Role does not name.
type refusing struct{ err error }

func (r refusing) Load(context.Context) (store.Snapshot, error) { return store.Snapshot{}, r.err }
func (r refusing) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return r.err
}

// A new image with the chart of an older release: the backup still works.
func TestBackupWithoutTheNewSecrets(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	src.Backends[PartUserStats] = refusing{store.ErrForbidden}
	for i := range store.EventsSecretNames() {
		src.Backends[eventsPrefix+string(rune('0'+i))] = refusing{store.ErrForbidden}
	}
	file, _ := export(t, src, ExportOptions{Conversations: true})
	b := open(t, file)
	if _, ok := b.Parts[PartUserStats]; ok {
		t.Fatal("a part that cannot be read is in the backup")
	}
	if _, err := Restore(ctx, b, src, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	src.Backends[PartStats] = refusing{store.ErrForbidden}
	if _, err := Collect(ctx, src, ExportOptions{}); !errors.Is(err, store.ErrForbidden) {
		t.Fatalf("a refused part of every chart: %v", err)
	}
}

func TestUserLogChecks(t *testing.T) {
	src := clusterEnv("a")
	seed(t, src, "a")
	for raw, want := range map[string]error{`{"version":2}`: ErrNewer, `not json`: nil, "\x1f\x8bbroken": nil} {
		put(t, src.Backends[PartUserStats], map[string][]byte{stats.DataKey: []byte(raw)})
		if _, err := Collect(context.Background(), src, ExportOptions{}); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%q: %v", raw, err)
		}
	}
	put(t, src.Backends[PartUserStats], nil)
	put(t, src.Backends[eventsPrefix+"0"], map[string][]byte{"u": {}})
	if _, err := Collect(context.Background(), src, ExportOptions{Conversations: true}); !errors.Is(err, store.ErrIntegrity) {
		t.Errorf("an empty value: %v", err)
	}
	if _, err := check(&Bundle{Manifest: Manifest{Mode: ModeLocal}, Parts: map[string]map[string][]byte{eventsPrefix + "0": {}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("events in a backup made without them: %v", err)
	}
}
