package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

var errBoom = errors.New("boom")

// fakeBE is a memory backend whose loads and saves can fail on chosen calls
// (counted from 1).
type fakeBE struct {
	mem     *store.MemoryBackend
	mu      sync.Mutex
	loads   int
	saves   int
	loadErr func(n int) error
	saveErr func(n int) error
	nilData bool
}

func newFake() *fakeBE { return &fakeBE{mem: store.NewMemoryBackend()} }

func (f *fakeBE) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	f.loads++
	n := f.loads
	f.mu.Unlock()
	if f.loadErr != nil {
		if err := f.loadErr(n); err != nil {
			return store.Snapshot{}, err
		}
	}
	s, err := f.mem.Load(ctx)
	if f.nilData {
		s.Data = nil
	}
	return s, err
}

func (f *fakeBE) Save(ctx context.Context, s store.Snapshot, d map[string][]byte) error {
	f.mu.Lock()
	f.saves++
	n := f.saves
	f.mu.Unlock()
	if f.saveErr != nil {
		if err := f.saveErr(n); err != nil {
			return err
		}
	}
	return f.mem.Save(ctx, s, d)
}

func always(err error) func(int) error { return func(int) error { return err } }

func on(k int, err error) func(int) error {
	return func(n int) error {
		if n == k {
			return err
		}
		return nil
	}
}

// failAfter is a writer that accepts ok calls, then fails.
type failAfter struct {
	ok int
	n  int
}

func (w *failAfter) Write(p []byte) (int, error) {
	if w.n >= w.ok {
		return 0, errBoom
	}
	w.n++
	return len(p), nil
}

// limitW accepts at most n bytes in total.
type limitW struct{ n int }

func (w *limitW) Write(p []byte) (int, error) {
	if len(p) > w.n {
		return 0, errBoom
	}
	w.n -= len(p)
	return len(p), nil
}

type tarEnt struct {
	name string
	body []byte
	typ  byte
}

func tarOf(t *testing.T, ents ...tarEnt) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Mode: 0o600, Typeflag: typ, Format: tar.FormatPAX}
		if typ == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func manifestOf(t *testing.T, m Manifest) []byte {
	t.Helper()
	m.Schema = SchemaVersion
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadArchiveRefusesMalformedEntries(t *testing.T) {
	part := []byte(`{}`)
	listed := manifestOf(t, Manifest{Mode: ModeCluster, Parts: []PartInfo{{Name: PartUsers, Schema: 1, EntryDigest: digest(part)}}})
	vals := []byte("a: 1\n")
	withValues := func(d EntryDigest) []byte {
		return manifestOf(t, Manifest{Mode: ModeCluster, Values: &d})
	}
	full := tarOf(t, tarEnt{name: manifestEntry, body: withValues(digest(vals))}, tarEnt{name: valuesEntry, body: vals})
	cases := map[string]struct {
		tar  []byte
		want error
		msg  string
	}{
		"not a regular file": {tarOf(t, tarEnt{name: "dir/", typ: tar.TypeDir}), ErrInvalid, "unexpected entry"},
		"entry twice": {tarOf(t, tarEnt{name: manifestEntry, body: listed},
			tarEnt{name: "parts/users.json", body: part}, tarEnt{name: "parts/users.json", body: part}), ErrInvalid, "appears twice"},
		"manifest not first": {tarOf(t, tarEnt{name: "parts/users.json", body: part}), ErrInvalid, "not the first entry"},
		"manifest too large": {tarOf(t, tarEnt{name: manifestEntry, body: bytes.Repeat([]byte(" "), maxManifest+1)}), ErrInvalid, "manifest is too large"},
		"part listed twice": {tarOf(t, tarEnt{name: manifestEntry, body: manifestOf(t, Manifest{Mode: ModeCluster,
			Parts: []PartInfo{{Name: PartUsers, EntryDigest: digest(part)}, {Name: PartUsers, EntryDigest: digest(part)}}})}), ErrInvalid, "listed twice"},
		"values of another digest": {tarOf(t, tarEnt{name: manifestEntry, body: withValues(digest([]byte("b: 2\n")))},
			tarEnt{name: valuesEntry, body: vals}), ErrInvalid, "SHA-256"},
		"values cut short": {full[:len(full)-1024-512+2], ErrTruncated, ""},
		"no manifest":      {tarOf(t), ErrInvalid, "no manifest"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := readArchive(bytes.NewReader(c.tar))
			if !errors.Is(err, c.want) || !strings.Contains(fmtErr(err), c.msg) {
				t.Fatalf("err %v, want %v (%q)", err, c.want, c.msg)
			}
		})
	}

	// The values entry, when it matches, is kept.
	b, err := readArchive(bytes.NewReader(full))
	if err != nil || string(b.Values) != string(vals) {
		t.Fatalf("values %q, err %v", b.Values, err)
	}

	// A part cut in the middle of its body is a cut file.
	pt := tarOf(t, tarEnt{name: manifestEntry, body: listed}, tarEnt{name: "parts/users.json", body: part})
	if _, err := readArchive(bytes.NewReader(pt[:len(pt)-1024-512+1])); !errors.Is(err, ErrTruncated) {
		t.Fatalf("cut part: %v", err)
	}

	// An error of the envelope after the archive is reported.
	if _, err := readArchive(io.MultiReader(bytes.NewReader(pt), errReader{errBoom})); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("trailing error: %v", err)
	}
}

func fmtErr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// The archive is bounded as a whole: past maxTotal bytes of entries it stops
// before reading the next one.
func TestReadArchiveRefusesTooMuchInTotal(t *testing.T) {
	body := func() io.Reader {
		return io.MultiReader(strings.NewReader("null"), io.LimitReader(spaces{}, maxEntry-4))
	}
	h := sha256.New()
	if _, err := io.Copy(h, body()); err != nil {
		t.Fatal(err)
	}
	d := EntryDigest{Size: maxEntry, SHA256: hex.EncodeToString(h.Sum(nil))}
	names := []string{PartStats, PartAIUsage}
	for i := range 6 {
		names = append(names, convPrefix+string(rune('0'+i)))
	}
	m := Manifest{Mode: ModeCluster}
	for _, n := range names {
		m.Parts = append(m.Parts, PartInfo{Name: n, Schema: 1, EntryDigest: d})
	}
	// The stream is made as it is read (8 parts of 16 MiB are never held):
	// the manifest entry, then for every part its tar header and its body
	// (a multiple of 512 bytes: no padding).
	mb := manifestOf(t, m)
	var srcs []io.Reader
	var head bytes.Buffer
	tw := tar.NewWriter(&head)
	if err := tw.WriteHeader(&tar.Header{Name: manifestEntry, Mode: 0o600, Size: int64(len(mb)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(mb); err != nil {
		t.Fatal(err)
	}
	if err := tw.Flush(); err != nil {
		t.Fatal(err)
	}
	srcs = append(srcs, bytes.NewReader(head.Bytes()))
	for _, n := range names {
		var hb bytes.Buffer
		if err := tar.NewWriter(&hb).WriteHeader(&tar.Header{Name: partDir + n + ".json", Mode: 0o600, Size: maxEntry, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, bytes.NewReader(hb.Bytes()), body())
	}
	_, err := readArchive(io.MultiReader(srcs...))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err %v", err)
	}
}

type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestWriteArchiveErrors(t *testing.T) {
	b := &Bundle{Parts: map[string]map[string][]byte{PartUsers: {"a": []byte("1")}}, Values: []byte("x: 1\n")}
	b.Manifest.Created = t0
	var buf bytes.Buffer
	if err := writeArchive(&buf, b); err != nil {
		t.Fatal(err)
	}
	if b.Manifest.Values == nil || b.Manifest.Values.Size != 5 {
		t.Fatalf("values digest %+v", b.Manifest.Values)
	}
	got, err := readArchive(&buf)
	if err != nil || string(got.Values) != "x: 1\n" {
		t.Fatalf("read back %q, %v", got.Values, err)
	}
	// The header write fails, then the body write.
	for _, n := range []int{0, 512} {
		if err := writeArchive(&limitW{n: n}, b); !errors.Is(err, errBoom) {
			t.Fatalf("limit %d: %v", n, err)
		}
	}
	// A manifest that cannot be encoded (a year past 9999).
	b.Manifest.Created = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := writeArchive(io.Discard, b); err == nil {
		t.Fatal("year 10000 manifest written")
	}
}

func TestDecodePartBudgetAndUnclosedObject(t *testing.T) {
	budget := 1 + entryCost + 1
	if _, err := decodePart("x", strings.NewReader(`{"a":"AAAA"}`), &budget); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "MiB") {
		t.Fatalf("over budget: %v", err)
	}
	budget = maxDecoded
	if _, err := decodePart("x", strings.NewReader(`{"a":""]`), &budget); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("unclosed: %v", err)
	}
}

// bech32Values encodes 5-bit values under hrp with a valid checksum.
func bech32Values(hrp string, values []byte) string {
	poly := bech32Polymod(append(append(bech32HRPExpand(hrp), values...), 0, 0, 0, 0, 0, 0)) ^ 1
	var b strings.Builder
	b.WriteString(hrp + "1")
	for _, v := range values {
		b.WriteByte(bech32Charset[v])
	}
	for i := range 6 {
		b.WriteByte(bech32Charset[(poly>>uint(5*(5-i)))&31])
	}
	return b.String()
}

func TestBech32Refusals(t *testing.T) {
	if _, err := convertBits([]byte{32}, 5, 8, false); err == nil || !strings.Contains(err.Error(), "invalid data") {
		t.Fatalf("convertBits: %v", err)
	}
	if _, _, err := bech32Decode("a b1qqqqqq"); err == nil || !strings.Contains(err.Error(), "prefix") {
		t.Fatalf("prefix: %v", err)
	}
	// A valid checksum over values that do not pad to whole bytes.
	s := bech32Values("a", []byte{1})
	if _, _, err := bech32Decode(s); err == nil || !strings.Contains(err.Error(), "padding") {
		t.Fatalf("%s: %v", s, err)
	}
}

func TestRawFileAndLazyDirErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Under a file: not "missing", an error.
	if _, err := (&rawFile{path: filepath.Join(plain, "x"), key: "k"}).Load(ctx); err == nil {
		t.Fatal("load under a file")
	}
	big := filepath.Join(dir, "big")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64<<20 + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := (&rawFile{path: big, key: "k"}).Load(ctx); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("big: %v", err)
	}
	// The lock file cannot be made.
	rf := &rawFile{path: filepath.Join(dir, "s.json"), key: "k", lock: filepath.Join(dir, "no", "lock")}
	if err := rf.Save(ctx, store.Snapshot{}, map[string][]byte{"k": []byte("v")}); err == nil {
		t.Fatal("save without its lock")
	}
	// A write through a lock that works.
	rf.lock = filepath.Join(dir, "s.lock")
	if err := rf.Save(ctx, store.Snapshot{}, map[string][]byte{"k": []byte("v")}); err != nil {
		t.Fatal(err)
	}
	// The rename over a directory fails and leaves no temporary file.
	target := filepath.Join(dir, "adir")
	if err := os.MkdirAll(filepath.Join(target, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFile0600(target, []byte("x")); err == nil {
		t.Fatal("rename over a directory")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".adir.tmp-*")); len(m) != 0 {
		t.Fatalf("left behind: %v", m)
	}

	if os.Geteuid() == 0 {
		t.Skip("permission checks do not apply to root")
	}
	unreadable := filepath.Join(dir, "unreadable")
	if err := os.WriteFile(unreadable, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := (&rawFile{path: unreadable, key: "k"}).Load(ctx); err == nil {
		t.Fatal("unreadable file loaded")
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o700); err != nil {
		t.Fatal(err)
	}
	inRO := &rawFile{path: filepath.Join(ro, "s.json"), key: "k"}
	if err := inRO.Save(ctx, store.Snapshot{}, map[string][]byte{"k": []byte("v")}); err != nil {
		t.Fatal(err)
	}
	snap, err := inRO.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if err := inRO.Save(ctx, snap, map[string][]byte{}); err == nil || errors.Is(err, store.ErrConflict) {
		t.Fatalf("remove in a read-only directory: %v", err)
	}
	ld := &lazyDir{dir: filepath.Join(ro, "conv"), b: store.NewMemoryBackend()}
	if err := ld.Save(ctx, store.Snapshot{}, map[string][]byte{"a": []byte("1")}); err == nil {
		t.Fatal("mkdir in a read-only directory")
	}
}

func TestSnapshotErrors(t *testing.T) {
	ctx := context.Background()
	all := func(string) bool { return true }
	stats := newFake()
	stats.loadErr = always(store.ErrNotFound)
	env := &Env{Mode: ModeCluster, Backends: map[string]store.Backend{PartUsers: store.NewMemoryBackend(), PartStats: stats}}
	got, err := snapshot(ctx, env, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got[PartStats]; ok || len(got) != 1 {
		t.Fatalf("missing optional part kept: %v", got)
	}
	for _, k := range []int{1, 2} {
		users := newFake()
		users.loadErr = on(k, errBoom)
		env.Backends[PartUsers] = users
		if _, err := snapshot(ctx, env, all); !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "reading users") {
			t.Fatalf("read %d: %v", k, err)
		}
	}
}

func TestCollectAndWriteErrors(t *testing.T) {
	ctx := context.Background()
	env := clusterEnv("c")
	seed(t, env, "c")

	// A store whose snapshot has no data map is an empty part.
	st := newFake()
	st.nilData = true
	env.Backends[PartStats] = st
	b, err := Collect(ctx, env, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := b.Parts[PartStats]; !ok || d == nil || len(d) != 0 {
		t.Fatalf("stats part %v", d)
	}

	// Write: no recipient, a manifest that cannot be encoded, a failing close.
	if _, err := Write(io.Discard, b, 0); err == nil {
		t.Fatal("written without a recipient")
	}
	if _, err := Write(&failAfter{ok: 1}, b, 0, testPass(t, pass1)); !errors.Is(err, errBoom) {
		t.Fatalf("close: %v", err)
	}
	created := b.Manifest.Created
	b.Manifest.Created = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := Write(io.Discard, b, 0, testPass(t, pass1)); err == nil {
		t.Fatal("year 10000 written")
	}
	b.Manifest.Created = created

	// Export audits a failed write.
	al := &recAudit{}
	if _, err := Export(ctx, env, &failAfter{ok: 1}, ExportOptions{Audit: al, By: "ann"}, testPass(t, pass1)); !errors.Is(err, errBoom) {
		t.Fatalf("export: %v", err)
	}
	if len(al.ev) != 1 || al.ev[0].Outcome != audit.Failure || al.ev[0].User != "ann" || al.ev[0].Detail != "" {
		t.Fatalf("audit %+v", al.ev)
	}

	// A held restore lock refuses a scheduled export.
	keys := load(t, env.Backends[PartKeys])
	keys[store.KeyRestoreLock] = []byte(`{"id":"x","ttlSeconds":60}`)
	put(t, env.Backends[PartKeys], keys)
	if _, err := Collect(ctx, env, ExportOptions{RefuseLocked: true}); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked: %v", err)
	}

	// A store that cannot be read, then a required store that is missing.
	bad := newFake()
	bad.loadErr = always(errBoom)
	env.Backends[PartAI] = bad
	if _, err := Collect(ctx, env, ExportOptions{}); !errors.Is(err, errBoom) {
		t.Fatalf("read error: %v", err)
	}
	delete(env.Backends, PartAI)
	if _, err := Collect(ctx, env, ExportOptions{}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("missing ai: %v", err)
	}
}

// failRand makes randRead fail from call number k on.
func failRand(t *testing.T, k int) {
	t.Helper()
	orig := randRead
	n := 0
	randRead = func(b []byte) (int, error) {
		if n++; n >= k {
			return 0, errBoom
		}
		return orig(b)
	}
	t.Cleanup(func() { randRead = orig })
}

type failRecipient struct{}

func (failRecipient) wrap([]byte) (stanza, error) { return stanza{}, errBoom }

func TestEncryptErrors(t *testing.T) {
	if _, err := NewPassphrase(strings.Repeat("ab", 513)); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("long passphrase: %v", err)
	}
	if _, err := encrypt(io.Discard, 64, failRecipient{}); !errors.Is(err, errBoom) {
		t.Fatalf("wrap: %v", err)
	}
	p := testPass(t, pass1)
	// encrypt draws the file key, the nonce, then wrap the salt and the nonce.
	for k := 1; k <= 4; k++ {
		t.Run("rand "+string(rune('0'+k)), func(t *testing.T) {
			failRand(t, k)
			if _, err := encrypt(io.Discard, 64, p); !errors.Is(err, errBoom) {
				t.Fatalf("err %v", err)
			}
		})
	}

	// A write that cannot flush a full chunk.
	w, err := encrypt(&failAfter{ok: 1}, 64, p)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write(make([]byte, 100)); !errors.Is(err, errBoom) || n != 64 {
		t.Fatalf("write %d, %v", n, err)
	}

	w, err = encrypt(io.Discard, 64, p)
	if err != nil {
		t.Fatal(err)
	}
	w.(*writer).counter = maxChunks
	if err := w.Close(); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("counter: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if _, err := w.Write([]byte("x")); err == nil || !strings.Contains(err.Error(), "after close") {
		t.Fatalf("write after close: %v", err)
	}
}

// sealed is a file of body for testPass in chunks of 64 bytes, and the length
// of its header (the body starts there).
func sealed(t *testing.T, body []byte) ([]byte, int) {
	t.Helper()
	var buf bytes.Buffer
	w, err := encrypt(&buf, 64, testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f := buf.Bytes()
	return f, 13 + int(binary.BigEndian.Uint32(f[9:13]))
}

func TestDecryptRefusals(t *testing.T) {
	f, hl := sealed(t, make([]byte, 100))
	pre := func(version byte, n uint32) []byte {
		b := append([]byte(nil), magic[:]...)
		b = append(b, version)
		return binary.BigEndian.AppendUint32(b, n)
	}
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"newer format":     {pre(FormatVersion+1, 10), ErrNewFormat},
		"older format":     {pre(0, 10), ErrNotBackup},
		"empty header":     {pre(FormatVersion, 0), ErrTampered},
		"passphrase share": {withHeader(t, func(h *header) { h.Recipients[0].Share = make([]byte, 32) }), ErrTampered},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Decrypt(bytes.NewReader(c.in), testPass(t, pass1)); !errors.Is(err, c.want) {
				t.Fatalf("err %v, want %v", err, c.want)
			}
		})
	}

	read := func(r io.Reader) error {
		dr, err := Decrypt(r, testPass(t, pass1))
		if err != nil {
			return err
		}
		_, err = io.ReadAll(dr)
		return err
	}
	// No chunk at all after the header.
	if err := read(bytes.NewReader(f[:hl])); !errors.Is(err, ErrTruncated) {
		t.Fatalf("no chunk: %v", err)
	}
	// Less than a tag of a chunk.
	if err := read(bytes.NewReader(f[:hl+5])); !errors.Is(err, ErrTruncated) {
		t.Fatalf("short chunk: %v", err)
	}
	// The source fails before a chunk, and after a full chunk.
	if err := read(io.MultiReader(bytes.NewReader(f[:hl]), errReader{errBoom})); !errors.Is(err, errBoom) {
		t.Fatalf("read error: %v", err)
	}
	if err := read(io.MultiReader(bytes.NewReader(f[:hl+64+tagSize]), errReader{errBoom})); !errors.Is(err, errBoom) {
		t.Fatalf("peek error: %v", err)
	}
	if err := read(bytes.NewReader(f)); err != nil {
		t.Fatalf("the original: %v", err)
	}
}

func TestPreviewBranches(t *testing.T) {
	ctx := context.Background()
	env := MemoryEnv(ModeLocal, "")
	// A backup of an older k9w: no installation ID, no admin, keys whose
	// integrity migration did not finish, an unreadable user record, an
	// assistant configuration with a provider.
	b := &Bundle{Manifest: Manifest{Mode: ModeLocal}, Parts: map[string]map[string][]byte{
		PartUsers: {"x": []byte("{")},
		PartKeys:  {},
		PartAI:    {"config": []byte(`{"providers":[{"id":"p1","type":"openai"}]}`)},
	}}
	opt := newFake()
	opt.loadErr = always(errBoom)
	env.Backends[PartStats] = opt
	pv, err := MakePreview(ctx, b, env, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pv.Warnings, "\n")
	for _, want := range []string{"did not record its ID", "no enabled account", "not all signed yet"} {
		if !strings.Contains(all, want) {
			t.Fatalf("no %q in:\n%s", want, all)
		}
	}
	if pv.Backup.Users != 0 || len(pv.Backup.AIProviders) != 1 || pv.Backup.AIProviders[0] != "p1 (openai)" {
		t.Fatalf("summary %+v", pv.Backup)
	}
	req := newFake()
	req.loadErr = always(errBoom)
	env.Backends[PartUsers] = req
	if _, err := MakePreview(ctx, b, env, PreviewOptions{}); !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "current users") {
		t.Fatalf("required: %v", err)
	}

	if len(flatValues(nil)) != 0 || len(flatValues([]byte("a: [1"))) != 0 {
		t.Fatal("flatValues of nothing")
	}
	if d := valuesDiff(nil, []byte("a: 1\n")); len(d) != 1 || d[0] != "a: (not set) -> 1" {
		t.Fatalf("diff %v", d)
	}
}

func TestCheckReachUnreadableRecord(t *testing.T) {
	data := map[string][]byte{clusterEntryPrefix + "c1": []byte("not a record"), "other": []byte("x")}
	got, skipped := checkReach(context.Background(), data, make([]byte, 32), "ua", nil, PreviewOptions{reachDeadline: time.Minute})
	if skipped != 0 || len(got) != 1 || got[0].ID != "c1" || got[0].Error != "the record cannot be read" {
		t.Fatalf("got %+v, %d", got, skipped)
	}
}

func TestDefaultSleep(t *testing.T) {
	var o RestoreOptions
	o.defaults()
	if err := o.Sleep(context.Background(), time.Nanosecond); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := o.Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

// restoreFixture is a backup of a seeded cluster installation and an empty
// installation to restore it into.
func restoreFixture(t *testing.T) (*Bundle, *Env) {
	t.Helper()
	src := clusterEnv("a")
	seed(t, src, "a")
	f, _ := export(t, src, ExportOptions{})
	return open(t, f), clusterEnv("b")
}

func TestRestoreEarlyFailures(t *testing.T) {
	ctx := context.Background()
	b, dst := restoreFixture(t)
	s := &memSafety{}

	opts := restoreOpts(t, s, nil)
	opts.Recipient = nil
	if _, err := Restore(ctx, b, dst, opts); err == nil || !strings.Contains(err.Error(), "safety backup") {
		t.Fatalf("no recipient: %v", err)
	}
	noAI := clusterEnv("b")
	delete(noAI.Backends, PartAI)
	if _, err := Restore(ctx, b, noAI, restoreOpts(t, s, nil)); err == nil || !strings.Contains(err.Error(), "no store for ai") {
		t.Fatalf("no ai store: %v", err)
	}

	partial := func(t *testing.T, env *Env, opts RestoreOptions, part string) *Result {
		t.Helper()
		res, err := Restore(ctx, b, env, opts)
		var pe *PartialError
		if !errors.As(err, &pe) || pe.Part != part || len(pe.Written) != 0 {
			t.Fatalf("err %v, want a failure at %s", err, part)
		}
		if !res.LockReleased {
			t.Fatal("the lock was not released")
		}
		if _, ok := load(t, env.Backends[PartKeys])[store.KeyRestoreLock]; ok {
			t.Fatal("the lock is still held")
		}
		return res
	}
	t.Run("settle wait cancelled", func(t *testing.T) {
		o := restoreOpts(t, s, nil)
		o.Sleep = func(context.Context, time.Duration) error { return errBoom }
		partial(t, clusterEnv("b"), o, "lock")
	})
	t.Run("state unreadable", func(t *testing.T) {
		env := clusterEnv("b")
		f := newFake()
		f.loadErr = always(errBoom)
		env.Backends[PartUsers] = f
		partial(t, env, restoreOpts(t, s, nil), "safety backup")
	})
	t.Run("safety file cannot be made", func(t *testing.T) {
		o := restoreOpts(t, s, nil)
		o.Safety = func() (io.WriteCloser, string, error) { return nil, "", errBoom }
		partial(t, clusterEnv("b"), o, "safety backup")
	})
	t.Run("safety file cannot be written", func(t *testing.T) {
		o := restoreOpts(t, s, nil)
		o.Safety = func() (io.WriteCloser, string, error) { return nopWC{&failAfter{}}, "x", nil }
		partial(t, clusterEnv("b"), o, "safety backup")
	})
	for name, edit := range map[string]func(b *Bundle){
		"users":           func(b *Bundle) { b.Parts[PartUsers] = map[string][]byte{"x": []byte("{")} },
		"assistant usage": func(b *Bundle) { b.Parts[PartAIUsage] = map[string][]byte{"usage": []byte("not gzip")} },
		"statistics":      func(b *Bundle) { b.Parts[PartStats] = map[string][]byte{stats.DataKey: []byte("{")} },
	} {
		t.Run("prepare "+name, func(t *testing.T) {
			b, dst := restoreFixture(t)
			edit(b)
			res, err := Restore(ctx, b, dst, restoreOpts(t, s, nil))
			var pe *PartialError
			if !errors.As(err, &pe) || pe.Part != "prepare" || !strings.Contains(err.Error(), name+":") || !res.LockReleased {
				t.Fatalf("err %v", err)
			}
		})
	}
}

func TestRestoreSkipsAMissingOptionalStore(t *testing.T) {
	b, dst := restoreFixture(t)
	f := newFake()
	f.saveErr = always(store.ErrNotFound)
	dst.Backends[PartStats] = f
	nd := newFake()
	nd.nilData = true
	dst.Backends[PartAIUsage] = nd
	res, err := Restore(context.Background(), b, dst, restoreOpts(t, &memSafety{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 1 || !strings.HasPrefix(res.Skipped[0], PartStats+": the Secret does not exist here") {
		t.Fatalf("skipped %v", res.Skipped)
	}
	for _, w := range res.Written {
		if w == PartStats {
			t.Fatalf("stats written: %v", res.Written)
		}
	}
}

func TestCASLoops(t *testing.T) {
	live := context.Background()
	dead, cancel := context.WithCancel(live)
	cancel()
	conflict := func() *fakeBE { f := newFake(); f.saveErr = always(store.ErrConflict); return f }
	unreadable := func() *fakeBE { f := newFake(); f.loadErr = always(errBoom); return f }
	lock := store.RestoreLock{ID: "r1", TTLSeconds: 60, At: t0}
	locked := func(l store.RestoreLock) *fakeBE {
		f := newFake()
		lb, _ := json.Marshal(l)
		put(t, f.mem, map[string][]byte{store.KeyRestoreLock: lb})
		return f
	}
	lockedConflict := func(l store.RestoreLock) *fakeBE { f := locked(l); f.saveErr = always(store.ErrConflict); return f }
	far := store.RestoreLock{ID: "r1", TTLSeconds: 60, At: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}

	cases := map[string]struct {
		err  error
		want func(error) bool
	}{
		"writePart cancelled":    {writePart(dead, conflict(), nil), is(context.Canceled)},
		"writePart unreadable":   {writePart(live, unreadable(), nil), is(errBoom)},
		"writePart conflicts":    {writePart(live, conflict(), nil), is(store.ErrConflict)},
		"writeKeys bad lock":     {writeKeys(live, newFake(), map[string][]byte{}, far), notNil},
		"writeKeys cancelled":    {writeKeys(dead, lockedConflict(lock), map[string][]byte{}, lock), is(context.Canceled)},
		"writeKeys unreadable":   {writeKeys(live, unreadable(), map[string][]byte{}, lock), is(errBoom)},
		"writeKeys lock lost":    {writeKeys(live, newFake(), map[string][]byte{}, lock), contains("lock was lost")},
		"writeKeys conflicts":    {writeKeys(live, lockedConflict(lock), map[string][]byte{}, lock), is(store.ErrConflict)},
		"holdsLock unreadable":   {holdsLock(live, unreadable(), lock, t0), is(errBoom)},
		"takeLock bad lock":      {takeLock(live, newFake(), far, t0), notNil},
		"takeLock cancelled":     {takeLock(dead, conflict(), lock, t0), is(context.Canceled)},
		"takeLock unreadable":    {takeLock(live, unreadable(), lock, t0), is(errBoom)},
		"takeLock held by CLI":   {takeLock(live, locked(store.RestoreLock{ID: "other", TTLSeconds: 60, At: t0}), lock, t0), contains("started by the CLI")},
		"takeLock save fails":    {takeLock(live, func() *fakeBE { f := newFake(); f.saveErr = always(errBoom); return f }(), lock, t0), is(errBoom)},
		"takeLock conflicts":     {takeLock(live, conflict(), lock, t0), is(store.ErrConflict)},
		"releaseLock cancelled":  {releaseLock(dead, lockedConflict(lock), "r1"), is(context.Canceled)},
		"releaseLock unreadable": {releaseLock(live, unreadable(), "r1"), is(errBoom)},
		"releaseLock none":       {releaseLock(live, newFake(), "r1"), isNil},
		"releaseLock other's":    {releaseLock(live, locked(store.RestoreLock{ID: "other", TTLSeconds: 60}), "r1"), isNil},
		"releaseLock conflicts":  {releaseLock(live, lockedConflict(lock), "r1"), is(store.ErrConflict)},
	}
	for name, c := range cases {
		if !c.want(c.err) {
			t.Errorf("%s: %v", name, c.err)
		}
	}

	// takeLock on a store whose snapshot has no data map.
	nd := newFake()
	nd.nilData = true
	if err := takeLock(live, nd, lock, t0); err != nil {
		t.Fatal(err)
	}
	if _, ok := load(t, nd.mem)[store.KeyRestoreLock]; !ok {
		t.Fatal("no lock written")
	}

	// Unlock: unreadable keys, no lock.
	if _, err := Unlock(live, &Env{Backends: map[string]store.Backend{PartKeys: unreadable()}}); !errors.Is(err, errBoom) {
		t.Fatalf("unlock unreadable: %v", err)
	}
	if had, err := Unlock(live, &Env{Backends: map[string]store.Backend{PartKeys: newFake()}}); had || err != nil {
		t.Fatalf("unlock none: %v %v", had, err)
	}
}

func is(target error) func(error) bool { return func(err error) bool { return errors.Is(err, target) } }
func contains(s string) func(error) bool {
	return func(err error) bool { return err != nil && strings.Contains(err.Error(), s) }
}
func notNil(err error) bool { return err != nil }
func isNil(err error) bool  { return err == nil }

// eofThenErr returns its bytes, io.EOF once, then an error.
type eofThenErr struct {
	r   *bytes.Reader
	eof bool
}

func (e *eofThenErr) Read(p []byte) (int, error) {
	if e.eof {
		return 0, errBoom
	}
	n, err := e.r.Read(p)
	if errors.Is(err, io.EOF) {
		e.eof = true
	}
	return n, err
}

func TestOpenSafetyAndChecks(t *testing.T) {
	ctx := context.Background()
	env := clusterEnv("d")
	seed(t, env, "d")
	opts := RestoreOptions{Version: "0.2.0"}
	opts.defaults()
	safety := func(t *testing.T, edit func(b *Bundle)) []byte {
		t.Helper()
		cur, err := collectRaw(ctx, env, opts)
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			edit(cur)
		}
		var buf bytes.Buffer
		if _, err := Write(&buf, cur, 0, testPass(t, pass1)); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	// A safety backup that passes the checks gets its counts.
	b, err := OpenSafety(bytes.NewReader(safety(t, nil)), testPass(t, pass1))
	if err != nil || len(b.Problems) != 0 || b.Manifest.Counts.Users != 2 {
		t.Fatalf("clean safety: %v, %v", b.Problems, err)
	}
	// A newer format is refused even in a safety backup.
	newer := safety(t, func(b *Bundle) { b.Parts[PartStats] = map[string][]byte{stats.DataKey: []byte(`{"version":99}`)} })
	if _, err := OpenSafety(bytes.NewReader(newer), testPass(t, pass1)); !errors.Is(err, ErrNewer) || !strings.Contains(err.Error(), "statistics") {
		t.Fatalf("newer stats: %v", err)
	}
	// The source fails after the end of the file.
	if _, err := Open(&eofThenErr{r: bytes.NewReader(safety(t, nil))}, testPass(t, pass1)); !errors.Is(err, errBoom) {
		t.Fatalf("trailing read: %v", err)
	}

	good, err := Collect(ctx, env, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		edit func(p map[string]map[string][]byte)
		want error
		msg  string
	}{
		"keys":         {func(p map[string]map[string][]byte) { p[PartKeys][store.DataKeyTOTP] = []byte("short") }, store.ErrCorrupt, "keys:"},
		"assistant":    {func(p map[string]map[string][]byte) { p[PartAI]["config"] = []byte("{") }, store.ErrIntegrity, "assistant settings"},
		"usage":        {func(p map[string]map[string][]byte) { p[PartAIUsage] = map[string][]byte{"usage": []byte("x")} }, nil, "assistant usage:"},
		"settings key": {func(p map[string]map[string][]byte) { p[PartSettings] = map[string][]byte{"other": []byte("{}")} }, ErrInvalid, "settings part"},
		"settings newer": {func(p map[string]map[string][]byte) {
			p[PartSettings] = map[string][]byte{settingsKey: []byte(`{"version":99}`)}
		}, ErrNewer, "or later"},
		"settings broken": {func(p map[string]map[string][]byte) { p[PartSettings] = map[string][]byte{settingsKey: []byte("{")} }, nil, "settings:"},
	} {
		t.Run(name, func(t *testing.T) {
			p := map[string]map[string][]byte{}
			for k, v := range good.Parts {
				p[k] = map[string][]byte{}
				for kk, vv := range v {
					p[k][kk] = vv
				}
			}
			c.edit(p)
			_, err := check(&Bundle{Manifest: good.Manifest, Parts: p})
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) || !strings.Contains(err.Error(), c.msg) {
				t.Fatalf("err %v, want %v %q", err, c.want, c.msg)
			}
		})
	}
}

func TestX25519Branches(t *testing.T) {
	// More distinct recipients than a file takes.
	var keys []string
	for range maxRecipients + 1 {
		id, err := GenerateIdentity()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, id.Recipient().String())
	}
	if _, err := ParseRecipients(strings.Join(keys, ",")); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("too many recipients: %v", err)
	}

	// Identity files: too large, too many keys, a line past the scanner.
	var ids []string
	for range maxRecipients + 1 {
		id, _ := GenerateIdentity()
		ids = append(ids, id.String())
	}
	for name, c := range map[string]struct{ in, msg string }{
		"too large": {strings.Repeat("#"+strings.Repeat("x", 1000)+"\n", 70), "too large"},
		"too many":  {strings.Join(ids, "\n"), "at most"},
		"long line": {strings.Repeat("x", maxIdentityFile+1), "cannot be read"},
	} {
		if _, err := ParseIdentities(strings.NewReader(c.in)); err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Key generation failing.
	orig := genX25519
	genX25519 = func() (*ecdh.PrivateKey, error) { return nil, errBoom }
	_, gerr := GenerateIdentity()
	id, _ := ParseIdentity(ids[0])
	_, werr := id.Recipient().wrap(make([]byte, 32))
	genX25519 = orig
	if !errors.Is(gerr, errBoom) || !errors.Is(werr, errBoom) {
		t.Fatalf("generate %v, wrap %v", gerr, werr)
	}

	// A recipient of low order (only constructible inside the package).
	low, err := ecdh.X25519().NewPublicKey(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&X25519Recipient{pub: low}).wrap(make([]byte, 32)); err == nil {
		t.Fatal("wrapped to a low-order point")
	}

	// unwrap: another kind, a malformed stanza, a share of low order.
	if _, err := id.unwrap(stanza{Type: "passphrase"}); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("other kind: %v", err)
	}
	if _, err := id.unwrap(stanza{Type: x25519Type}); !errors.Is(err, ErrTampered) {
		t.Fatalf("malformed: %v", err)
	}
	zero := stanza{Type: x25519Type, Share: make([]byte, 32), Key: make([]byte, fileKeySize+tagSize)}
	if _, err := id.unwrap(zero); !errors.Is(err, ErrTampered) {
		t.Fatalf("low-order share: %v", err)
	}
	if _, err := (Identities{id}).unwrap(zero); !errors.Is(err, ErrTampered) {
		t.Fatalf("identities: %v", err)
	}
	if _, err := Track(Identities{id}).unwrap(zero); !errors.Is(err, ErrTampered) {
		t.Fatalf("tracked: %v", err)
	}
}
