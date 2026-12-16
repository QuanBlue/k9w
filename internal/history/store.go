package history

// The stored history: a pool of documents (Secrets k9w-history-0..7, files, or
// memory), each gzipped and, when k9w has keys, sealed. Several replicas write
// them, so every write is a compare-and-swap, and adding a version twice
// changes nothing.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	// dataKey is the key of a document in its store.
	dataKey       = "history"
	schemaVersion = 1
	// Schema is the stored history format version this build reads and writes.
	Schema = schemaVersion
	// maxStored is the largest document written, well below the 1 MiB an
	// object may have: the oldest versions are dropped until it fits.
	maxStored = 900 << 10
	// maxDecoded bounds what a stored document may expand to.
	maxDecoded = 32 << 20
	// MaxBody is the largest normalized object that is stored.
	MaxBody = 256 << 10
	// mergeWindow is how long after a change was seen by a watch the write of
	// an account that gives the same content is taken to be that change.
	mergeWindow = time.Minute
	loadTimeout = 10 * time.Second
)

// Version is one stored state of an object.
type Version struct {
	ID string `json:"id"`
	// T is when the change was seen, unix milliseconds.
	T int64 `json:"t"`
	// User is the k9w account that made the change; "" is outside k9w.
	User string `json:"u,omitempty"`
	// Via is the k9w action ("apply", "scale", "restore"...).
	Via string `json:"via,omitempty"`
	// Manager is the field manager of a change made outside k9w.
	Manager string `json:"m,omitempty"`
	UID     string `json:"uid,omitempty"`
	RV      string `json:"rv,omitempty"`
	Hash    string `json:"h"`
	// Body is the normalized object as JSON; "" when it was too large.
	Body string `json:"b,omitempty"`
	// Baseline is the state before the first recorded change, not a change.
	Baseline bool `json:"base,omitempty"`
}

type document struct {
	Version int                   `json:"version"`
	Objects map[string][]*Version `json:"objects"`
}

func emptyDocument() *document {
	return &document{Version: schemaVersion, Objects: map[string][]*Version{}}
}

// entry is a version to add.
type entry struct {
	key  string
	v    Version
	prev *Version // the state before, when it is known
	// noop: the account's write left the object as k9w already knew it, so it
	// only names the author of a change the watch has stored.
	noop bool
}

// errNewer: a newer version wrote the document; this one leaves it alone.
var errNewer = errors.New("history: the stored history was written by a newer k9w")

type docStore struct {
	shards []store.Backend
	key    []byte // seals the documents; nil keeps them readable
	keep   time.Duration
	max    int
	now    func() time.Time
	log    *slog.Logger
}

func (s *docStore) shard(key string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % uint32(len(s.shards)))
}

func aad(i int) []byte { return []byte("k9w-history:" + strconv.Itoa(i)) }

func (s *docStore) decode(i int, raw []byte) (*document, error) {
	d := emptyDocument()
	if len(raw) == 0 {
		return d, nil
	}
	if s.key != nil {
		var err error
		if raw, err = store.Open(s.key, aad(i), raw); err != nil {
			return nil, err
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	plain, err := io.ReadAll(io.LimitReader(zr, maxDecoded+1))
	if err != nil {
		return nil, err
	}
	if len(plain) > maxDecoded {
		return nil, errors.New("history: the stored history is too large")
	}
	if err := json.Unmarshal(plain, d); err != nil {
		return nil, err
	}
	if d.Version > schemaVersion {
		return nil, errNewer
	}
	if d.Objects == nil {
		d.Objects = map[string][]*Version{}
	}
	return d, nil
}

// CheckShard validates one history shard (data and, on shard 0, the sealed
// Record Secret history switch) against convKey from k9w-keys.
func CheckShard(shard int, data map[string][]byte, convKey []byte) error {
	var sealKey []byte
	if len(convKey) > 0 {
		sealKey = derive(convKey, "k9w history seal")
	}
	if raw := data[dataKey]; len(raw) > 0 {
		ds := &docStore{key: sealKey}
		if _, err := ds.decode(shard, raw); err != nil {
			if errors.Is(err, errNewer) {
				return store.ErrNewerSchema
			}
			return err
		}
	}
	if shard == 0 {
		if raw := data[settingsKey]; len(raw) > 0 {
			if sealKey != nil {
				var err error
				if raw, err = store.Open(sealKey, settingsAAD, raw); err != nil {
					return err
				}
			}
			var st SecretsSetting
			if err := json.Unmarshal(raw, &st); err != nil {
				return err
			}
		}
	}
	return nil
}

// encode writes the document within maxStored, dropping the oldest versions of
// the whole document until it fits.
func (s *docStore) encode(i int, d *document) ([]byte, error) {
	for {
		plain, _ := json.Marshal(d)
		var out bytes.Buffer
		zw := gzip.NewWriter(&out)
		_, _ = zw.Write(plain)
		_ = zw.Close()
		if out.Len() <= maxStored && len(plain) <= maxDecoded {
			if s.key == nil {
				return out.Bytes(), nil
			}
			return store.Seal(s.key, aad(i), out.Bytes())
		}
		if !d.dropOldest() {
			return nil, errors.New("history: a version does not fit in its store")
		}
	}
}

// dropOldest removes the oldest eighth of the versions (at least one).
func (d *document) dropOldest() bool {
	var times []int64
	for _, vs := range d.Objects {
		for _, v := range vs {
			times = append(times, v.T)
		}
	}
	if len(times) == 0 {
		return false
	}
	slices.Sort(times)
	n := max(1, len(times)/8)
	cut := times[n-1]
	for _, k := range slices.Sorted(maps.Keys(d.Objects)) {
		vs := d.Objects[k]
		for n > 0 && len(vs) > 0 && vs[0].T <= cut {
			vs, n = vs[1:], n-1
		}
		if len(vs) == 0 {
			delete(d.Objects, k)
		} else {
			d.Objects[k] = vs
		}
	}
	return true
}

// prune applies the retention and the limit per object.
func (s *docStore) prune(vs []*Version) []*Version {
	old := s.now().Add(-s.keep).UnixMilli()
	vs = slices.DeleteFunc(vs, func(v *Version) bool { return v == nil || v.T < old })
	if n := len(vs) - s.max; n > 0 {
		vs = slices.Delete(vs, 0, n)
	}
	return vs
}

// versions returns the stored versions of key, oldest first.
func (s *docStore) versions(ctx context.Context, key string) ([]*Version, error) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	i := s.shard(key)
	snap, err := s.shards[i].Load(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.decode(i, snap.Data[dataKey])
	if errors.Is(err, store.ErrDecrypt) {
		// Sealed with keys that were replaced (a restore): gone.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.prune(d.Objects[key]), nil
}

// latest returns the hash of the newest version of every stored object.
func (s *docStore) latest(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for i, b := range s.shards {
		snap, err := b.Load(ctx)
		if err != nil {
			return out, err
		}
		d, err := s.decode(i, snap.Data[dataKey])
		if err != nil {
			s.log.Warn("history: a stored document cannot be read", "shard", i, "err", err)
			continue
		}
		for k, vs := range d.Objects {
			if vs = s.prune(vs); len(vs) > 0 {
				out[k] = vs[len(vs)-1].Hash
			}
		}
	}
	return out, nil
}

// add stores the entries of one shard.
func (s *docStore) add(ctx context.Context, i int, entries []entry) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.shards[i].Load(ctx)
		if err != nil {
			return err
		}
		d, err := s.decode(i, snap.Data[dataKey])
		if errors.Is(err, errNewer) {
			return err
		}
		if err != nil {
			s.log.Error("history: the stored history is unreadable and is replaced", "shard", i, "err", err)
			d = emptyDocument()
		}
		changed := false
		for _, e := range entries {
			if vs, ok := merge(d.Objects[e.key], e); ok {
				d.Objects[e.key], changed = vs, true
			}
		}
		if !changed {
			return nil
		}
		for k, vs := range d.Objects {
			if vs = s.prune(vs); len(vs) == 0 {
				delete(d.Objects, k)
			} else {
				d.Objects[k] = vs
			}
		}
		raw, err := s.encode(i, d)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[dataKey] = raw
		err = s.shards[i].Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// merge adds the version of e to vs (oldest first) and reports whether
// anything changed. The same change is reported by the watch of every replica
// and by the replica that made the write: it is stored once, with the account
// when one of them knows it.
func merge(vs []*Version, e entry) ([]*Version, bool) {
	v := e.v
	if len(vs) == 0 {
		if e.noop {
			return vs, false
		}
		if p := e.prev; p != nil && p.Hash != v.Hash {
			b := *p
			b.ID, b.Baseline = newID(), true
			vs = append(vs, &b)
		}
	}
	claim := func(old *Version) bool {
		if v.User == "" || old.User != "" || old.Baseline || max(old.T-v.T, v.T-old.T) > mergeWindow.Milliseconds() {
			return false
		}
		old.User, old.Via, old.Manager = v.User, v.Via, ""
		return true
	}
	for _, old := range vs {
		if v.RV != "" && old.RV == v.RV && old.UID == v.UID && old.Hash == v.Hash {
			return vs, claim(old)
		}
	}
	// Reports arrive out of order: the resourceVersion says where this one goes.
	at := len(vs)
	for at > 0 && vs[at-1].UID == v.UID && newer(vs[at-1].RV, v.RV) {
		at--
	}
	if at > 0 && vs[at-1].Hash == v.Hash {
		return vs, claim(vs[at-1])
	}
	if at < len(vs) && vs[at].Hash == v.Hash {
		return vs, claim(vs[at])
	}
	if e.noop {
		return vs, false
	}
	v.ID = newID()
	return slices.Insert(vs, at, &v), true
}

// newer reports whether resourceVersion a is later than b. They are numbers in
// every API server; anything else keeps the order of arrival.
func newer(a, b string) bool {
	x, err1 := strconv.ParseUint(a, 10, 64)
	y, err2 := strconv.ParseUint(b, 10, 64)
	return err1 == nil && err2 == nil && x > y
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
