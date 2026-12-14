package settings

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
)

var base = []string{"--kubeconfig=/kc", "--users-file=/tmp/u/users.json", "--external-url=http://127.0.0.1:8080"}

func load(t *testing.T, env map[string]string, args ...string) *config.Config {
	t.Helper()
	c, err := config.Load(args, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDefaultsMatchConfig(t *testing.T) {
	c := load(t, nil, base...)
	skip := map[string]bool{"kubeconfig": true, "external-url": true}
	for _, k := range Keys {
		if c.Usage[k.Name] == "" {
			t.Errorf("%s: no usage text from config", k.Name)
		}
		if got := Value(c, k.Name); got != k.Default && !skip[k.Name] {
			t.Errorf("%s: Default %q, config gives %q", k.Name, k.Default, got)
		}
		if k.Confirm != (k.Group == GroupNetwork && k.Name != "log-level" && k.Name != "timezone") {
			t.Errorf("%s: confirm %v", k.Name, k.Confirm)
		}
	}
}

// Every option of a setting with a fixed set is accepted by config.Load, the default is one of
// them, and a value outside the set is refused: the dropdown offers exactly what is valid.
func TestOptionsAreTheValidValues(t *testing.T) {
	n := 0
	for _, k := range Keys {
		if k.Kind == KindBool && len(k.Options) > 0 {
			t.Errorf("%s: a bool is a switch, not a dropdown", k.Name)
		}
		if len(k.Options) == 0 {
			continue
		}
		n++
		if !slices.Contains(k.Options, k.Default) {
			t.Errorf("%s: default %q is not an option", k.Name, k.Default)
		}
		for _, o := range k.Options {
			c := load(t, nil, append(slices.Clone(base), "--"+k.Name+"="+o)...)
			if got := Value(c, k.Name); got != o {
				t.Errorf("%s=%s: config gives %q", k.Name, o, got)
			}
		}
		if _, err := config.Load(append(slices.Clone(base), "--"+k.Name+"=loud"), func(string) string { return "" }, io.Discard); err == nil {
			t.Errorf("%s: a value outside the options is accepted", k.Name)
		}
	}
	if n != 2 || !slices.Equal(LogLevels, []string{"debug", "info", "warn", "error"}) || !slices.Equal(config.DebugNodeRoles, []string{"admin", "cluster-admin", "super-admin"}) {
		t.Errorf("settings with options: %d (want log-level and debug-node-role)", n)
	}
}

func TestOverlayPrecedence(t *testing.T) {
	env := map[string]string{"K9W_SESSION_IDLE_TIMEOUT": "10m", "K9W_READ_ONLY": "false", "K9W_GROUPS": "k9w:super-admin"}
	c := load(t, env, base...)
	if c.SessionIdle != 10*time.Minute || c.Features.ReadOnly {
		t.Fatalf("env not applied: %+v", c)
	}
	if c.Sources["session-idle-timeout"] != "env" || c.Sources["listen"] != "default" || c.Sources["external-url"] != "flag" {
		t.Fatalf("sources %v", c.Sources)
	}

	// A flag beats the environment; the overlay beats both.
	c = load(t, env, append(base, "--session-idle-timeout=20m")...)
	if c.SessionIdle != 20*time.Minute || c.Sources["session-idle-timeout"] != "flag" {
		t.Fatalf("flag: %v %v", c.SessionIdle, c.Sources)
	}
	f := &File{Version: Version, Values: map[string]string{"session-idle-timeout": "45m", "read-only": "true", "groups": "k9w:super-admin,ops"}}
	args := append(append([]string{}, base...), "--session-idle-timeout=20m")
	args = append(args, f.Overlay()...)
	c = load(t, env, args...)
	if c.SessionIdle != 45*time.Minute || !c.Features.ReadOnly || strings.Join(c.Groups, ",") != "k9w:super-admin,ops" {
		t.Fatalf("overlay: %v %v %v", c.SessionIdle, c.Features.ReadOnly, c.Groups)
	}
	if got := Value(c, "session-idle-timeout"); got != "45m0s" {
		t.Fatalf("value %q", got)
	}
	// The overlay is in key order and a value is one argument.
	f = &File{Version: Version, Values: map[string]string{"log-level": "debug", "read-only": "false", "context": "a b"}}
	if got := strings.Join(f.Overlay(), "|"); got != "--read-only=false|--context=a b|--log-level=debug" {
		t.Fatalf("%q", got)
	}
}

func TestSaveLoad(t *testing.T) {
	dir := t.TempDir()
	path := Path(filepath.Join(dir, "users.json"))
	if path != filepath.Join(dir, "settings.json") {
		t.Fatal(path)
	}
	f, err := Load(path)
	if err != nil || len(f.Values) != 0 || f.Pending != nil {
		t.Fatalf("missing file: %+v %v", f, err)
	}
	dl := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f.Values["listen"] = "127.0.0.1:9000"
	f.Pending = &Pending{Previous: map[string]string{}, Deadline: dl, Keys: []string{"listen"}}
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	// The file and its lock file (LockPath), no temporary file left behind.
	if ents, _ := os.ReadDir(dir); len(ents) > 2 || slices.ContainsFunc(ents, func(e os.DirEntry) bool { return strings.HasSuffix(e.Name(), ".tmp") }) {
		t.Fatalf("leftover files: %v", ents)
	}
	g, err := Load(path)
	if err != nil || g.Values["listen"] != "127.0.0.1:9000" || !g.Pending.Deadline.Equal(dl) || g.Pending.Keys[0] != "listen" {
		t.Fatalf("%+v %v", g, err)
	}
	// Saving an invalid file leaves the old one.
	g.Values["Users File"] = "/etc/passwd"
	if err := Save(path, g); err == nil {
		t.Fatal("saved a name that is no setting name")
	}
	if h, err := Load(path); err != nil || len(h.Values) != 1 {
		t.Fatalf("%+v %v", h, err)
	}
	// An empty file is removed.
	if err := Save(path, &File{Version: Version}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("not removed: %v", err)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, body := range map[string]string{
		"bad key name":  `{"version":1,"values":{"--users-file":"x"}}`,
		"unknown field": `{"version":1,"values":{},"extra":1}`,
		"version":       `{"version":2,"values":{}}`,
		"not a string":  `{"version":1,"values":{"read-only":false}}`,
		"trailing":      `{"version":1,"values":{}} {}`,
		"garbage":       `nope`,
		"no deadline":   `{"version":1,"values":{},"pending":{"previous":{},"keys":["listen"]}}`,
		"control char":  `{"version":1,"values":{"context":"a\u0000b"}}`,
	} {
		p := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPendingAndConfirm(t *testing.T) {
	now := time.Now()
	var nilP *Pending
	if nilP.Expired(now) {
		t.Fatal("nil pending expired")
	}
	p := &Pending{Deadline: now.Add(time.Minute)}
	if p.Expired(now) || !p.Expired(now.Add(time.Minute)) {
		t.Fatal("deadline")
	}

	st := NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if _, err := st.Confirm(now); !errors.Is(err, ErrNothingPending) {
		t.Fatalf("%v", err)
	}
	if _, err := st.Update(func(f *File) error {
		f.Values["listen"] = "127.0.0.1:1"
		f.Pending = &Pending{Previous: map[string]string{}, Deadline: now.Add(time.Minute), Keys: []string{"listen"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// After the deadline a confirmation is refused and the pending change stays,
	// for the supervisor to roll back.
	if _, err := st.Confirm(now.Add(time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatalf("confirm at the deadline: %v", err)
	}
	if f, _ := st.Load(); f.Pending == nil {
		t.Fatal("an expired confirm cleared the pending change")
	}
	keys, err := st.Confirm(now)
	if err != nil || len(keys) != 1 {
		t.Fatalf("%v %v", keys, err)
	}
	f, _ := st.Load()
	if f.Pending != nil || f.Values["listen"] != "127.0.0.1:1" {
		t.Fatalf("%+v", f)
	}
	// An update that fails writes nothing.
	if _, err := st.Update(func(f *File) error { f.Values["listen"] = "x"; return errors.New("no") }); err == nil {
		t.Fatal("no error")
	}
	if f, _ := st.Load(); f.Values["listen"] != "127.0.0.1:1" {
		t.Fatalf("%+v", f)
	}
	// Quarantine keeps the file aside.
	if err := st.Quarantine(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path() + ".failed"); err != nil {
		t.Fatal(err)
	}
	if err := st.Quarantine(); err != nil {
		t.Fatalf("second quarantine: %v", err)
	}
}

// UpdateIf and QuarantineIf write only while the file is the one the token
// names.
func TestStoreWritesOnlyIfTheFileIsUnchanged(t *testing.T) {
	st := NewStore(filepath.Join(t.TempDir(), FileName))
	if _, err := st.Update(func(f *File) error { f.Values["read-only"] = "false"; return nil }); err != nil {
		t.Fatal(err)
	}
	_, token, err := st.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	// Unchanged: the write goes through, and the token no longer fits.
	if _, err := st.UpdateIf(token, func(f *File) error { f.Values["read-only"] = "true"; return nil }); err != nil {
		t.Fatal(err)
	}
	// Someone else wrote in between.
	_, err = st.UpdateIf(token, func(f *File) error { f.Values["feature-exec"] = "true"; return nil })
	if !errors.Is(err, ErrChanged) {
		t.Fatalf("UpdateIf on a changed file: %v", err)
	}
	if err := st.QuarantineIf(token); !errors.Is(err, ErrChanged) {
		t.Fatalf("QuarantineIf on a changed file: %v", err)
	}
	f, err := st.Load()
	if err != nil || f.Values["read-only"] != "true" || len(f.Values) != 1 {
		t.Fatalf("file %+v, err %v", f, err)
	}
	_, token, _ = st.Snapshot()
	if err := st.QuarantineIf(token); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path() + ".failed"); err != nil {
		t.Fatal(err)
	}
}

// A downgrade (r2life-1): a key a newer version added stays in the file and is
// never applied, and the other settings keep working.
func TestUnknownKeysAreKeptAndNotApplied(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	path := filepath.Join(t.TempDir(), "settings.json")
	st := NewStore(path)
	st.SetIntegrity(key, false)
	if _, err := st.Update(func(f *File) error {
		f.Values["session-idle-timeout"] = "2h0m0s"
		f.Values["users-file"] = "/etc/passwd"
		f.Values["feature-from-the-future"] = "true"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Overlay(); !slices.Equal(got, []string{"--session-idle-timeout=2h0m0s"}) {
		t.Fatalf("overlay %q", got)
	}
	if got := f.Unknown(); !slices.Equal(got, []string{"feature-from-the-future", "users-file"}) {
		t.Fatalf("unknown %q", got)
	}
	// A later write (the console) does not lose them.
	if _, err := st.Update(func(f *File) error { f.Values["read-only"] = "false"; return nil }); err != nil {
		t.Fatal(err)
	}
	if f, err = st.Load(); err != nil || f.Values["feature-from-the-future"] != "true" || len(f.Values) != 4 {
		t.Fatalf("%+v %v", f, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(raw, key, false); err != nil {
		t.Fatalf("a backup with an unknown key is refused: %v", err)
	}
}

func TestDebugImagesMigrationAndLimits(t *testing.T) {
	// Legacy comma-separated debug-images migrates to canonical JSON on read,
	// both in Load and in a signed Store.Load (without breaking HMAC verification).
	key := []byte("0123456789abcdef0123456789abcdef")
	path := filepath.Join(t.TempDir(), FileName)
	st := NewStore(path)
	st.SetIntegrity(key, false)
	if _, err := st.Update(func(f *File) error {
		f.Values["debug-images"] = "busybox:1.36, alpine:3.21"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantJSON := `[{"image":"busybox:1.36","description":""},{"image":"alpine:3.21","description":""}]`
	f, err := st.Load()
	if err != nil {
		t.Fatalf("signed Store.Load failed on legacy comma value: %v", err)
	}
	if f.Values["debug-images"] != wantJSON {
		t.Fatalf("migrated Store.Load = %q, want %q", f.Values["debug-images"], wantJSON)
	}
	f2, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if f2.Values["debug-images"] != wantJSON {
		t.Fatalf("migrated Load = %q, want %q", f2.Values["debug-images"], wantJSON)
	}

	// ValidValueFor allows up to MaxJSONListLen for KindJSONList while keeping scalar keys at MaxValueLen.
	longJSON := strings.Repeat("a", MaxValueLen+100)
	if ValidValueFor("listen", longJSON) {
		t.Fatal("scalar key accepted > MaxValueLen")
	}
	if !ValidValueFor("debug-images", longJSON) {
		t.Fatal("debug-images rejected value between MaxValueLen and MaxJSONListLen")
	}
	if ValidValueFor("debug-images", strings.Repeat("a", MaxJSONListLen+1)) {
		t.Fatal("debug-images accepted > MaxJSONListLen")
	}
}

func TestRetiredNodeDebugKeysCapturedBeforeDrop(t *testing.T) {
	for _, k := range []string{"debug-node-enabled", "debug-node-namespace"} {
		if _, ok := Lookup(k); ok {
			t.Fatalf("%q should be retired and not in Keys", k)
		}
		if !isRetired(k) {
			t.Fatalf("%q should be in Retired", k)
		}
	}

	path := filepath.Join(t.TempDir(), FileName)
	raw := `{"version":1,"values":{"feature-debug":"true","debug-node-enabled":"true","debug-node-namespace":"ops"}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st := NewStore(path)
	f, err := st.Load()
	if err != nil {
		t.Fatalf("Store.Load: %v", err)
	}
	if _, ok := f.Values["debug-node-enabled"]; ok {
		t.Fatal("debug-node-enabled should be dropped on load")
	}
	if _, ok := f.Values["debug-node-namespace"]; ok {
		t.Fatal("debug-node-namespace should be dropped on load")
	}
	if f.Values["feature-debug"] != "true" {
		t.Fatalf("feature-debug = %q, want true", f.Values["feature-debug"])
	}
	leg := st.LegacyDebug()
	if !leg.HasNodeSettings() || leg.FeatureDebug == nil || !*leg.FeatureDebug || leg.NodeEnabled == nil || !*leg.NodeEnabled || leg.NodeNamespace != "ops" {
		t.Fatalf("LegacyDebug = %+v", leg)
	}
}
