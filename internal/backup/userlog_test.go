package backup

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

func seedUserLog(t *testing.T, env *Env, tag string) {
	t.Helper()
	put(t, env.Backends[PartUserStats], map[string][]byte{stats.DataKey: []byte(`{"version":1,"tag":"` + tag + `"}`)})
	put(t, env.Backends[eventsPrefix+"3"], map[string][]byte{"u": []byte("sealed-" + tag)})
}

func userLog(t *testing.T, env *Env) (counters, log string) {
	t.Helper()
	return string(load(t, env.Backends[PartUserStats])[stats.DataKey]), string(load(t, env.Backends[eventsPrefix+"3"])["u"])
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
	if c, l := userLog(t, dst); c != `{"version":1,"tag":"a"}` || l != "sealed-a" {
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
	if c, l := userLog(t, dst); c != `{"version":1,"tag":"a"}` || l != "" {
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
	if c, l := userLog(t, src); c != `{"version":1,"tag":"a"}` || l != "sealed-later" {
		t.Fatalf("the same installation: %q %q", c, l)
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
