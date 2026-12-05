package settings

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/integrity"
)

func TestBackupCheckCoverage(t *testing.T) {
	key := []byte(strings.Repeat("k", integrity.KeySize))

	if _, err := Check([]byte("{bad"), key, false); err == nil {
		t.Error("invalid json accepted")
	}
	if _, err := Check([]byte(`{"version":999}`), key, false); !errors.Is(err, ErrNewer) {
		t.Errorf("newer version: %v", err)
	}
	if _, err := Check([]byte(`{"version":1,"unknown":true}`), key, false); err == nil {
		t.Error("unknown field accepted")
	}
	// Nil Values and Pending.Previous initialized; invalid pending deadline rejected.
	if _, err := Check([]byte(`{"version":1,"pending":{"keys":["read-only"]}}`), nil, false); err == nil {
		t.Error("pending without deadline accepted")
	}
	// Unsigned file with nil key succeeds.
	vals, err := Check([]byte(`{"version":1}`), nil, false)
	if err != nil || len(vals) != 0 {
		t.Fatalf("unsigned nil key: %v %v", vals, err)
	}
	// Signed file with nil key rejected.
	if _, err := Check([]byte(`{"version":1,"mac":"abc"}`), nil, false); !errors.Is(err, ErrIntegrity) {
		t.Errorf("signed with nil key: %v", err)
	}
	// Signed file with wrong MAC rejected.
	if _, err := Check([]byte(`{"version":1,"values":{"read-only":"true"},"mac":"wrong"}`), key, false); !errors.Is(err, ErrIntegrity) {
		t.Errorf("wrong mac: %v", err)
	}
}

func TestSettingsCoverage(t *testing.T) {
	// InGroup and Value edge cases.
	if g := InGroup(GroupBackup); len(g) == 0 {
		t.Fatal("expected keys in GroupBackup")
	}
	cfg := &config.Config{
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	}
	if Value(cfg, "external-url") != "" {
		t.Errorf("nil ExternalURL: %q", Value(cfg, "external-url"))
	}
	if got := Value(cfg, "trusted-proxies"); got != "10.0.0.0/8" {
		t.Errorf("trusted-proxies = %q", got)
	}
	if got := Value(cfg, "no-such-key"); got != "" {
		t.Errorf("unknown key = %q", got)
	}

	// Validate invalid pending.previous and ValidValue > MaxValueLen.
	f := &File{
		Version: Version,
		Values:  map[string]string{},
		Pending: &Pending{
			Previous: map[string]string{"bad key!": "v"},
			Deadline: time.Now().Add(time.Minute),
		},
	}
	if err := f.Validate(); err == nil {
		t.Error("invalid pending.previous accepted")
	}
	if ValidValue(strings.Repeat("a", MaxValueLen+1)) {
		t.Error("oversized value accepted")
	}

	// loadFile: path is directory (read error), nil Values, Pending with nil Previous.
	dir := t.TempDir()
	if _, _, err := loadFile(dir); err == nil {
		t.Error("expected error reading directory")
	}
	p := filepath.Join(dir, "settings.json")
	dl := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	_ = os.WriteFile(p, []byte(`{"version":1,"pending":{"deadline":"`+dl+`","keys":["read-only"]}}`), 0o600)
	lf, existed, err := loadFile(p)
	if err != nil || !existed || lf.Values == nil || lf.Pending == nil || lf.Pending.Previous == nil {
		t.Fatalf("loadFile nil maps: %+v existed=%v err=%v", lf, existed, err)
	}

	// Save / Store lock error on missing parent directory.
	missing := filepath.Join(dir, "no-such-dir", "settings.json")
	if err := Save(missing, &File{Version: Version, Values: map[string]string{"read-only": "true"}}); err == nil {
		t.Error("expected Save lock error")
	}
	ms := NewStore(missing)
	if _, err := ms.Update(func(*File) error { return nil }); err == nil {
		t.Error("expected Update lock error")
	}
	if _, err := ms.UpdateIf("absent", func(*File) error { return nil }); err == nil {
		t.Error("expected UpdateIf lock error")
	}
	if err := ms.Quarantine(); err == nil {
		t.Error("expected Quarantine lock error")
	}
	if err := ms.QuarantineIf("absent"); err == nil {
		t.Error("expected QuarantineIf lock error")
	}

	// save: os.Remove error on non-empty dir, bad integrity key, CreateTemp error, os.Rename error.
	nonEmptyDir := filepath.Join(dir, "nonempty")
	_ = os.Mkdir(nonEmptyDir, 0o700)
	_ = os.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("x"), 0o600)
	if err := save(nonEmptyDir, &File{Version: Version}, nil); err == nil {
		t.Error("expected os.Remove error on non-empty dir")
	}
	if err := save(filepath.Join(dir, "badkey.json"), &File{Version: Version, Values: map[string]string{"read-only": "true"}}, []byte("short")); err == nil {
		t.Error("expected integrity.Sign error on short key")
	}
	if err := save(missing, &File{Version: Version, Values: map[string]string{"read-only": "true"}}, nil); err == nil {
		t.Error("expected CreateTemp error in missing dir")
	}
	if err := save(nonEmptyDir, &File{Version: Version, Values: map[string]string{"read-only": "true"}}, nil); err == nil {
		t.Error("expected Rename error over non-empty dir")
	}

	// Store.load: migration save failure (unsigned file + short key triggers ErrMissing then Sign failure).
	migPath := filepath.Join(dir, "mig.json")
	_ = os.WriteFile(migPath, []byte(`{"version":1,"values":{"read-only":"true"}}`), 0o600)
	migStore := NewStore(migPath)
	migStore.SetIntegrity([]byte("short"), true)
	if _, err := migStore.Load(); err == nil {
		t.Error("expected migration save error")
	}

	// Store.dropRetired: rewrite failure when directory is read-only.
	roDir := filepath.Join(dir, "ro")
	_ = os.Mkdir(roDir, 0o700)
	roFile := filepath.Join(roDir, "settings.json")
	_ = os.WriteFile(roFile, []byte(`{"version":1,"values":{"require-2fa":"true"}}`), 0o600)
	_ = os.Chmod(roDir, 0o500)
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
	roStore := NewStore(roFile)
	if _, err := roStore.Load(); err != nil {
		t.Fatalf("Load retired in ro dir: %v", err)
	}

	// Store.token: absent and unreadable (directory).
	absStore := NewStore(filepath.Join(dir, "absent.json"))
	if _, tok, err := absStore.Snapshot(); err != nil || tok != "absent" {
		t.Fatalf("absent snapshot: tok=%q err=%v", tok, err)
	}
	dirStore := NewStore(nonEmptyDir)
	if _, tok, err := dirStore.Snapshot(); err == nil || tok != "unreadable" {
		t.Fatalf("dir snapshot: tok=%q err=%v", tok, err)
	}

	// Store.Update and UpdateIf: load error, fn error, save error.
	badJSON := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badJSON, []byte("{bad"), 0o600)
	badStore := NewStore(badJSON)
	if _, err := badStore.Update(func(*File) error { return nil }); err == nil {
		t.Error("expected Update load error")
	}
	_, badTok, _ := badStore.Snapshot()
	if _, err := badStore.UpdateIf(badTok, func(*File) error { return nil }); err == nil {
		t.Error("expected UpdateIf load error")
	}

	okPath := filepath.Join(dir, "ok.json")
	okStore := NewStore(okPath)
	_, tok, _ := okStore.Snapshot()
	if _, err := okStore.UpdateIf(tok, func(*File) error { return errors.New("abort") }); err == nil {
		t.Error("expected UpdateIf fn error")
	}
	okStore.SetIntegrity([]byte("short"), false)
	if _, err := okStore.Update(func(f *File) error { f.Values["read-only"] = "true"; return nil }); err == nil {
		t.Error("expected Update save error")
	}
	if _, err := okStore.UpdateIf(tok, func(f *File) error { f.Values["read-only"] = "true"; return nil }); err == nil {
		t.Error("expected UpdateIf save error")
	}
}
