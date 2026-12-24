package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

func edgeRuntimeBase() *config.Config {
	return &config.Config{
		Features: config.Features{Exec: true}, Debug: config.DefaultDebug(),
		SessionIdle: 30 * time.Minute, SessionMax: 8 * time.Hour, ExecIdleTimeout: 15 * time.Minute,
		StateReadTimeout: config.DefaultStateReadTimeout, StateUnreadableAfter: config.DefaultStateUnreadableAfter,
	}
}

// Values stored by another version are ignored one by one, with a warning, and
// the deployment's values stay.
func TestStoredRuntimeSettingsThatDoNotParseAreIgnoredWithAWarning(t *testing.T) {
	b := store.NewMemoryBackend()
	ctx := context.Background()
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	doc := `{"version":1,"values":{"debug-images":"NOT AN IMAGE","debug-node-role":"root","debug-pod-ttl":"soon","terminal-file-max-bytes":"-1","state-read-timeout":"1h","state-unreadable-after":"1s"}}`
	if err := b.Save(ctx, snap, map[string][]byte{settingsSecretDataKey: []byte(doc)}); err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	base := edgeRuntimeBase()
	rs := mustRuntimeSettings(t, b, base, nil, false, false, slog.New(slog.NewTextHandler(&logged, nil)))
	got := rs.Effective()
	if got.Debug.NodeRole != base.Debug.NodeRole || got.Debug.PodTTL != base.Debug.PodTTL || got.TerminalFileMaxBytes != base.TerminalFileMaxBytes ||
		got.StateReadTimeout != base.StateReadTimeout || got.StateUnreadableAfter != base.StateUnreadableAfter {
		t.Fatalf("effective %+v", got)
	}
	if o := rs.Overrides(); len(o) != 0 {
		t.Fatalf("overrides %v", o)
	}
	warns := strings.Join(rs.Warnings(), "\n")
	for _, want := range []string{"--debug-images", "--debug-node-role", "--debug-pod-ttl", "state timeout overrides conflict"} {
		if !strings.Contains(warns, want) {
			t.Errorf("no warning about %s:\n%s", want, warns)
		}
	}
	if len(rs.Warnings()) != 5 || !strings.Contains(logged.String(), "ignoring invalid stored state timeouts") {
		t.Errorf("%d warnings; log %s", len(rs.Warnings()), logged.String())
	}
}

func TestDebugNodeRoleIsSetLive(t *testing.T) {
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), edgeRuntimeBase(), nil, false, false, nil)
	ctx := context.Background()
	bad := "root"
	if _, err := rs.Update(ctx, map[string]*string{"debug-node-role": &bad}); err == nil || !strings.Contains(err.Error(), "--debug-node-role must be one of") {
		t.Fatalf("%v", err)
	}
	role := config.DebugNodeRoles[len(config.DebugNodeRoles)-1]
	if role == rs.Debug().NodeRole {
		role = config.DebugNodeRoles[0]
	}
	padded := " " + role + " "
	if _, err := rs.Update(ctx, map[string]*string{"debug-node-role": &padded}); err != nil {
		t.Fatal(err)
	}
	if rs.Debug().NodeRole != role || rs.Overrides()["debug-node-role"] != role {
		t.Fatalf("role %q, overrides %v", rs.Debug().NodeRole, rs.Overrides())
	}
	if rs.deploymentSet("no-such-setting") {
		t.Fatal("an unknown setting is set by the deployment")
	}
}

func TestNodeDebugSwitchChangeIsAnnounced(t *testing.T) {
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), edgeRuntimeBase(), nil, false, false, nil)
	var seen []bool
	rs.SetOnDebug(func(_, now config.Debug) { seen = append(seen, now.NodeEnabled) })
	cfg := rs.Effective()
	cfg.Debug.NodeEnabled = !cfg.Debug.NodeEnabled
	rs.applyLiveSideEffects(cfg, nil, nil)
	rs.applyLiveSideEffects(cfg, nil, nil)
	if len(seen) != 1 || seen[0] != cfg.Debug.NodeEnabled {
		t.Fatalf("announced %v", seen)
	}
}

const edgeRetiredDoc = `{"version":1,"values":{"debug-node-enabled":"true","read-only":"true"}}`

// edgeRetired is a runtime settings whose stored document holds a retired key.
func edgeRetired(t *testing.T, log *strings.Builder) (*runtimeSettings, *cov6Store) {
	t.Helper()
	b := newCov6Store()
	edgeSetDoc(t, b, edgeRetiredDoc)
	return mustRuntimeSettings(t, b, edgeRuntimeBase(), nil, false, false, slog.New(slog.NewTextHandler(log, nil))), b
}

func edgeSetDoc(t *testing.T, b store.Backend, doc string) {
	t.Helper()
	ctx := context.Background()
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, snap, map[string][]byte{settingsSecretDataKey: []byte(doc)}); err != nil {
		t.Fatal(err)
	}
}

func edgeDoc(t *testing.T, b *cov6Store) string {
	t.Helper()
	b.set(nil, nil)
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return string(snap.Data[settingsSecretDataKey])
}

func TestDroppingRetiredSettingsLeavesTheStoreWhenItCannot(t *testing.T) {
	ctx := context.Background()
	var none *runtimeSettings
	none.DropRetired(ctx)
	if none.LegacyDebug().HasNodeSettings() {
		t.Fatal("legacy settings without settings")
	}

	var log strings.Builder
	rs, b := edgeRetired(t, &log)
	b.set(errors.New("away"), nil)
	rs.DropRetired(ctx)
	if got := edgeDoc(t, b); got != edgeRetiredDoc {
		t.Fatalf("after a failed read: %s", got)
	}
	b.set(nil, errors.New("read-only file system"))
	rs.DropRetired(ctx)
	if got := edgeDoc(t, b); got != edgeRetiredDoc || !strings.Contains(log.String(), "cannot clean retired keys") {
		t.Fatalf("after a failed write: %s\n%s", got, log.String())
	}
	// Another writer every time: it gives up after a few tries.
	b.set(nil, store.ErrConflict)
	rs.DropRetired(ctx)
	if got := edgeDoc(t, b); got != edgeRetiredDoc {
		t.Fatalf("after conflicts: %s", got)
	}
	edgeSetDoc(t, b, "{not json")
	rs.DropRetired(ctx)
	if got := edgeDoc(t, b); got != "{not json" {
		t.Fatalf("a document that does not parse was replaced: %s", got)
	}

	// Another replica dropped them meanwhile: nothing is written, then or later.
	const clean = `{"version":1,"values":{"read-only":"true"}}`
	edgeSetDoc(t, b, clean)
	rs.DropRetired(ctx)
	edgeSetDoc(t, b, edgeRetiredDoc)
	rs.DropRetired(ctx)
	if got := edgeDoc(t, b); got != edgeRetiredDoc {
		t.Fatalf("wrote again: %s", got)
	}

	// And when it can, only the retired key goes.
	rs, b = edgeRetired(t, &log)
	rs.DropRetired(ctx)
	if got := edgeDoc(t, b); got != clean {
		t.Fatalf("dropped: %s", got)
	}
}
