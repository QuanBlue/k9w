package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

func TestReferenceValuesCoverage(t *testing.T) {
	if b, err := ReferenceValues(nil); err != nil || b != nil {
		t.Fatalf("ReferenceValues(nil) = %q %v", b, err)
	}
	ext, _ := url.Parse("https://k9w.example.com/app")
	cfg := &config.Config{
		Mode:                config.Mode("cluster"),
		ExternalURL:         ext,
		Replicas:            2,
		TOTPIssuer:          "k9w",
		SessionIdle:         30 * time.Minute,
		SessionMax:          12 * time.Hour,
		Groups:              []string{"k9w:viewer"},
		ExecIdleTimeout:     10 * time.Minute,
		TrustedProxies:      []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		ClusterAllowCIDRs:   []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16")},
		ClusterDenyCIDRs:    []netip.Prefix{netip.MustParsePrefix("169.254.169.254/32")},
		ProtectedNamespaces: nil,
	}
	cfg.AuditWebhook.URL = "https://hooks.example.com/audit?token=secret#frag"
	b, err := ReferenceValues(cfg)
	if err != nil {
		t.Fatalf("ReferenceValues: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, "https://k9w.example.com/app") || !strings.Contains(s, "https://hooks.example.com/audit") {
		t.Fatalf("ReferenceValues missing URLs:\n%s", s)
	}
	if strings.Contains(s, "token=secret") {
		t.Fatalf("ReferenceValues leaked webhook query:\n%s", s)
	}
	if got := redactURL(""); got != "" {
		t.Fatalf("redactURL empty = %q", got)
	}
	if got := redactURL("://bad-url"); got != "(set)" {
		t.Fatalf("redactURL invalid = %q", got)
	}
}

func TestEnvAndRawFileAndClusterEnvCoverage(t *testing.T) {
	// ClusterEnv valid + invalid cfg
	env, err := ClusterEnv(&rest.Config{Host: "https://127.0.0.1:6443"}, "k9w")
	if err != nil || env.Mode != ModeCluster || env.Namespace != "k9w" || len(env.Backends) == 0 {
		t.Fatalf("ClusterEnv = %+v %v", env, err)
	}
	if _, err := ClusterEnv(&rest.Config{Host: "https://127.0.0.1:6443", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad")}}, "k9w"); err == nil {
		t.Fatal("expected ClusterEnv error on bad TLS config")
	}

	// LocalEnv invalid dir
	dir := t.TempDir()
	notDir := filepath.Join(dir, "file")
	_ = os.WriteFile(notDir, []byte("x"), 0o600)
	if _, err := LocalEnv(filepath.Join(notDir, "users.json")); err == nil {
		t.Fatal("expected LocalEnv error when parent is a file")
	}

	// rawFile: non-regular file (directory), conflict on Save, remove on empty data, writeFile0600 error
	sub := filepath.Join(dir, "adir")
	_ = os.MkdirAll(sub, 0o700)
	rfDir := &rawFile{path: sub, key: "k"}
	if _, err := rfDir.Load(context.Background()); err == nil {
		t.Fatal("expected error loading directory as rawFile")
	}
	if err := rfDir.Save(context.Background(), store.Snapshot{}, map[string][]byte{"k": []byte("a")}); err == nil {
		t.Fatal("expected error saving over directory")
	}

	rf := &rawFile{path: filepath.Join(dir, "raw.json"), key: "k"}
	if err := rf.Save(context.Background(), store.Snapshot{Version: ""}, map[string][]byte{"k": []byte("v1")}); err != nil {
		t.Fatalf("rawFile initial save: %v", err)
	}
	// Wrong base version -> ErrConflict
	if err := rf.Save(context.Background(), store.Snapshot{Version: "wrong"}, map[string][]byte{"k": []byte("v2")}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("rawFile conflict err = %v", err)
	}
	// Empty data removes file
	snap, err := rf.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := rf.Save(context.Background(), snap, map[string][]byte{}); err != nil {
		t.Fatalf("rawFile remove: %v", err)
	}
	if _, err := os.Stat(rf.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removed, stat err = %v", err)
	}
	// writeFile0600 error in nonexistent dir
	if err := writeFile0600(filepath.Join(dir, "no-such-dir", "f"), []byte("x")); err == nil {
		t.Fatal("expected writeFile0600 error")
	}

	// lazyDir Save with empty data when dir missing (no-op) + MkdirAll error
	ld := &lazyDir{dir: filepath.Join(dir, "missing-conv"), b: store.NewMemoryBackend()}
	if err := ld.Save(context.Background(), store.Snapshot{}, map[string][]byte{}); err != nil {
		t.Fatalf("lazyDir empty save: %v", err)
	}
	if _, err := os.Stat(ld.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lazyDir should not create dir on empty save")
	}
	ldBad := &lazyDir{dir: filepath.Join(notDir, "sub"), b: store.NewMemoryBackend()}
	if err := ldBad.Save(context.Background(), store.Snapshot{}, map[string][]byte{"a": []byte("1")}); err == nil {
		t.Fatal("expected lazyDir MkdirAll error")
	}
}

func TestVerifyArchiveX25519AndRestoreHelpersCoverage(t *testing.T) {
	// Included, versionOr, wrapRead, MultiRecipient.wrap
	b := &Bundle{Parts: map[string]map[string][]byte{PartUsers: {}, PartKeys: {}}}
	inc := b.Included()
	if len(inc) != 2 {
		t.Fatalf("Included = %v", inc)
	}
	if versionOr("") != "(unknown version)" || versionOr("v1.0") != "v1.0" {
		t.Fatal("versionOr unexpected")
	}
	if !errors.Is(wrapRead(ErrTampered), ErrTampered) || !errors.Is(wrapRead(io.ErrUnexpectedEOF), ErrTruncated) || !errors.Is(wrapRead(errors.New("x")), ErrInvalid) {
		t.Fatal("wrapRead unexpected")
	}
	if _, err := (MultiRecipient{}).wrap([]byte("k")); err == nil {
		t.Fatal("expected MultiRecipient.wrap error")
	}

	// readErr captures first non-EOF error
	re := &readErr{r: errReader{err: errors.New("boom")}}
	if _, err := re.Read(make([]byte, 4)); err == nil || re.err == nil {
		t.Fatal("readErr should record error")
	}

	// OpenSafety on non-safety backup returns ErrNotSafety, and on corrupt stream returns error
	id, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSafety(bytes.NewReader([]byte("not-a-backup")), id); err == nil {
		t.Fatal("expected OpenSafety error on garbage")
	}

	// check() edge cases: unknown mode, unknown part, conv part without Conversations flag, newer schema
	if _, err := check(&Bundle{Manifest: Manifest{Mode: "bogus"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("check bogus mode = %v", err)
	}
	if _, err := check(&Bundle{Manifest: Manifest{Mode: ModeLocal}, Parts: map[string]map[string][]byte{"unknown": {}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("check unknown part = %v", err)
	}
	if _, err := check(&Bundle{Manifest: Manifest{Mode: ModeLocal, Conversations: false}, Parts: map[string]map[string][]byte{convPrefix + "0": {}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("check conv without flag = %v", err)
	}
	if _, err := check(&Bundle{Manifest: Manifest{Mode: ModeLocal, Parts: []PartInfo{{Name: PartUsers, Schema: 999}}}, Parts: map[string]map[string][]byte{PartUsers: {}}}); !errors.Is(err, ErrNewer) {
		t.Fatalf("check newer schema = %v", err)
	}
	if _, err := check(&Bundle{Manifest: Manifest{Mode: ModeLocal}, Parts: map[string]map[string][]byte{}}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("check incomplete = %v", err)
	}

	// restore.go: short() and defaults()
	if short("") != "" || short("a") != "a" || short("1234567890abcdef") != "1234567890abcdef" || short("1234567890abcdefXYZ") != "1234567890abcdef" {
		t.Fatalf("short() unexpected: %q", short("1234567890abcdefXYZ"))
	}
	opts := &RestoreOptions{}
	opts.defaults()
	if opts.Now == nil {
		t.Fatalf("defaults = %+v", opts)
	}

	// bech32 edge cases
	if _, err := convertBits([]byte{0xff}, 8, 5, false); err == nil {
		t.Fatal("expected convertBits non-zero padding error")
	}
	// Padded 8-to-5 conversion accepts every byte, so bech32Encode cannot fail; check a round trip.
	if enc, err := bech32Encode("hrp", []byte{99}); err != nil {
		t.Fatalf("bech32Encode = %v", err)
	} else if hrp, data, err := bech32Decode(enc); err != nil || hrp != "hrp" || string(data) != string([]byte{99}) {
		t.Fatalf("bech32Decode(%q) = %q, %v, %v", enc, hrp, data, err)
	}
	if _, _, err := bech32Decode("no1sep"); err == nil {
		t.Fatal("expected bech32Decode error")
	}
	if _, _, err := bech32Decode("AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"); err == nil {
		t.Fatal("expected bech32Decode checksum error")
	}

	// x25519 parse error cases
	if _, err := ParseRecipient("bad"); err == nil {
		t.Fatal("expected ParseRecipient error")
	}
	if _, err := ParseRecipients("bad\n"); err == nil {
		t.Fatal("expected ParseRecipients error")
	}
	if _, err := ParseIdentity("bad"); err == nil {
		t.Fatal("expected ParseIdentity error")
	}
	if _, err := ParseIdentities(strings.NewReader("bad\n")); err == nil {
		t.Fatal("expected ParseIdentities error")
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
