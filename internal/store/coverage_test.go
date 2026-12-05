package store

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestCapacityAndCASBackoff(t *testing.T) {
	fe := &FullError{Secret: "k9w-users"}
	if !strings.Contains(fe.Error(), "k9w-users") || !errors.Is(fe, ErrFull) {
		t.Fatalf("FullError: %q", fe.Error())
	}
	noteUsage("cov-ns", ConvSecretPrefix+"0", map[string][]byte{"a": []byte("12345")})
	noteUsage("cov-ns", "cov-a", map[string][]byte{"a": []byte("12")})
	noteUsage("cov-ns", "cov-b", map[string][]byte{"a": []byte("12")})
	noteUsage("cov-ns", "cov-big", map[string][]byte{"a": []byte("123456")})
	list := Usage()
	for _, u := range list {
		if strings.HasPrefix(u.Secret, ConvSecretPrefix) {
			t.Fatalf("conv shard in Usage: %+v", u)
		}
	}
	if len(list) < 3 {
		t.Fatalf("Usage len = %d", len(list))
	}

	// CASBackoff: attempt 0, attempt 1 normal, and cancelled context.
	if err := CASBackoff(context.Background(), 0); err != nil {
		t.Fatalf("attempt 0: %v", err)
	}
	if err := CASBackoff(context.Background(), 1); err != nil {
		t.Fatalf("attempt 1: %v", err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CASBackoff(cctx, 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled backoff: %v", err)
	}
}

func TestDefaultFilePathsAndFileErrors(t *testing.T) {
	uf := "/var/lib/k9w/users.json"
	if got := DefaultAIUsageFile(uf); got != "/var/lib/k9w/ai-usage.json" {
		t.Fatalf("DefaultAIUsageFile = %q", got)
	}
	if got := DefaultLoginsFile(uf); got != "/var/lib/k9w/logins.json" {
		t.Fatalf("DefaultLoginsFile = %q", got)
	}
	if got := DefaultClustersFile(uf); got != "/var/lib/k9w/clusters.json" {
		t.Fatalf("DefaultClustersFile = %q", got)
	}

	// FileBackend Save error when parent path is a regular file (cannot create dir / temp file).
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fb := NewFileBackend(filepath.Join(blocker, "child.json"))
	if err := fb.Save(context.Background(), Snapshot{}, map[string][]byte{"a": []byte("1")}); err == nil {
		t.Fatal("expected Save error under file blocker")
	}
}

func TestRestoreHelpersAndKeysValidation(t *testing.T) {
	k32 := bytes.Repeat([]byte{0x42}, KeySize)
	k32b := bytes.Repeat([]byte{0x43}, KeySize)

	if got := InstallationID(map[string][]byte{KeyInstallation: []byte("inst-1")}); got != "inst-1" {
		t.Fatalf("InstallationID = %q", got)
	}
	if got := InstallationID(nil); got != "" {
		t.Fatalf("nil InstallationID = %q", got)
	}

	if k, pending := IntegrityKeyOf(map[string][]byte{keyIntegrity: k32}); !bytes.Equal(k, k32) || !pending {
		t.Fatalf("IntegrityKeyOf pending: %x %v", k, pending)
	}
	if k, pending := IntegrityKeyOf(map[string][]byte{keyIntegrity: []byte("short"), keyMigrated: []byte("1")}); k != nil || pending {
		t.Fatalf("IntegrityKeyOf short: %x %v", k, pending)
	}

	if got := KeyOf(map[string][]byte{DataKeyTOTP: k32}, DataKeyTOTP); !bytes.Equal(got, k32) {
		t.Fatalf("KeyOf valid: %x", got)
	}
	if got := KeyOf(map[string][]byte{DataKeyTOTP: []byte("short")}, DataKeyTOTP); got != nil {
		t.Fatalf("KeyOf short: %x", got)
	}

	// CheckKeys: valid, wrong length, missing session/totp.
	if err := CheckKeys(map[string][]byte{keySession: k32, keyTOTP: k32b}); err != nil {
		t.Fatalf("CheckKeys valid: %v", err)
	}
	if err := CheckKeys(map[string][]byte{keySession: []byte("short"), keyTOTP: k32b}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("CheckKeys short: %v", err)
	}
	if err := CheckKeys(map[string][]byte{keySession: k32}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("CheckKeys missing totp: %v", err)
	}

	// UnverifiedUsers: bad key length marks all unverified; nil key refuses signed records; valid key checks MACs.
	mem := NewMemoryBackend()
	us, err := NewSignedUserStore(mem, IntegrityOptions{Key: k32})
	if err != nil {
		t.Fatal(err)
	}
	if err := us.Create(context.Background(), User{Username: "alice", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	snap, err := mem.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	blob := snap.Data
	blob["bad-json"] = []byte("{not-json")
	blob["BAD_USER!"] = []byte("{}")

	// Invalid key length -> all unverified.
	badKeyRes := UnverifiedUsers(blob, []byte("short"), false)
	if len(badKeyRes) != len(blob) {
		t.Fatalf("bad key UnverifiedUsers = %v", badKeyRes)
	}
	// Valid key -> alice verified, bad-json and BAD_USER! unverified.
	signedRes := UnverifiedUsers(blob, k32, false)
	if signedRes["alice"] || !signedRes["bad-json"] || !signedRes["BAD_USER!"] {
		t.Fatalf("signed UnverifiedUsers = %v", signedRes)
	}
	// Wrong key -> alice also unverified.
	wrongKeyRes := UnverifiedUsers(blob, k32b, false)
	if !wrongKeyRes["alice"] {
		t.Fatalf("wrong key should fail alice: %v", wrongKeyRes)
	}
	// Nil key -> refuses signed record alice.
	nilKeyRes := UnverifiedUsers(blob, nil, false)
	if !nilKeyRes["alice"] {
		t.Fatalf("nil key should refuse signed alice: %v", nilKeyRes)
	}
}

func TestSecretInClusterAndConvBackends(t *testing.T) {
	origCfg := inClusterConfigFn
	origNS := saNamespacePath
	defer func() {
		inClusterConfigFn = origCfg
		saNamespacePath = origNS
	}()

	if names := ConvSecretNames(); len(names) != ConvShards || names[0] != ConvSecretPrefix+"0" {
		t.Fatalf("ConvSecretNames = %v", names)
	}
	if got := DefaultConvDir("/a/b/users.json"); got != "/a/b/conversations" {
		t.Fatalf("DefaultConvDir = %q", got)
	}

	dir := t.TempDir()
	convDir := filepath.Join(dir, "conv")
	bs, err := ConvFileBackends(convDir)
	if err != nil || len(bs) != ConvShards {
		t.Fatalf("ConvFileBackends: %d %v", len(bs), err)
	}
	// Group/other readable dir is refused.
	if err := os.Chmod(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ConvFileBackends(convDir); err == nil {
		t.Fatal("expected mode 0755 error")
	}
	// Regular file instead of dir is refused.
	notDir := filepath.Join(dir, "file")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ConvFileBackends(notDir); err == nil {
		t.Fatal("expected not-a-dir error")
	}

	// InCluster* with injected config and namespace file.
	nsFile := filepath.Join(dir, "namespace")
	if err := os.WriteFile(nsFile, []byte("k9w-ns\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	saNamespacePath = nsFile
	inClusterConfigFn = func() (*rest.Config, error) {
		return &rest.Config{Host: "127.0.0.1:6443"}, nil
	}

	if ns, err := InClusterNamespace(); err != nil || ns != "k9w-ns" {
		t.Fatalf("InClusterNamespace = %q %v", ns, err)
	}
	u, k, err := InClusterBackends("")
	if err != nil || u.namespace != "k9w-ns" || k.namespace != "k9w-ns" {
		t.Fatalf("InClusterBackends: %v %v %v", u, k, err)
	}
	if err := u.client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v", err)
	}
	if b, err := InClusterAIBackend(""); err != nil || b.name != AISecretName {
		t.Fatalf("InClusterAIBackend: %v %v", b, err)
	}
	if b, err := InClusterClustersBackend(""); err != nil || b.name != ClustersSecretName {
		t.Fatalf("InClusterClustersBackend: %v %v", b, err)
	}
	if b, err := InClusterSecretBackend("", "k9w-extra"); err != nil || b.name != "k9w-extra" {
		t.Fatalf("InClusterSecretBackend: %v %v", b, err)
	}
	if shards, err := InClusterConvBackends(""); err != nil || len(shards) != ConvShards {
		t.Fatalf("InClusterConvBackends: %d %v", len(shards), err)
	}

	// Error paths: missing namespace file, failing InClusterConfig, bad namespace.
	saNamespacePath = filepath.Join(dir, "missing-ns")
	if _, _, err := InClusterBackends(""); err == nil {
		t.Fatal("expected missing ns error")
	}
	if _, err := InClusterAIBackend(""); err == nil {
		t.Fatal("expected AI missing ns error")
	}
	if _, err := InClusterClustersBackend(""); err == nil {
		t.Fatal("expected clusters missing ns error")
	}
	if _, err := InClusterSecretBackend("", "k9w-x"); err == nil {
		t.Fatal("expected secret missing ns error")
	}
	if _, _, err := InClusterBackends("BAD_NS"); err == nil {
		t.Fatal("expected invalid ns error")
	}
	inClusterConfigFn = func() (*rest.Config, error) { return nil, errors.New("no pod") }
	if _, err := InClusterAIBackend("k9w"); err == nil {
		t.Fatal("expected cfg err")
	}
	if _, err := InClusterClustersBackend("k9w"); err == nil {
		t.Fatal("expected cfg err")
	}
	if _, err := InClusterConvBackends("k9w"); err == nil {
		t.Fatal("expected cfg err")
	}
}

func TestUserCloneUsersSizeAndSealErrors(t *testing.T) {
	now := time.Now().UTC()
	orig := User{
		Username:           "alice",
		Groups:             []string{"k9w:viewer"},
		RecoveryCodeHashes: []string{"h1"},
		Passkeys:           []Passkey{{ID: "pk1", Data: "sealed"}},
		Enroll:             &EnrollLink{Hash: "eh", Expires: now},
	}
	cl := orig.Clone()
	cl.Groups[0] = "changed"
	cl.RecoveryCodeHashes[0] = "changed"
	cl.Passkeys[0].Data = "changed"
	cl.Enroll.Hash = "changed"
	if orig.Groups[0] != "k9w:viewer" || orig.RecoveryCodeHashes[0] != "h1" || orig.Passkeys[0].Data != "sealed" || orig.Enroll.Hash != "eh" {
		t.Fatal("Clone shared backing memory")
	}

	mem := NewMemoryBackend()
	us := NewUserStore(mem)
	if err := us.Create(context.Background(), orig); err != nil {
		t.Fatal(err)
	}
	if n, err := UsersSize(context.Background(), us); err != nil || n == 0 {
		t.Fatalf("UsersSize = %d %v", n, err)
	}

	// Seal / Open errors with bad key length.
	if _, err := Seal([]byte("short"), []byte("pt"), nil); err == nil {
		t.Fatal("expected Seal bad key error")
	}
	if _, err := Open([]byte("short"), []byte("ct"), nil); err == nil {
		t.Fatal("expected Open bad key error")
	}
}

type covFailingBackend struct {
	loadErr error
	saveErr error
	snap    Snapshot
}

func (f *covFailingBackend) Load(context.Context) (Snapshot, error) {
	if f.loadErr != nil {
		return Snapshot{}, f.loadErr
	}
	return f.snap, nil
}

func (f *covFailingBackend) Save(context.Context, Snapshot, map[string][]byte) error {
	return f.saveErr
}

func TestStoreErrorPathsAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("backend down")
	fb := &covFailingBackend{loadErr: boom}

	// UsersSize & List propagate backend Load errors.
	if _, err := UsersSize(ctx, NewUserStore(fb)); !errors.Is(err, boom) {
		t.Fatalf("UsersSize err = %v", err)
	}
	if _, err := NewUserStore(fb).List(ctx); !errors.Is(err, boom) {
		t.Fatalf("List err = %v", err)
	}

	// Revocations: Load error, corrupt JSON, duplicate SessionRef merge, revoke Load error & cancelled ctx.
	now := time.Now()
	if _, err := NewRevocations(fb).Load(ctx, now); !errors.Is(err, boom) {
		t.Fatalf("Revocations.Load err = %v", err)
	}
	badRev := &covFailingBackend{snap: Snapshot{Data: map[string][]byte{keyRevoked: []byte("{bad")}}}
	if _, err := NewRevocations(badRev).Load(ctx, now); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Revocations.Load corrupt = %v", err)
	}
	// Duplicate SessionRef (raw ID and already-hashed ref) merges Rot, Exp, User.
	rawID := "sess-merge-test"
	ref := SessionRef(rawID)
	memRev := NewMemoryBackend()
	initSnap, err := memRev.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := memRev.Save(ctx, initSnap, map[string][]byte{
		keyRevoked: []byte(`{"` + rawID + `":{"e":9999999991,"r":false,"u":"alice"},"` + ref + `":{"e":9999999999,"r":true,"u":""}}`),
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := NewRevocations(memRev).Load(ctx, now)
	if err != nil || !loaded[ref].Rotated || loaded[ref].User != "alice" {
		t.Fatalf("merged revocations = %+v %v", loaded, err)
	}
	if err := NewRevocations(fb).Revoke(ctx, rawID, Revocation{Expires: now.Add(time.Minute)}, now); !errors.Is(err, boom) {
		t.Fatalf("Revoke load err = %v", err)
	}
	// Conflict + cancelled context hits CASBackoff error path.
	conflictB := &covFailingBackend{saveErr: ErrConflict}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := NewRevocations(conflictB).Revoke(cctx, rawID, Revocation{Expires: now.Add(time.Minute)}, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("Revoke cancelled = %v", err)
	}

	// CheckUsers & RestampUsers error paths.
	if _, err := CheckUsers(nil, []byte("short"), false); err == nil {
		t.Fatal("CheckUsers bad key")
	}
	if _, err := CheckUsers(map[string][]byte{"BAD!": []byte(`{}`)}, nil, false); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("CheckUsers bad username: %v", err)
	}
	if _, err := CheckUsers(map[string][]byte{"alice": []byte(`{bad`)}, nil, false); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("CheckUsers bad json: %v", err)
	}
	if _, err := CheckUsers(map[string][]byte{"alice": []byte(`{"username":"alice","mac":"abc"}`)}, nil, false); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("CheckUsers signed without key: %v", err)
	}
	if sum, err := CheckUsers(map[string][]byte{"alice": []byte(`{"username":"alice","disabled":true,"groups":["k9w:super-admin"]}`)}, nil, false, "k9w:super-admin"); err != nil || sum.Disabled != 1 || sum.Admins != 0 {
		t.Fatalf("CheckUsers disabled: %+v %v", sum, err)
	}
	if _, err := RestampUsers(nil, nil, []byte("short")); err == nil {
		t.Fatal("RestampUsers bad key")
	}
	if _, err := RestampUsers(map[string][]byte{"alice": []byte(`{bad`)}, nil, nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("RestampUsers bad json: %v", err)
	}

	// MigrateGroupNames, MigrateIntegrity, FinishIntegrityMigration error paths.
	if _, err := NewUserStore(fb).MigrateGroupNames(ctx); !errors.Is(err, boom) {
		t.Fatalf("MigrateGroupNames err = %v", err)
	}
	signedFB, err := NewSignedUserStore(fb, IntegrityOptions{Key: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signedFB.MigrateIntegrity(ctx); !errors.Is(err, boom) {
		t.Fatalf("MigrateIntegrity err = %v", err)
	}
	if err := signedFB.FinishIntegrityMigration(ctx, fb); !errors.Is(err, boom) {
		t.Fatalf("FinishIntegrityMigration err = %v", err)
	}
}

func TestStoreRemainingCoverage(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}

	// MigrateGroupNames on signed store (hits u.Ver++ and s.in.advance).
	mem := NewMemoryBackend()
	signed, err := NewSignedUserStore(mem, IntegrityOptions{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	if err := signed.Create(ctx, User{Username: "alice", Groups: []string{"k9w:admin"}}); err != nil {
		t.Fatal(err)
	}
	if err := signed.Create(ctx, User{Username: "bob", Groups: []string{"k9w:app-admin"}}); err != nil {
		t.Fatal(err)
	}
	mig, err := signed.MigrateGroupNames(ctx)
	if err != nil || len(mig.SuperAdmins) != 1 || len(mig.AppAdmins) != 1 {
		t.Fatalf("MigrateGroupNames signed = %+v %v", mig, err)
	}
	// List with two users hits sorting both ways.
	if list, err := signed.List(ctx); err != nil || len(list) != 2 || list[0].Username != "alice" {
		t.Fatalf("List = %+v %v", list, err)
	}

	// MigrateGroupNames mutate save failure.
	snap, _ := mem.Load(ctx)
	badSaveB := &covFailingBackend{snap: Snapshot{Data: map[string][]byte{
		"carol": []byte(`{"username":"carol","groups":["k9w:admin"]}`),
	}}, saveErr: boom}
	if _, err := NewUserStore(badSaveB).MigrateGroupNames(ctx); !errors.Is(err, boom) {
		t.Fatalf("MigrateGroupNames save err = %v", err)
	}
	_ = snap

	// MigrateIntegrity & FinishIntegrityMigration on unsigned store -> no-op.
	if n, err := NewUserStore(mem).MigrateIntegrity(ctx); err != nil || n != 0 {
		t.Fatalf("unsigned MigrateIntegrity = %d %v", n, err)
	}
	if err := NewUserStore(mem).FinishIntegrityMigration(ctx, mem); err != nil {
		t.Fatalf("unsigned FinishIntegrityMigration = %v", err)
	}

	// MigrateIntegrity with tampered record (bad == true) and corrupt JSON (err != nil).
	memTamper := NewMemoryBackend()
	s0, _ := memTamper.Load(ctx)
	_ = memTamper.Save(ctx, s0, map[string][]byte{
		"tampered": []byte(`{"username":"tampered","mac":"wrong"}`),
	})
	signedMig, _ := NewSignedUserStore(memTamper, IntegrityOptions{Key: key, Migrating: true})
	if n, err := signedMig.MigrateIntegrity(ctx); err != nil || n != 0 {
		t.Fatalf("MigrateIntegrity tampered = %d %v", n, err)
	}
	s1, _ := memTamper.Load(ctx)
	_ = memTamper.Save(ctx, s1, map[string][]byte{"corrupt": []byte("{bad")})
	if _, err := signedMig.MigrateIntegrity(ctx); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("MigrateIntegrity corrupt = %v", err)
	}

	// FinishIntegrityMigration Save error and ErrConflict exhaustion.
	if err := signedMig.FinishIntegrityMigration(ctx, &covFailingBackend{saveErr: boom}); !errors.Is(err, boom) {
		t.Fatalf("FinishIntegrityMigration save err = %v", err)
	}
	if err := signedMig.FinishIntegrityMigration(ctx, &covFailingBackend{saveErr: ErrConflict}); !errors.Is(err, ErrConflict) {
		t.Fatalf("FinishIntegrityMigration conflict = %v", err)
	}

	// SecretBackend edge cases: statusError > 300 chars, bad base.meta, bad obj.Metadata, bad URL.
	sb := &SecretBackend{namespace: "ns", name: "sec", url: "://bad", client: &http.Client{}}
	longMsg := strings.Repeat("x", 350)
	if err := sb.statusError("GET", http.StatusInternalServerError, []byte(`{"reason":"Err","message":"`+longMsg+`"}`)); err == nil || len(err.Error()) > 400 {
		t.Fatalf("statusError long msg = %v", err)
	}
	if err := sb.Save(ctx, Snapshot{Version: "1", meta: []byte("{bad")}, nil); err == nil {
		t.Fatal("expected bad meta error")
	}
	if err := sb.Save(ctx, Snapshot{Version: "1", meta: []byte(`{"metadata":"not-an-obj"}`)}, nil); err == nil {
		t.Fatal("expected bad metadata object error")
	}
	if err := sb.Save(ctx, Snapshot{Version: "1", meta: []byte(`{"metadata":{"name":"sec"}}`)}, map[string][]byte{"a": []byte("1")}); err == nil {
		t.Fatal("expected bad URL do error")
	}
}
