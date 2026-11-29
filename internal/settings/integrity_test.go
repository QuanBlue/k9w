package settings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testKey = []byte(strings.Repeat("s", 32))

func TestSignedSettings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	st := NewStore(p)
	st.SetIntegrity(testKey, false)
	if _, err := st.Update(func(f *File) error {
		f.Values["groups"] = "k9w:viewer,ops"
		f.Pending = &Pending{Previous: map[string]string{}, Deadline: time.Now().Add(time.Minute), Keys: []string{"groups"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), `"mac"`) {
		t.Fatalf("not signed: %s", raw)
	}
	f, err := st.Load()
	if err != nil || f.Values["groups"] != "k9w:viewer,ops" || f.MAC != "" {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := st.Confirm(); err != nil {
		t.Fatal(err)
	}

	// Tampering with a value (or the stored groups) is detected.
	var events []bool
	st.OnIntegrity = func(m bool) { events = append(events, m) }
	tampered := strings.Replace(string(mustRead(t, p)), "k9w:viewer,ops", "k9w:admin", 1)
	if err := os.WriteFile(p, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("tampered file: %v", err)
	}
	if len(events) != 1 || events[0] {
		t.Fatalf("events %v", events)
	}
	// A file signed with another key fails too.
	other := NewStore(p)
	other.SetIntegrity([]byte(strings.Repeat("o", 32)), false)
	if _, err := other.Load(); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("foreign MAC: %v", err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUnsignedSettingsMigrateOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(p, &File{Version: Version, Values: map[string]string{"read-only": "false"}}); err != nil {
		t.Fatal(err)
	}
	st := NewStore(p)
	var events []bool
	st.OnIntegrity = func(m bool) { events = append(events, m) }
	st.SetIntegrity(testKey, true)
	f, err := st.Load()
	if err != nil || f.Values["read-only"] != "false" {
		t.Fatalf("%+v %v", f, err)
	}
	if len(events) != 1 || !events[0] {
		t.Fatalf("events %v", events)
	}
	if !strings.Contains(string(mustRead(t, p)), `"mac"`) {
		t.Fatal("the migrated file was not signed")
	}
	// The grace is over: an unsigned file now is a violation.
	if err := Save(p, &File{Version: Version, Values: map[string]string{"read-only": "false", "feature-exec": "true"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("unsigned file after migration: %v", err)
	}
}

func TestMissingSettingsFileEndsTheGrace(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	st := NewStore(p)
	st.SetIntegrity(testKey, true)
	if f, err := st.Load(); err != nil || len(f.Values) != 0 {
		t.Fatalf("%+v %v", f, err)
	}
	if err := Save(p, &File{Version: Version, Values: map[string]string{"read-only": "false"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("file planted after the first read: %v", err)
	}
}

// A stored require-2fa (TOTP is mandatory now) is dropped with a warning, in
// a signed file as well as an unsigned one, and never fails the load.
func TestRetiredKeyIsDropped(t *testing.T) {
	f := &File{Version: Version, Values: map[string]string{"require-2fa": "false", "groups": "k9w:viewer,ops"},
		Pending: &Pending{Previous: map[string]string{"require-2fa": "true"}, Deadline: time.Now().Add(time.Minute), Keys: []string{"require-2fa", "groups"}}}

	p := filepath.Join(t.TempDir(), "settings.json")
	if err := save(p, f, testKey); err != nil {
		t.Fatal(err)
	}
	st := NewStore(p)
	st.SetIntegrity(testKey, false)
	got, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Values["require-2fa"]; ok || got.Values["groups"] != "k9w:viewer,ops" || len(got.Pending.Previous) != 0 || strings.Join(got.Pending.Keys, ",") != "groups" {
		t.Fatalf("not dropped: %+v %+v", got, got.Pending)
	}
	if raw := mustRead(t, p); strings.Contains(string(raw), "require-2fa") {
		t.Fatalf("file still has the key: %s", raw)
	}
	if _, err := st.Load(); err != nil {
		t.Fatalf("rewritten file: %v", err)
	}
	if args := got.Overlay(); strings.Contains(strings.Join(args, " "), "require-2fa") {
		t.Fatalf("overlay %v", args)
	}

	p2 := filepath.Join(t.TempDir(), "settings.json")
	if err := save(p2, f, nil); err != nil {
		t.Fatal(err)
	}
	got, err = Load(p2)
	if err != nil || len(got.Values) != 1 {
		t.Fatalf("unsigned: %+v %v", got, err)
	}
	if _, ok := Lookup("require-2fa"); ok {
		t.Fatal("require-2fa is still an editable setting")
	}
}
