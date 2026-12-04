package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// testPass is a passphrase with cheap argon2id parameters.
func testPass(t *testing.T, p string) *Passphrase {
	t.Helper()
	pp, err := NewPassphrase(p)
	if err != nil {
		t.Fatal(err)
	}
	pp.time, pp.memKiB = 1, minArgonMemKiB
	return pp
}

const pass1 = "correct horse battery staple"

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// seeded describes what seed wrote.
type seeded struct {
	keys  *store.Keys
	users *store.UserStore
	conv  string // the conversation ID
}

// seed fills env like a running k9w would: keys (integrity migrated), an
// admin and a viewer, an API key, a remote cluster, statistics, usage, one
// conversation and, in local mode, a settings file.
func seed(t *testing.T, env *Env, tag string) seeded {
	t.Helper()
	ctx := context.Background()
	kb := env.Backends[PartKeys]
	keys, err := store.LoadOrCreateKeys(ctx, kb)
	if err != nil {
		t.Fatal(err)
	}
	us, err := store.NewUserStoreWithKeys(env.Backends[PartUsers], keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := us.FinishIntegrityMigration(ctx, kb); err != nil {
		t.Fatal(err)
	}
	for _, u := range []store.User{
		{Username: "admin-" + tag, PasswordHash: "hash", Groups: []string{"k9w:super-admin"}},
		{Username: "bob", PasswordHash: "hash-" + tag, Groups: []string{"k9w:viewer"}},
	} {
		if err := us.Create(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	sealed, err := store.Seal(keys.AI, []byte("provider\x00openai"), []byte("sk-"+tag+"-0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, env.Backends[PartAI], map[string][]byte{"key.openai": sealed})
	cs, err := clusters.NewStore(env.Backends[PartClusters], keys.TOTP, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Create(ctx, clusters.Stored{ID: "remote-" + tag, DisplayName: "Remote " + tag, CreatedAt: t0, UpdatedAt: t0,
		Creds: clusters.Credentials{Server: "https://10.1.2.3:6443", Token: "token-" + tag}}); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"version":1,"since":1764669600,"hours":[],"days":[]}`)
	if env.Mode == ModeCluster {
		if raw, err = stats.ForSecret(raw); err != nil {
			t.Fatal(err)
		}
	}
	put(t, env.Backends[PartStats], map[string][]byte{stats.DataKey: raw})
	id := "0123456789abcdef0123456789abcde" + tag[:1]
	put(t, env.Backends[convPrefix+strconv.Itoa(shardOf(id))], map[string][]byte{id: convEntry(t, keys.Conv, id, "bob")})
	if env.Mode == ModeLocal {
		st := settings.NewStore(filepath.Join(env.Dir, settings.FileName))
		st.SetIntegrity(keys.Integrity, false)
		if _, err := st.Update(func(f *settings.File) error { f.Values["feature-exec"] = "true"; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return seeded{keys: keys, users: us, conv: id}
}

func shardOf(id string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return int(h.Sum32() % uint32(store.ConvShards))
}

// convEntry is a stored conversation entry as internal/ai writes it.
func convEntry(t *testing.T, key []byte, id, owner string) []byte {
	t.Helper()
	sum, err := store.Seal(key, []byte("k9w/conv/v1\x00summary\x00"+id+"\x00"+owner+"\x00"), []byte(`{"t":"title","m":"model"}`))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := json.Marshal(map[string]any{"o": owner, "k": "k", "l": t0.Unix(), "q": 1, "r": "r1", "s": sum, "b": 3})
	out := binary.BigEndian.AppendUint32(nil, uint32(len(m)))
	out = append(out, m...)
	return append(out, 1, 2, 3)
}

func put(t *testing.T, b store.Backend, data map[string][]byte) {
	t.Helper()
	ctx := context.Background()
	s, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, s, data); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, b store.Backend) map[string][]byte {
	t.Helper()
	s, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s.Data
}

func localEnv(t *testing.T) *Env {
	t.Helper()
	dir := t.TempDir()
	env, err := LocalEnv(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	env.ExternalURL = "http://localhost:8080"
	return env
}

func clusterEnv(ns string) *Env {
	env := MemoryEnv(ModeCluster, ns)
	env.ExternalURL = "https://k9w." + ns + ".example"
	return env
}

func export(t *testing.T, env *Env, opts ExportOptions) ([]byte, *ExportResult) {
	t.Helper()
	var buf bytes.Buffer
	opts.Version = "0.2.0"
	opts.Now = func() time.Time { return t0 }
	res, err := Export(context.Background(), env, &buf, opts, testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), res
}

func open(t *testing.T, b []byte) *Bundle {
	t.Helper()
	bd, err := Open(bytes.NewReader(b), testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	return bd
}

// memSafety collects the safety backup in memory.
type memSafety struct {
	buf bytes.Buffer
}

func (m *memSafety) open() (io.WriteCloser, string, error) { return nopWC{&m.buf}, "memory", nil }

type nopWC struct{ io.Writer }

func (nopWC) Close() error { return nil }

func restoreOpts(t *testing.T, s *memSafety, al audit.Auditor) RestoreOptions {
	return RestoreOptions{
		Recipient: testPass(t, pass1), Safety: s.open, Version: "0.2.0", Audit: al,
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
}

type recAudit struct {
	mu sync.Mutex
	ev []audit.Event
}

func (r *recAudit) Record(e audit.Event) { r.mu.Lock(); r.ev = append(r.ev, e); r.mu.Unlock() }

// restoredUsers opens the users of env with the keys of env, as a server that
// starts after the restore would.
func restoredUsers(t *testing.T, env *Env) (*store.UserStore, *store.Keys, *[]string) {
	t.Helper()
	keys, err := store.LoadOrCreateKeys(context.Background(), env.Backends[PartKeys])
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	us, err := store.NewUserStoreWithKeys(env.Backends[PartUsers], keys, func(n string) { bad = append(bad, n) })
	if err != nil {
		t.Fatal(err)
	}
	return us, keys, &bad
}

func TestRoundTripLocalToLocal(t *testing.T) {
	src := localEnv(t)
	sd := seed(t, src, "a")
	file, res := export(t, src, ExportOptions{Conversations: true})
	if !bytes.HasPrefix(file, magic[:]) {
		t.Fatal("no magic")
	}
	if c := res.Manifest.Counts; c.Users != 2 || c.Admins != 1 || c.Clusters != 1 || c.Conversations != 1 || c.AIKeys != 1 {
		t.Fatalf("counts %+v", c)
	}
	b := open(t, file)
	if b.FileSHA256 != res.SHA256 {
		t.Fatalf("file sha %s, export said %s", b.FileSHA256, res.SHA256)
	}
	for _, p := range []string{PartKeys, PartUsers, PartAI, PartClusters, PartStats, PartSettings} {
		if _, ok := b.Parts[p]; !ok {
			t.Errorf("part %s missing", p)
		}
	}

	dst := localEnv(t)
	seed(t, dst, "b")
	pv, err := MakePreview(context.Background(), b, dst, PreviewOptions{Version: "0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Backup.Users != 2 || pv.Current.Users != 2 || pv.Confirm != "restore" {
		t.Fatalf("preview %+v", pv)
	}
	var s memSafety
	al := &recAudit{}
	r, err := Restore(context.Background(), b, dst, restoreOpts(t, &s, al))
	if err != nil {
		t.Fatal(err)
	}
	if !r.LockReleased || r.Written[len(r.Written)-1] != PartKeys {
		t.Fatalf("result %+v", r)
	}
	us, keys, bad := restoredUsers(t, dst)
	if !bytes.Equal(keys.Integrity, sd.keys.Integrity) || !bytes.Equal(keys.Session[0], sd.keys.Session[0]) {
		t.Fatal("the keys were not restored")
	}
	list, err := us.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Username != "admin-a" || list[0].Disabled || len(*bad) > 0 {
		t.Fatalf("users %+v bad %v", list, *bad)
	}
	if _, err := os.Stat(filepath.Join(dst.Dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	st := settings.NewStore(filepath.Join(dst.Dir, settings.FileName))
	st.SetIntegrity(keys.Integrity, false)
	f, err := st.Load()
	if err != nil || f.Values["feature-exec"] != "true" {
		t.Fatalf("settings %v %v", f, err)
	}
	cs, _ := clusters.NewStore(dst.Backends[PartClusters], keys.TOTP, nil)
	cl, _ := cs.Load(context.Background())
	if len(cl) != 1 || cl[0].ID != "remote-a" || cl[0].Creds.Token != "token-a" {
		t.Fatalf("clusters %+v", cl)
	}
	if n := countConv(t, dst); n != 1 {
		t.Fatalf("%d conversations", n)
	}
	if d := load(t, dst.Backends[PartKeys]); d[store.KeyRestoreLock] != nil || string(d[store.KeyRestoreID]) != r.RestoreID {
		t.Fatalf("keys after: lock %q id %q", d[store.KeyRestoreLock], d[store.KeyRestoreID])
	}
	if len(al.ev) != 1 || al.ev[0].Action != audit.BackupRestore || al.ev[0].Outcome != audit.Success || !strings.Contains(al.ev[0].Detail, "sha256="+b.FileSHA256[:16]+" ") {
		t.Fatalf("audit %+v", al.ev)
	}
	for _, e := range []string{"users.json", "users.keys.json", "settings.json"} {
		if st, _ := os.Stat(filepath.Join(dst.Dir, e)); st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", e, st.Mode())
		}
	}
}

// ownerTomb names an owner in a shard's deletion markers, as internal/ai does.
func ownerTomb(owner string) string {
	h := sha256.Sum256([]byte("k9w-conv-owner\x00" + owner))
	return base64.RawURLEncoding.EncodeToString(h[:12])
}

// The deletion markers ("deleted") of a shard travel with its conversations:
// a restore writes the backup's markers and drops the installation's.
func TestDeletionMarkersAreRestoredWithTheirShard(t *testing.T) {
	ctx := context.Background()
	src := localEnv(t)
	sd := seed(t, src, "a")
	shard := convPrefix + strconv.Itoa(shardOf(sd.conv))
	srcMarks := mustJSON(t, map[string]int64{ownerTomb("carol"): t0.UnixMilli()})
	d := load(t, src.Backends[shard])
	d["deleted"] = srcMarks
	put(t, src.Backends[shard], d)

	file, res := export(t, src, ExportOptions{Conversations: true})
	if res.Manifest.Counts.Conversations != 1 {
		t.Fatalf("the markers were counted as a conversation: %+v", res.Manifest.Counts)
	}
	b := open(t, file)

	dst := clusterEnv("b")
	seed(t, dst, "b")
	// The target deleted bob's conversations after the backup was made.
	put(t, dst.Backends[shard], map[string][]byte{"deleted": mustJSON(t, map[string]int64{ownerTomb("bob"): t0.Add(time.Hour).UnixMilli()})})
	var s memSafety
	if _, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil)); err != nil {
		t.Fatal(err)
	}
	got := load(t, dst.Backends[shard])
	if !bytes.Equal(got["deleted"], srcMarks) || got[sd.conv] == nil {
		t.Fatalf("shard after the restore: %q, conversation kept %v", got["deleted"], got[sd.conv] != nil)
	}
	// The safety backup kept the target's markers.
	sb, err := Open(bytes.NewReader(s.buf.Bytes()), testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sb.Parts[shard]["deleted"]), ownerTomb("bob")) {
		t.Fatalf("safety backup markers %q", sb.Parts[shard]["deleted"])
	}

	// Unreadable markers are refused before anything is written.
	d = load(t, src.Backends[shard])
	d["deleted"] = []byte("not json")
	put(t, src.Backends[shard], d)
	var buf bytes.Buffer
	if _, err := Export(ctx, src, &buf, ExportOptions{Conversations: true, Version: "0.2.0", Now: func() time.Time { return t0 }}, testPass(t, pass1)); err == nil || !strings.Contains(err.Error(), "deletion markers") {
		t.Fatalf("export of unreadable markers: %v", err)
	}
}

func countConv(t *testing.T, env *Env) int {
	n := 0
	for i := range store.ConvShards {
		n += len(load(t, env.Backends[convPrefix+strconv.Itoa(i)]))
	}
	return n
}

func TestWrongPassphrase(t *testing.T) {
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	_, err := Open(bytes.NewReader(file), testPass(t, "another passphrase, long enough"))
	if !errors.Is(err, ErrPassphrase) {
		t.Fatalf("err %v", err)
	}
	if _, err := NewPassphrase("too short"); !errors.Is(err, ErrWeakPass) {
		t.Fatalf("short passphrase: %v", err)
	}
	if _, err := Open(strings.NewReader("hello, not a backup at all"), testPass(t, pass1)); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("not a backup: %v", err)
	}
}

// smallChunks writes the bundle with 512-byte chunks and returns the file and
// where the body starts.
func smallChunks(t *testing.T) ([]byte, int, int) {
	t.Helper()
	src := clusterEnv("a")
	seed(t, src, "a")
	b, err := Collect(context.Background(), src, ExportOptions{Version: "0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	const chunk = 512
	if _, err := Write(&buf, b, chunk, testPass(t, pass1)); err != nil {
		t.Fatal(err)
	}
	file := buf.Bytes()
	body := 13 + int(binary.BigEndian.Uint32(file[9:13]))
	return file, body, chunk + tagSize
}

func TestTamperedFiles(t *testing.T) {
	file, body, ct := smallChunks(t)
	if (len(file)-body)/ct < 4 {
		t.Fatalf("want several chunks, have %d bytes of body", len(file)-body)
	}
	cases := map[string]struct {
		mutate func([]byte) []byte
		want   error
	}{
		"bit flipped in a chunk": {func(f []byte) []byte { f[body+ct+5] ^= 1; return f }, ErrTampered},
		"bit flipped in the header": {func(f []byte) []byte {
			i := bytes.Index(f, []byte(`"chunkSize":512`))
			f[i+len(`"chunkSize":5`)] = '3' // 532: still valid JSON
			return f
		}, ErrTampered},
		"chunks swapped": {func(f []byte) []byte {
			a, b := slices.Clone(f[body:body+ct]), slices.Clone(f[body+ct:body+2*ct])
			copy(f[body:], b)
			copy(f[body+ct:], a)
			return f
		}, ErrTampered},
		"chunk dropped":     {func(f []byte) []byte { return append(f[:body+ct:body+ct], f[body+2*ct:]...) }, ErrTampered},
		"cut after a chunk": {func(f []byte) []byte { return f[:body+2*ct] }, ErrTruncated},
		// A partial chunk cannot be told apart from a changed one.
		"cut inside a chunk": {func(f []byte) []byte { return f[:body+2*ct+100] }, ErrTampered},
		"cut in the header":  {func(f []byte) []byte { return f[:body-3] }, ErrTruncated},
		"data appended":      {func(f []byte) []byte { return append(f, 0) }, ErrTampered},
		"last chunk removed": {func(f []byte) []byte {
			n := (len(f) - body) / ct * ct
			if n == len(f)-body {
				n -= ct
			}
			return f[:body+n]
		}, ErrTruncated},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := c.mutate(slices.Clone(file))
			_, err := Open(bytes.NewReader(f), testPass(t, pass1))
			if !errors.Is(err, c.want) {
				t.Fatalf("err %v, want %v", err, c.want)
			}
		})
	}
	if _, err := Open(bytes.NewReader(file), testPass(t, pass1)); err != nil {
		t.Fatalf("the original: %v", err)
	}
}

// rawArchive encrypts tar entries as they are given.
func rawArchive(t *testing.T, entries ...[2][]byte) []byte {
	t.Helper()
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: string(e[0]), Mode: 0o600, Size: int64(len(e[1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(e[1])
	}
	_ = tw.Close()
	var out bytes.Buffer
	w, err := Encrypt(&out, testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(tb.Bytes())
	_ = w.Close()
	return out.Bytes()
}

// entriesOf returns the tar entries of a bundle, in order, after edit changed
// the bundle.
func entriesOf(t *testing.T, edit func(b *Bundle)) [][2][]byte {
	t.Helper()
	src := clusterEnv("a")
	seed(t, src, "a")
	b, err := Collect(context.Background(), src, ExportOptions{Version: "0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(b)
	}
	var tb bytes.Buffer
	if err := writeArchive(&tb, b); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&tb)
	var out [][2][]byte
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		body, _ := io.ReadAll(tr)
		out = append(out, [2][]byte{[]byte(h.Name), body})
	}
	return out
}

func TestContentChecks(t *testing.T) {
	t.Run("missing required part", func(t *testing.T) {
		e := entriesOf(t, func(b *Bundle) { delete(b.Parts, PartClusters) })
		_, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
		if !errors.Is(err, ErrIncomplete) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("sha256 mismatch", func(t *testing.T) {
		e := entriesOf(t, nil)
		for i := range e {
			if string(e[i][0]) == "parts/users.json" {
				e[i][1] = bytes.Replace(e[i][1], []byte(`{"`), []byte(`{ "`), 1)
			}
		}
		_, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("entry not in the manifest", func(t *testing.T) {
		e := append(entriesOf(t, nil), [2][]byte{[]byte("parts/extra.json"), []byte("{}")})
		if _, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("entry of the manifest missing", func(t *testing.T) {
		e := entriesOf(t, nil)
		e = slices.DeleteFunc(e, func(x [2][]byte) bool { return string(x[0]) == "parts/stats.json" })
		if _, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("newer part schema refused", func(t *testing.T) {
		e := entriesOf(t, nil)
		var m Manifest
		_ = json.Unmarshal(e[0][1], &m)
		for i := range m.Parts {
			if m.Parts[i].Name == PartUsers {
				m.Parts[i].Schema = 99
			}
		}
		m.K9WVersion = "9.9.0"
		e[0][1], _ = json.Marshal(m)
		_, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
		if !errors.Is(err, ErrNewer) || !strings.Contains(err.Error(), "9.9.0") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("newer record format refused", func(t *testing.T) {
		e := entriesOf(t, func(b *Bundle) {
			var u map[string]any
			_ = json.Unmarshal(b.Parts[PartUsers]["bob"], &u)
			u["schema"] = 7
			b.Parts[PartUsers]["bob"], _ = json.Marshal(u)
			b.Manifest.K9WVersion = "3.0.0"
		})
		_, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
		if !errors.Is(err, ErrNewer) || !strings.Contains(err.Error(), "3.0.0") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("record changed after signing", func(t *testing.T) {
		e := entriesOf(t, func(b *Bundle) {
			b.Parts[PartUsers]["bob"] = bytes.Replace(b.Parts[PartUsers]["bob"], []byte("k9w:viewer"), []byte("k9w:super-admin"), 1)
		})
		_, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
		if !errors.Is(err, store.ErrIntegrity) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("cluster credentials from another key", func(t *testing.T) {
		e := entriesOf(t, func(b *Bundle) {
			k := slices.Clone(b.Parts[PartKeys]["totp-key"])
			k[0] ^= 1
			b.Parts[PartKeys]["totp-key"] = k
		})
		if _, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1)); err == nil || !strings.Contains(err.Error(), "clusters") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("newer manifest format", func(t *testing.T) {
		e := entriesOf(t, nil)
		e[0][1] = bytes.Replace(e[0][1], []byte(`"schema": 1`), []byte(`"schema": 2`), 1)
		if _, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1)); !errors.Is(err, ErrNewer) {
			t.Fatalf("err %v", err)
		}
	})
}

// The manifest decoder is strict like the header's: a field this build does not
// know is refused (nothing outside the struct, so outside the origin MAC,
// travels in a manifest), except in a manifest of a newer format, which is
// refused as newer. Manifests of older writers (without the later fields) read.
func TestManifestIsStrict(t *testing.T) {
	edit := func(t *testing.T, f func(m map[string]any)) [][2][]byte {
		t.Helper()
		e := entriesOf(t, nil)
		var m map[string]any
		if err := json.Unmarshal(e[0][1], &m); err != nil {
			t.Fatal(err)
		}
		f(m)
		e[0][1], _ = json.Marshal(m)
		return e
	}
	open := func(e [][2][]byte) (*Bundle, error) {
		return Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
	}
	t.Run("unknown field", func(t *testing.T) {
		_, err := open(edit(t, func(m map[string]any) { m["hidden"] = "x" }))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("unknown field of a part", func(t *testing.T) {
		_, err := open(edit(t, func(m map[string]any) { m["parts"].([]any)[0].(map[string]any)["hidden"] = true }))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("unknown field of a newer manifest is newer", func(t *testing.T) {
		_, err := open(edit(t, func(m map[string]any) { m["schema"] = 2; m["hidden"] = "x" }))
		if !errors.Is(err, ErrNewer) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("a manifest without the later fields reads", func(t *testing.T) {
		// The fields added since the first format: origin, installation, safety.
		b, err := open(edit(t, func(m map[string]any) {
			delete(m, "origin")
			delete(m, "installation")
			delete(m, "safety")
		}))
		if err != nil {
			t.Fatal(err)
		}
		if b.Manifest.Origin != "" || b.Manifest.Installation != "" {
			t.Fatalf("manifest %+v", b.Manifest)
		}
	})
	t.Run("a manifest as written now reads", func(t *testing.T) {
		if _, err := open(entriesOf(t, nil)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOlderSchemaIsMigrated(t *testing.T) {
	// Records as k9w wrote them before passkeys and record versions: no
	// "schema", no "ver"; the manifest names the users part format 1.
	e := entriesOf(t, func(b *Bundle) {
		key, _ := store.IntegrityKeyOf(b.Parts[PartKeys])
		for name, raw := range b.Parts[PartUsers] {
			var u map[string]any
			_ = json.Unmarshal(raw, &u)
			delete(u, "ver")
			delete(u, "schema")
			delete(u, "mac")
			delete(u, "id")
			// Signed the way that release signed: the same canonical JSON.
			var su store.User
			bb, _ := json.Marshal(u)
			_ = json.Unmarshal(bb, &su)
			b.Parts[PartUsers][name] = resign(t, key, su)
		}
	})
	var m Manifest
	_ = json.Unmarshal(e[0][1], &m)
	for i := range m.Parts {
		if m.Parts[i].Name == PartUsers {
			m.Parts[i].Schema = 1
		}
	}
	m.K9WVersion = "0.1.0"
	e[0][1], _ = json.Marshal(m)
	b, err := Open(bytes.NewReader(rawArchive(t, e...)), testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	dst := clusterEnv("b")
	seed(t, dst, "b")
	pv, err := MakePreview(context.Background(), b, dst, PreviewOptions{Version: "0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(pv.Warnings, func(w string) bool { return strings.Contains(w, "migrated") }) {
		t.Fatalf("no migration warning: %v", pv.Warnings)
	}
	var s memSafety
	if _, err := Restore(context.Background(), b, dst, restoreOpts(t, &s, nil)); err != nil {
		t.Fatal(err)
	}
	us, _, bad := restoredUsers(t, dst)
	u, err := us.Get(context.Background(), "bob")
	if err != nil || u.Disabled || len(*bad) > 0 || u.Ver == 0 {
		t.Fatalf("bob %+v %v bad %v", u, err, *bad)
	}
}

// resign signs u with key the way a signed store does.
func resign(t *testing.T, key []byte, u store.User) []byte {
	t.Helper()
	out, err := store.RestampUsers(map[string][]byte{u.Username: mustJSON(t, u)}, nil, key)
	if err != nil {
		t.Fatal(err)
	}
	return out[u.Username]
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRestoreRenumbersAboveAntiRollbackAndRaisesEpochs(t *testing.T) {
	ctx := context.Background()
	env := clusterEnv("a")
	sd := seed(t, env, "a")
	file, _ := export(t, env, ExportOptions{})
	// After the backup, bob changes a lot: the running store has seen a high
	// version and epoch.
	for range 5 {
		if _, err := sd.users.Update(ctx, "bob", func(u *store.User) error { u.SessionEpoch += 3; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	before, err := sd.users.Get(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	b := open(t, file)
	var s memSafety
	if _, err := Restore(ctx, b, env, restoreOpts(t, &s, nil)); err != nil {
		t.Fatal(err)
	}
	// The same store, which has seen the higher version, accepts the record.
	after, err := sd.users.Get(ctx, "bob")
	if err != nil || after.Disabled {
		t.Fatalf("the running store refused the restored record: %+v %v", after, err)
	}
	if after.Ver <= before.Ver {
		t.Fatalf("version %d not above %d", after.Ver, before.Ver)
	}
	if after.SessionEpoch <= before.SessionEpoch {
		t.Fatalf("epoch %d not above %d: sessions would survive", after.SessionEpoch, before.SessionEpoch)
	}
	// A user that only the backup has gets an epoch above its own.
	if after.PasswordHash != "hash-a" {
		t.Fatalf("not the backup's record: %+v", after)
	}
}

func TestSafetyBackupHoldsThePreviousState(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	dst := clusterEnv("b")
	seed(t, dst, "b")
	before := load(t, dst.Backends[PartUsers])
	var s memSafety
	r, err := Restore(ctx, open(t, file), dst, restoreOpts(t, &s, nil))
	if err != nil {
		t.Fatal(err)
	}
	if r.Safety != "memory" || r.SafetySHA256 == "" {
		t.Fatalf("result %+v", r)
	}
	sb := open(t, s.buf.Bytes())
	if !maps.EqualFunc(sb.Parts[PartUsers], before, bytes.Equal) {
		t.Fatal("the safety backup does not hold the users before the restore")
	}
	if _, ok := sb.Parts[PartKeys][store.KeyRestoreLock]; ok {
		t.Fatal("the safety backup holds the lock")
	}
	// It restores back.
	if _, err := Restore(ctx, sb, dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	us, _, bad := restoredUsers(t, dst)
	if _, err := us.Get(ctx, "admin-b"); err != nil || len(*bad) > 0 {
		t.Fatalf("after restoring the safety backup: %v %v", err, *bad)
	}
}

// failing makes Save fail for one backend.
type failing struct {
	store.Backend
	err error
}

func (f failing) Save(context.Context, store.Snapshot, map[string][]byte) error { return f.err }

func TestPartialFailureReportsWhatWasWritten(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	b := open(t, file)

	dst := clusterEnv("b")
	seed(t, dst, "b")
	dst.Backends[PartClusters] = failing{dst.Backends[PartClusters], errors.New("etcd is down")}
	al := &recAudit{}
	r, err := Restore(ctx, b, dst, restoreOpts(t, &memSafety{}, al))
	var pe *PartialError
	if !errors.As(err, &pe) || pe.Part != PartClusters || !slices.Equal(pe.Written, []string{PartUsers, PartAI}) {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(err.Error(), "users, ai") || !strings.Contains(err.Error(), "memory") {
		t.Fatalf("message %q", err)
	}
	if r.LockReleased {
		t.Fatal("a half-written state must stay locked")
	}
	if _, locked := store.ReadRestoreLock(load(t, dst.Backends[PartKeys])); !locked {
		t.Fatal("no lock")
	}
	if len(al.ev) != 1 || al.ev[0].Outcome != audit.Failure {
		t.Fatalf("audit %+v", al.ev)
	}
	if had, err := Unlock(ctx, dst); !had || err != nil {
		t.Fatalf("unlock %v %v", had, err)
	}

	// Failing on the first part writes nothing and lets go of the lock.
	dst2 := clusterEnv("c")
	seed(t, dst2, "c")
	users := load(t, dst2.Backends[PartUsers])
	dst2.Backends[PartUsers] = failing{dst2.Backends[PartUsers], errors.New("forbidden")}
	r, err = Restore(ctx, b, dst2, restoreOpts(t, &memSafety{}, nil))
	if !errors.As(err, &pe) || len(pe.Written) != 0 || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err %v", err)
	}
	if !r.LockReleased {
		t.Fatal("lock kept")
	}
	if !maps.EqualFunc(load(t, dst2.Backends[PartUsers]), users, bytes.Equal) {
		t.Fatal("users changed")
	}
}

func TestLockRefusesASecondRestore(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	dst := clusterEnv("b")
	seed(t, dst, "b")
	// Another host took it; even if that host's clock is well behind ours (an
	// absolute expiry would be over), the lock stands within the margin.
	other := store.RestoreLock{ID: "other", TTLSeconds: 60, At: time.Now().Add(-3 * time.Minute), By: "alice"}
	if err := takeLock(ctx, dst.Backends[PartKeys], other, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err := Restore(ctx, open(t, file), dst, restoreOpts(t, &memSafety{}, nil))
	if !errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "alice") {
		t.Fatalf("err %v", err)
	}
	// An abandoned lock (past TTL and the clock margin) does not stop anyone.
	if err := releaseLock(ctx, dst.Backends[PartKeys], ""); err != nil {
		t.Fatal(err)
	}
	old := store.RestoreLock{ID: "old", TTLSeconds: 60, At: time.Now().Add(-time.Minute - store.LockSkew - time.Second)}
	if err := takeLock(ctx, dst.Backends[PartKeys], old, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, open(t, file), dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
}

// The manifest names the installation; the preview tells a backup of this
// installation from one of another (and warns); a restore keeps the target's
// installation ID.
func TestInstallationID(t *testing.T) {
	ctx := context.Background()
	a := clusterEnv("a")
	seed(t, a, "a")
	idA := store.InstallationID(load(t, a.Backends[PartKeys]))
	if idA == "" {
		t.Fatal("no installation ID at the first start")
	}
	file, res := export(t, a, ExportOptions{})
	if res.Manifest.Installation != idA {
		t.Fatalf("manifest installation %q, want %q", res.Manifest.Installation, idA)
	}
	b := open(t, file)

	pv, err := MakePreview(ctx, b, a, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !pv.SameInstallation || slices.ContainsFunc(pv.Warnings, func(w string) bool { return strings.Contains(w, "another installation") }) {
		t.Fatalf("same installation: %v %v", pv.SameInstallation, pv.Warnings)
	}

	c := clusterEnv("c")
	seed(t, c, "c")
	idC := store.InstallationID(load(t, c.Backends[PartKeys]))
	pv, err = MakePreview(ctx, b, c, PreviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if pv.SameInstallation || !slices.ContainsFunc(pv.Warnings, func(w string) bool { return strings.Contains(w, "another installation") }) {
		t.Fatalf("another installation: %v %v", pv.SameInstallation, pv.Warnings)
	}
	if _, err := Restore(ctx, b, c, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	keys := load(t, c.Backends[PartKeys])
	if store.InstallationID(keys) != idC {
		t.Fatalf("the target took the backup's installation ID")
	}
	if !bytes.Equal(store.KeyOf(keys, store.DataKeyTOTP), store.KeyOf(load(t, a.Backends[PartKeys]), store.DataKeyTOTP)) {
		t.Fatal("the keys were not restored")
	}
}

// The installation ID is public: a backup that copies it, made with other
// keys, is not this installation's (run-3 F1). Neither is a backup without an
// origin MAC (an older k9w) nor one whose manifest was changed: both are
// shown as unproven, with the warning of another installation.
func TestCopiedInstallationIDIsNotAProof(t *testing.T) {
	ctx := context.Background()
	victim := clusterEnv("a")
	seed(t, victim, "a")
	id := store.InstallationID(load(t, victim.Backends[PartKeys]))
	planter := clusterEnv("b")
	seed(t, planter, "b")
	keys := load(t, planter.Backends[PartKeys])
	keys[store.KeyInstallation] = []byte(id)
	put(t, planter.Backends[PartKeys], keys)

	unproven := func(what string, b *Bundle) {
		t.Helper()
		pv, err := MakePreview(ctx, b, victim, PreviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if pv.SameInstallation || !pv.OriginUnproven || !slices.ContainsFunc(pv.Warnings, func(w string) bool {
			return strings.HasPrefix(w, "This backup comes from an installation k9w cannot prove is this one")
		}) {
			t.Fatalf("%s: same %v, unproven %v, %q", what, pv.SameInstallation, pv.OriginUnproven, pv.Warnings)
		}
	}
	file, res := export(t, planter, ExportOptions{})
	if res.Manifest.Installation != id || res.Manifest.Origin == "" {
		t.Fatalf("manifest %q origin %q", res.Manifest.Installation, res.Manifest.Origin)
	}
	unproven("planted", open(t, file))

	file, _ = export(t, victim, ExportOptions{})
	b := open(t, file)
	pv, err := MakePreview(ctx, b, victim, PreviewOptions{})
	if err != nil || !pv.SameInstallation || pv.OriginUnproven {
		t.Fatalf("own backup: %v %v %v", err, pv.SameInstallation, pv.OriginUnproven)
	}
	old := open(t, file)
	old.Manifest.Origin = ""
	unproven("no origin MAC", old)
	changed := open(t, file)
	changed.Manifest.Created = changed.Manifest.Created.Add(time.Second)
	unproven("changed manifest", changed)
}

// A safety backup of a damaged state fails Open's checks; OpenSafety lists the
// problems and lets it be restored as it was, without re-signing the record
// that does not verify.
func TestSafetyBackupOfADamagedStateRestoresWithForce(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	dst := clusterEnv("b")
	seed(t, dst, "b")
	// Someone changed bob's record in the store: its MAC no longer verifies.
	users := load(t, dst.Backends[PartUsers])
	var bob map[string]any
	if err := json.Unmarshal(users["bob"], &bob); err != nil {
		t.Fatal(err)
	}
	bob["groups"] = []string{"k9w:super-admin"}
	users["bob"] = mustJSON(t, bob)
	put(t, dst.Backends[PartUsers], users)

	var s memSafety
	if _, err := Restore(ctx, open(t, file), dst, restoreOpts(t, &s, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(bytes.NewReader(s.buf.Bytes()), testPass(t, pass1)); !errors.Is(err, store.ErrIntegrity) {
		t.Fatalf("Open of the damaged safety backup: %v", err)
	}
	sb, err := OpenSafety(bytes.NewReader(s.buf.Bytes()), testPass(t, pass1))
	if err != nil {
		t.Fatal(err)
	}
	if !sb.Manifest.Safety || len(sb.Problems) == 0 || !strings.Contains(sb.Problems[0], "bob") {
		t.Fatalf("safety %v problems %v", sb.Manifest.Safety, sb.Problems)
	}
	pv, err := MakePreview(ctx, sb, dst, PreviewOptions{})
	if err != nil || !pv.Safety || len(pv.Problems) == 0 {
		t.Fatalf("preview %+v %v", pv, err)
	}
	if _, err := Restore(ctx, sb, dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
	us, _, bad := restoredUsers(t, dst)
	if _, err := us.Get(ctx, "admin-b"); err != nil {
		t.Fatalf("admin-b: %v", err)
	}
	// bob is back as he was: still refused, not made valid by a new MAC.
	if got, err := us.Get(ctx, "bob"); err == nil && !got.Disabled && !slices.Contains(*bad, "bob") {
		t.Fatalf("the tampered record was re-signed: %+v", got)
	}

	// A regular backup cannot be forced.
	if _, err := OpenSafety(bytes.NewReader(file), testPass(t, pass1)); !errors.Is(err, ErrNotSafety) {
		t.Fatalf("OpenSafety of a regular backup: %v", err)
	}
}

// A write a replica made just before it saw the lock (during the settle wait)
// is in the safety backup: it is read after the wait.
func TestSafetyBackupIsTakenAfterTheSettleWait(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	dst := clusterEnv("b")
	sd := seed(t, dst, "b")
	var s memSafety
	opts := restoreOpts(t, &s, nil)
	waits := 0
	opts.Sleep = func(context.Context, time.Duration) error {
		waits++
		if waits == 1 {
			if err := sd.users.Create(ctx, store.User{Username: "late", PasswordHash: "h", Groups: []string{"k9w:viewer"}}); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	if _, err := Restore(ctx, open(t, file), dst, opts); err != nil {
		t.Fatal(err)
	}
	sb := open(t, s.buf.Bytes())
	if _, ok := sb.Parts[PartUsers]["late"]; !ok {
		t.Fatal("a write made during the settle wait is in neither the restored state nor the safety backup")
	}
}

// changing changes its data on the first n loads, like a replica writing.
type changing struct {
	*store.MemoryBackend
	mu sync.Mutex
	n  int
}

func (c *changing) Load(ctx context.Context) (store.Snapshot, error) {
	c.mu.Lock()
	if c.n > 0 {
		c.n--
		c.mu.Unlock()
		s, _ := c.MemoryBackend.Load(ctx)
		d := maps.Clone(s.Data)
		d["tick"] = []byte(strconv.Itoa(c.n))
		_ = c.MemoryBackend.Save(ctx, s, d)
	} else {
		c.mu.Unlock()
	}
	return c.MemoryBackend.Load(ctx)
}

func TestConsistentSnapshotReadsAgain(t *testing.T) {
	ctx := context.Background()
	env := clusterEnv("a")
	seed(t, env, "a")
	mb := env.Backends[PartStats].(*store.MemoryBackend)
	ch := &changing{MemoryBackend: mb, n: 2}
	env.Backends[PartStats] = ch
	snaps, err := snapshot(ctx, env, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if string(snaps[PartStats].Data["tick"]) != "0" {
		t.Fatalf("not the settled state: %q", snaps[PartStats].Data["tick"])
	}
	ch.n = 100
	if _, err := snapshot(ctx, env, func(string) bool { return true }); !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v", err)
	}
}

// The stored conversations are in a backup only when the admin includes
// them. A backup without them still replaces everything: the preview says the
// current ones are deleted, and the restore deletes them.
func TestConversationsAreOptIn(t *testing.T) {
	ctx := context.Background()
	t.Run("left out by default", func(t *testing.T) {
		src := clusterEnv("a")
		seed(t, src, "a")
		file, res := export(t, src, ExportOptions{})
		if res.Manifest.Conversations || res.Manifest.Counts.Conversations != 0 {
			t.Fatalf("manifest %+v", res.Manifest)
		}
		b := open(t, file)
		if b.Manifest.Conversations {
			t.Fatal("the manifest does not record the choice")
		}
		for name := range b.Parts {
			if isConv(name) {
				t.Fatalf("part %s in a backup without conversations", name)
			}
		}
		dst := clusterEnv("b")
		seed(t, dst, "b")
		if n := countConv(t, dst); n != 1 {
			t.Fatalf("%d conversations before the restore", n)
		}
		pv, err := MakePreview(ctx, b, dst, PreviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !pv.NoConversations || !slices.Contains(pv.Warnings, "Stored AI conversations: not in this backup; the current ones will be deleted.") {
			t.Fatalf("noConversations %v, warnings %v", pv.NoConversations, pv.Warnings)
		}
		if pv.Current.Conversations != 1 {
			t.Fatalf("current conversations %d", pv.Current.Conversations)
		}
		for _, p := range pv.Parts {
			if isConv(p.Name) && p.Action != "clear" {
				t.Fatalf("part %+v", p)
			}
		}
		if _, err := Restore(ctx, b, dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
			t.Fatal(err)
		}
		if n := countConv(t, dst); n != 0 {
			t.Fatalf("%d conversations left: a restore replaces everything", n)
		}
	})
	t.Run("included", func(t *testing.T) {
		src := clusterEnv("a")
		sd := seed(t, src, "a")
		file, res := export(t, src, ExportOptions{Conversations: true})
		if !res.Manifest.Conversations || res.Manifest.Counts.Conversations != 1 {
			t.Fatalf("manifest %+v", res.Manifest)
		}
		b := open(t, file)
		dst := clusterEnv("b")
		seed(t, dst, "b")
		pv, err := MakePreview(ctx, b, dst, PreviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if pv.NoConversations || slices.Contains(pv.Warnings, NoConversationsWarning) || pv.Backup.Conversations != 1 {
			t.Fatalf("noConversations %v, backup %d, warnings %v", pv.NoConversations, pv.Backup.Conversations, pv.Warnings)
		}
		if _, err := Restore(ctx, b, dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
			t.Fatal(err)
		}
		if n := countConv(t, dst); n != 1 {
			t.Fatalf("%d conversations after the restore", n)
		}
		shard := load(t, dst.Backends[convPrefix+strconv.Itoa(shardOf(sd.conv))])
		if _, ok := shard[sd.conv]; !ok {
			t.Fatal("the backup's conversation was not restored")
		}
	})
	t.Run("a manifest without them holds none", func(t *testing.T) {
		src := clusterEnv("a")
		seed(t, src, "a")
		file, _ := export(t, src, ExportOptions{Conversations: true})
		b := open(t, file)
		b.Manifest.Conversations = false
		if _, err := check(b); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "made without the conversations") {
			t.Fatalf("err %v", err)
		}
	})
}

func TestCrossEnvironment(t *testing.T) {
	ctx := context.Background()
	t.Run("local to cluster", func(t *testing.T) {
		src := localEnv(t)
		seed(t, src, "a")
		// A big plain stats.json, as local mode writes it.
		file, _ := export(t, src, ExportOptions{})
		b := open(t, file)
		dst := clusterEnv("k9w")
		seed(t, dst, "b")
		pv, err := MakePreview(ctx, b, dst, PreviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if pv.Confirm != "k9w" {
			t.Fatalf("confirm %q", pv.Confirm)
		}
		joined := strings.Join(pv.Warnings, "\n")
		for _, w := range []string{"external URL differs", "local mode and is restored in in-cluster", "settings.json"} {
			if !strings.Contains(joined, w) {
				t.Errorf("no warning %q in\n%s", w, joined)
			}
		}
		r, err := Restore(ctx, b, dst, restoreOpts(t, &memSafety{}, nil))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(r.Skipped, func(s string) bool { return strings.HasPrefix(s, PartSettings) }) {
			t.Fatalf("skipped %v", r.Skipped)
		}
		raw := load(t, dst.Backends[PartStats])[stats.DataKey]
		if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
			t.Fatal("the statistics are not stored compressed in the Secret")
		}
		us, _, bad := restoredUsers(t, dst)
		if u, err := us.Get(ctx, "admin-a"); err != nil || u.Disabled || len(*bad) > 0 {
			t.Fatalf("admin %+v %v %v", u, err, *bad)
		}
	})
	t.Run("cluster to local", func(t *testing.T) {
		src := clusterEnv("k9w")
		seed(t, src, "a")
		file, _ := export(t, src, ExportOptions{Conversations: true})
		dst := localEnv(t)
		seed(t, dst, "b")
		b := open(t, file)
		pv, err := MakePreview(ctx, b, dst, PreviewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(pv.Warnings, func(w string) bool { return strings.Contains(w, "settings saved in the admin console are removed") }) {
			t.Fatalf("warnings %v", pv.Warnings)
		}
		if _, err := Restore(ctx, b, dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dst.Dir, settings.FileName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("settings.json still there: %v", err)
		}
		us, keys, bad := restoredUsers(t, dst)
		if u, err := us.Get(ctx, "admin-a"); err != nil || u.Disabled || len(*bad) > 0 {
			t.Fatalf("admin %+v %v %v", u, err, *bad)
		}
		cs, _ := clusters.NewStore(dst.Backends[PartClusters], keys.TOTP, nil)
		if cl, _ := cs.Load(ctx); len(cl) != 1 || cl[0].ID != "remote-a" {
			t.Fatalf("clusters %+v", cl)
		}
		// The local server's own stats file reads the restored document.
		if _, err := stats.New(dst.Dir, nil, nil); err != nil {
			t.Fatal(err)
		}
		if n := countConv(t, dst); n != 1 {
			t.Fatalf("%d conversations", n)
		}
	})
	t.Run("cluster to cluster", func(t *testing.T) {
		src := clusterEnv("one")
		seed(t, src, "a")
		file, _ := export(t, src, ExportOptions{})
		dst := clusterEnv("two")
		if _, err := Restore(ctx, open(t, file), dst, restoreOpts(t, &memSafety{}, nil)); err != nil {
			t.Fatal(err)
		}
		us, _, bad := restoredUsers(t, dst)
		if l, err := us.List(ctx); err != nil || len(l) != 2 || len(*bad) > 0 {
			t.Fatalf("users %+v %v %v", l, err, *bad)
		}
	})
}

func TestExportRefusesADamagedState(t *testing.T) {
	env := clusterEnv("a")
	seed(t, env, "a")
	d := load(t, env.Backends[PartUsers])
	d["bob"] = bytes.Replace(d["bob"], []byte("k9w:viewer"), []byte("k9w:super-admin"), 1)
	put(t, env.Backends[PartUsers], d)
	var buf bytes.Buffer
	if _, err := Export(context.Background(), env, &buf, ExportOptions{}, testPass(t, pass1)); !errors.Is(err, store.ErrIntegrity) {
		t.Fatalf("err %v", err)
	}
	// A restore over it still works: the safety backup takes the state as is.
	src := clusterEnv("b")
	seed(t, src, "b")
	file, _ := export(t, src, ExportOptions{})
	if _, err := Restore(context.Background(), open(t, file), env, restoreOpts(t, &memSafety{}, nil)); err != nil {
		t.Fatal(err)
	}
}

func TestExportAudit(t *testing.T) {
	env := clusterEnv("ns1")
	seed(t, env, "a")
	al := &recAudit{}
	_, res := export(t, env, ExportOptions{Audit: al, By: "alice"})
	if len(al.ev) != 1 || al.ev[0].Action != audit.BackupExport || al.ev[0].User != "alice" || al.ev[0].Name != "ns1" || !strings.Contains(al.ev[0].Detail, res.SHA256) {
		t.Fatalf("audit %+v", al.ev)
	}
	if strings.Contains(al.ev[0].Detail, pass1) {
		t.Fatal("passphrase in the audit line")
	}
	// The audit line records the admin's choice about the conversations.
	if !strings.HasSuffix(al.ev[0].Detail, " conversations=excluded") {
		t.Fatalf("detail %q", al.ev[0].Detail)
	}
	_, _ = export(t, env, ExportOptions{Audit: al, By: "alice", Conversations: true})
	if len(al.ev) != 2 || !strings.HasSuffix(al.ev[1].Detail, " conversations=included") {
		t.Fatalf("audit %+v", al.ev)
	}
}

func TestReferenceValuesDiff(t *testing.T) {
	a := []byte("features:\n  exec: false\n  readOnly: true\nexternalURL: https://a\n")
	b := []byte("features:\n  exec: true\n  readOnly: true\nreplicaCount: 2\n")
	got := valuesDiff(a, b)
	want := []string{`externalURL: "https://a" -> (not set)`, "features.exec: false -> true", "replicaCount: (not set) -> 2"}
	if !slices.Equal(got, want) {
		t.Fatalf("diff %q", got)
	}
}

func TestEmptyBodyAndExactChunks(t *testing.T) {
	for _, n := range []int{0, 1, 511, 512, 513, 1024, 5000} {
		var buf bytes.Buffer
		w, err := encrypt(&buf, 512, testPass(t, pass1))
		if err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte{7}, n)
		_, _ = w.Write(data)
		_ = w.Close()
		r, err := Decrypt(bytes.NewReader(buf.Bytes()), testPass(t, pass1))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("n=%d: %v (%d bytes back)", n, err, len(got))
		}
	}
}

// hookBackend calls before ahead of each Save of its backend.
type hookBackend struct {
	store.Backend
	before func()
}

func (h hookBackend) Save(ctx context.Context, s store.Snapshot, data map[string][]byte) error {
	h.before()
	return h.Backend.Save(ctx, s, data)
}

// A restore re-checks its lock before every part: one that ran past LockFor,
// or whose lock was removed (k9w restore --unlock) or taken over, stops before
// its next write, as a restore that failed part way (run-3 hardening).
func TestRestoreStopsWhenItLosesTheLock(t *testing.T) {
	ctx := context.Background()
	src := clusterEnv("a")
	seed(t, src, "a")
	file, _ := export(t, src, ExportOptions{})
	for _, c := range []struct {
		name string
		lose func(clk *time.Time, dst *Env)
	}{
		{"expired", func(clk *time.Time, _ *Env) { *clk = clk.Add(DefaultLockFor) }},
		{"removed", func(_ *time.Time, dst *Env) {
			if _, err := Unlock(ctx, dst); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dst := clusterEnv("b")
			seed(t, dst, "b")
			clk := t0
			once := false
			users := dst.Backends[PartUsers]
			dst.Backends[PartUsers] = hookBackend{users, func() {
				if !once {
					once = true
					c.lose(&clk, dst)
				}
			}}
			keysBefore := load(t, dst.Backends[PartKeys])
			opts := restoreOpts(t, &memSafety{}, nil)
			opts.Now = func() time.Time { return clk }
			res, err := Restore(ctx, open(t, file), dst, opts)
			var pe *PartialError
			if !errors.Is(err, ErrLockLost) || !errors.As(err, &pe) || pe.Part != PartAI || !slices.Equal(pe.Written, []string{PartUsers}) {
				t.Fatalf("got %v (%+v)", err, res)
			}
			// The keys, written last, are untouched: no replica reloads into a mixed state.
			if keys := load(t, dst.Backends[PartKeys]); !bytes.Equal(store.KeyOf(keys, store.DataKeyTOTP), store.KeyOf(keysBefore, store.DataKeyTOTP)) || len(keys[store.KeyRestoreID]) != 0 {
				t.Fatal("the keys were written after the lock was lost")
			}
		})
	}
}
