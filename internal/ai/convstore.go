package ai

// The stored conversations (docs/decisions/0014-central-conversations.md).
//
// Every conversation is one entry of one of store.ConvShards backends (Secrets
// k9w-conv-0..15 in a cluster, files in the conversations directory in local
// mode), the shard picked by a hash of its ID. An entry is a small plain
// header (owner, cluster, last use, sequence and revision: what retention,
// eviction, listing and the admin's counts need) followed by the conversation
// itself, gzip-compressed and sealed with AES-256-GCM under the conv-key of
// k9w-keys. The additional data binds the sealed part to the conversation ID,
// the owner and the cluster, so a record moved to another ID or owner does not
// open. Whoever reads the Secrets without k9w-keys learns who has how many
// conversations of what size, and nothing of what is in them.
//
// Every change of a shard is a compare-and-swap on the whole backend
// (resourceVersion of the Secret); a conversation additionally carries a
// sequence number that a write must name, so that two replicas that continued
// the same conversation do not overwrite each other: the second one gets
// errConvConflict.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	// maxShardBytes keeps a shard well below the 1 MiB of a Secret.
	maxShardBytes = 900 << 10
	// maxStoredConv bounds one stored conversation after compression; a
	// bigger one is stored in a compacted form (shrinkRecord).
	maxStoredConv = 256 << 10
	// maxStoredRaw bounds what a stored conversation may decompress to.
	maxStoredRaw = 8 << 20
	// convRetention deletes a stored conversation nobody used for this long.
	convRetention = 7 * 24 * time.Hour
	// maxStoredPerUser is how many conversations one account keeps; the least
	// recently used ones beyond it are deleted.
	maxStoredPerUser = 10
	// convStoreTimeout bounds one operation on the stored conversations.
	convStoreTimeout  = 10 * time.Second
	convRecordVersion = 1
	// tombKey is the data key of a shard that holds the deletion markers;
	// it is not a conversation ID.
	tombKey = "deleted"
	// maxTombs bounds the deletion markers of a shard (the newest stay). A
	// marker is about 35 bytes (a 16 character owner hash, a time in
	// milliseconds), so a full set is about 70 KiB: with the 900 KiB of
	// maxShardBytes it stays below the 1 MiB of a Secret. Markers older than
	// convRetention go anyway, so this only bites after more than this many
	// account endings in 7 days.
	maxTombs = 2000
)

var (
	// errConvConflict: the stored conversation is not the one this replica's
	// copy was based on; another tab or replica changed it.
	errConvConflict = errors.New("ai: the conversation was changed elsewhere")
	// errConvTooBig: even compacted, the conversation does not fit a shard.
	errConvTooBig = errors.New("ai: the conversation is too large to store")
	// errConvDeleted: a conversation that was never stored was started before
	// its owner's conversations were deleted (a deletion marker); it is not
	// stored.
	errConvDeleted = errors.New("ai: the conversations of this account were deleted")
)

// ConvStore keeps the conversations of every replica. It is safe for
// concurrent use.
type ConvStore struct {
	shards []store.Backend
	key    []byte
	kind   string
	log    *slog.Logger
	now    func() time.Time
}

// Where the conversations are kept (ConvStore.Kind).
const (
	ConvSecret = "secret"
	ConvFile   = "file"
)

// NewConvStore returns the store over shards (exactly store.ConvShards) with
// the conv-key key. kind is ConvSecret or ConvFile, for the admin console.
func NewConvStore(shards []store.Backend, key []byte, kind string, log *slog.Logger, now func() time.Time) (*ConvStore, error) {
	if len(shards) != store.ConvShards {
		return nil, errors.New("ai: wrong number of conversation shards")
	}
	if len(key) != store.KeySize {
		return nil, errors.New("ai: the conversation key must be 32 bytes")
	}
	for _, b := range shards {
		if b == nil {
			return nil, errors.New("ai: missing conversation shard")
		}
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if now == nil {
		now = time.Now
	}
	return &ConvStore{shards: slices.Clone(shards), key: slices.Clone(key), kind: kind, log: log, now: now}, nil
}

// Kind says where the conversations are kept.
func (cs *ConvStore) Kind() string { return cs.kind }

// shardOf is the shard of a conversation (or of a proposal card: cards are
// given IDs of their conversation's shard, see cardIDFor).
func shardOf(id string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return int(h.Sum32() % uint32(store.ConvShards))
}

// ---- entries ----

// convMeta is the plain header of a stored conversation.
type convMeta struct {
	Owner   string `json:"o"`
	Cluster string `json:"c,omitempty"`
	// Key is a hash of the identity key: a conversation is listed for the
	// identity (groups included) that made it.
	Key string `json:"k"`
	// Last is when it was last used, Unix seconds.
	Last int64 `json:"l"`
	// LastMs is Last in Unix milliseconds, and Born when the conversation was
	// started (Unix milliseconds): the order of eviction. Entries written
	// before they existed have neither (see lastMs).
	LastMs int64 `json:"lm,omitempty"`
	Born   int64 `json:"bm,omitempty"`
	// Seq counts the writes of the entry; a write names the one it is based on.
	Seq uint64 `json:"q"`
	// Rev is the revision the browser sees; it changes with each turn.
	Rev string `json:"r"`
	// Prop is a hash of the card ID of the proposal it waits for, if any.
	Prop string `json:"p,omitempty"`
	// Sum is the sealed summary (title and model), for the list.
	Sum []byte `json:"s"`
	// Body is the size of the sealed conversation, in bytes.
	Body int `json:"b"`
}

type convEntry struct {
	meta convMeta
	body []byte // sealed gzip of convRecord
}

// lastMs is when the conversation was last used, in Unix milliseconds; an
// entry of an older version has seconds only.
func (m convMeta) lastMs() int64 {
	if m.LastMs != 0 {
		return m.LastMs
	}
	return m.Last * 1000
}

// older reports whether entry a was used before entry b: by the last use in
// milliseconds, then by when they were started, then by id (a stable order).
func older(a convMeta, aid string, b convMeta, bid string) bool {
	if x, y := a.lastMs(), b.lastMs(); x != y {
		return x < y
	}
	if a.Born != b.Born {
		return a.Born < b.Born
	}
	return aid < bid
}

func (e convEntry) encode() ([]byte, error) {
	e.meta.Body = len(e.body)
	m, err := json.Marshal(e.meta)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4, 4+len(m)+len(e.body))
	binary.BigEndian.PutUint32(out, uint32(len(m)))
	out = append(out, m...)
	return append(out, e.body...), nil
}

func parseEntry(raw []byte) (convEntry, bool) {
	if len(raw) < 4 {
		return convEntry{}, false
	}
	n := binary.BigEndian.Uint32(raw)
	if uint64(n) > uint64(len(raw)-4) {
		return convEntry{}, false
	}
	var e convEntry
	if json.Unmarshal(raw[4:4+n], &e.meta) != nil || e.meta.Owner == "" {
		return convEntry{}, false
	}
	e.body = raw[4+n:]
	return e, true
}

// validConvID is what a conversation ID looks like: 32 hex digits (newID).
func validConvID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func keyHash(identityKey string) string {
	h := sha256.Sum256([]byte("k9w/conv-identity/v1\x00" + identityKey))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}

func propHash(cardID string) string {
	h := sha256.Sum256([]byte("k9w/conv-proposal/v1\x00" + cardID))
	return base64.RawURLEncoding.EncodeToString(h[:16])
}

// convAAD binds a sealed part to the conversation, its owner and its cluster.
func convAAD(part, id, owner, cluster string) []byte {
	return []byte("k9w/conv/v1\x00" + part + "\x00" + id + "\x00" + owner + "\x00" + cluster)
}

// ---- the sealed record ----

// convRecord is a conversation as it is stored.
type convRecord struct {
	V       int       `json:"v"`
	ID      string    `json:"id"`
	Key     string    `json:"key"`
	User    string    `json:"user"`
	Cluster string    `json:"cluster,omitempty"`
	Rev     string    `json:"rev"`
	Model   string    `json:"model"`
	Title   string    `json:"title"`
	Last    time.Time `json:"last"`
	// Born is when the conversation was started: a first write of one born
	// before a deletion of its owner's conversations is refused.
	Born    time.Time `json:"born,omitzero"`
	History []Message `json:"history"`
	Size    int       `json:"size"`
	Items   []Item    `json:"items"`
	Usage   Usage     `json:"usage"`
	NS      string    `json:"ns,omitempty"`
	Goal    string    `json:"goal,omitempty"`
	Memo    string    `json:"memo,omitempty"`
	CtxUsed int       `json:"ctxUsed,omitempty"`
	CtxMax  int       `json:"ctxMax,omitempty"`
	Pend    *pendRec  `json:"pend,omitempty"`
}

// pendRec is a stored pending: what the conversation waits for, with the
// used state of a proposal, so that it is used once across replicas.
type pendRec struct {
	Kind        string       `json:"kind"`
	Calls       []ToolCall   `json:"calls"`
	Pre         []ToolResult `json:"pre"`
	Idx         int          `json:"idx"`
	Question    Question     `json:"question"`
	Card        Card         `json:"card"`
	ItemIdx     int          `json:"itemIdx"`
	Expires     time.Time    `json:"expires"`
	Used        bool         `json:"used,omitempty"`
	Finished    bool         `json:"finished,omitempty"`
	Conflicted  bool         `json:"conflicted,omitempty"`
	ExecOutcome string       `json:"execOutcome,omitempty"`
	ExecDetail  string       `json:"execDetail,omitempty"`
}

type convSummary struct {
	Title string `json:"t"`
	Model string `json:"m"`
}

func gz(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(r, maxStoredRaw+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxStoredRaw {
		return nil, errors.New("ai: stored conversation too large")
	}
	return out, nil
}

// compress encodes rec, compacting it until it fits maxStoredConv.
func compress(rec *convRecord) ([]byte, error) {
	for step := 0; ; step++ {
		raw, err := json.Marshal(rec)
		if err != nil {
			return nil, err
		}
		if len(raw) <= maxStoredRaw {
			z, err := gz(raw)
			if err != nil {
				return nil, err
			}
			if len(z) <= maxStoredConv {
				return z, nil
			}
		}
		if !shrinkRecord(rec, step) {
			return nil, errConvTooBig
		}
	}
}

// noteDropped is the line that stands for the items a compacted record left out.
const noteDropped = "Older messages of this conversation were not kept: it grew past the size that is stored."

// shrinkRecord makes rec smaller, a little more at each step, the way the
// assistant compacts: first older tool results become stubs, then the oldest
// questions leave the history (the summary stays), then the oldest items the
// person sees. It reports false when nothing is left to drop.
func shrinkRecord(rec *convRecord, step int) bool {
	switch {
	case step == 0:
		rec.History = elideOld(rec.History, 2)
		return true
	case step < 64:
		if cut := compactCut(rec.History, 1); cut > 0 && pendSafeCut(rec, cut) {
			rec.History = slices.Clone(rec.History[cut:])
			if !strings.Contains(rec.Memo, "(Older turns were dropped") {
				rec.Memo = strings.TrimSpace(rec.Memo + "\n\n(Older turns were dropped from the stored conversation to fit its size.)")
			}
			rec.Size = recordSize(rec)
			return true
		}
		fallthrough
	default:
		keep := len(rec.Items) / 2
		if len(rec.Items) <= 2 || keep < 1 {
			return false
		}
		drop := len(rec.Items) - keep
		if rec.Pend != nil {
			if rec.Pend.ItemIdx < drop {
				return false
			}
			rec.Pend.ItemIdx = rec.Pend.ItemIdx - drop + 1
		}
		rec.Items = append([]Item{{Kind: ItemSys, Text: noteDropped}}, rec.Items[drop:]...)
		rec.Size = recordSize(rec)
		return true
	}
}

// pendSafeCut: the pending calls are in the last assistant message, which a
// cut at a question never removes; this guards the invariant.
func pendSafeCut(rec *convRecord, cut int) bool { return cut < len(rec.History) }

func recordSize(rec *convRecord) int {
	n := len(rec.Memo)
	for _, m := range rec.History {
		n += messageSize(m)
	}
	for _, it := range rec.Items {
		if it.Proposal != nil {
			n += cardSize(*it.Proposal)
		}
	}
	return n
}

// seal makes the entry of rec.
func (cs *ConvStore) seal(rec *convRecord, last time.Time, prop string) (convEntry, error) {
	z, err := compress(rec)
	if err != nil {
		return convEntry{}, err
	}
	body, err := store.Seal(cs.key, convAAD("body", rec.ID, rec.User, rec.Cluster), z)
	if err != nil {
		return convEntry{}, err
	}
	sraw, _ := json.Marshal(convSummary{Title: rec.Title, Model: rec.Model})
	sum, err := store.Seal(cs.key, convAAD("summary", rec.ID, rec.User, rec.Cluster), sraw)
	if err != nil {
		return convEntry{}, err
	}
	m := convMeta{Owner: rec.User, Cluster: rec.Cluster, Key: keyHash(rec.Key), Last: last.Unix(), LastMs: last.UnixMilli(), Rev: rec.Rev, Sum: sum}
	if !rec.Born.IsZero() {
		m.Born = rec.Born.UnixMilli()
	}
	if prop != "" {
		m.Prop = propHash(prop)
	}
	return convEntry{meta: m, body: body}, nil
}

// open reads the record of entry id; false when it does not open or does not
// hold what its header says.
func (cs *ConvStore) open(id string, e convEntry) (*convRecord, bool) {
	z, err := store.Open(cs.key, convAAD("body", id, e.meta.Owner, e.meta.Cluster), e.body)
	if err != nil {
		return nil, false
	}
	raw, err := gunzip(z)
	if err != nil {
		return nil, false
	}
	var rec convRecord
	if json.Unmarshal(raw, &rec) != nil || rec.V != convRecordVersion || rec.ID != id || rec.User != e.meta.Owner ||
		rec.Cluster != e.meta.Cluster || rec.Rev != e.meta.Rev || keyHash(rec.Key) != e.meta.Key {
		return nil, false
	}
	return &rec, true
}

func (cs *ConvStore) openSummary(id string, e convEntry) (convSummary, bool) {
	raw, err := store.Open(cs.key, convAAD("summary", id, e.meta.Owner, e.meta.Cluster), e.meta.Sum)
	if err != nil {
		return convSummary{}, false
	}
	var s convSummary
	return s, json.Unmarshal(raw, &s) == nil
}

// ---- shards ----

func readShard(snap store.Snapshot) map[string]convEntry {
	out := make(map[string]convEntry, len(snap.Data))
	for k, v := range snap.Data {
		if !validConvID(k) {
			continue
		}
		if e, ok := parseEntry(v); ok {
			out[k] = e
		}
	}
	return out
}

func (cs *ConvStore) load(ctx context.Context, shard int) (map[string]convEntry, error) {
	snap, err := cs.shards[shard].Load(ctx)
	if err != nil {
		return nil, err
	}
	return readShard(snap), nil
}

// testHookSweep runs between the read and the deletes of Sweep (tests only).
var testHookSweep func()

// tombs are the deletion markers of a shard: a hash of the owner and when
// their conversations were deleted, in Unix milliseconds. Each shard has its
// own copy, so that a first write is checked in the same compare-and-swap.
type tombs map[string]int64

// ownerHash names an owner in the deletion markers.
func ownerHash(owner string) string {
	h := sha256.Sum256([]byte("k9w-conv-owner\x00" + owner))
	return base64.RawURLEncoding.EncodeToString(h[:12])
}

func readTombs(raw []byte) tombs {
	t := tombs{}
	if len(raw) > 0 && json.Unmarshal(raw, &t) != nil {
		return tombs{}
	}
	return t
}

// deletedAfter reports whether the conversations of owner were deleted, on
// any replica, after a conversation born at born was started: the marker of
// the shard of conversation id says so. A copy that a replica holds without
// having stored it (unsaved, or too large to store) is checked with it.
func (cs *ConvStore) deletedAfter(ctx context.Context, id, owner string, born time.Time) (bool, error) {
	snap, err := cs.shards[shardOf(id)].Load(ctx)
	if err != nil {
		return false, err
	}
	at, dead := readTombs(snap.Data[tombKey])[ownerHash(owner)]
	return dead && born.UnixMilli() <= at, nil
}

// encode drops markers older than the retention (no conversation started
// before them can still be waiting for its first write) and beyond maxTombs.
func (t tombs) encode(now time.Time) ([]byte, bool) {
	cutoff := now.Add(-convRetention).UnixMilli()
	maps.DeleteFunc(t, func(_ string, at int64) bool { return at < cutoff })
	if len(t) > maxTombs {
		ks := slices.Collect(maps.Keys(t))
		sort.Slice(ks, func(i, j int) bool { return t[ks[i]] > t[ks[j]] })
		for _, k := range ks[maxTombs:] {
			delete(t, k)
		}
	}
	if len(t) == 0 {
		return nil, false
	}
	raw, err := json.Marshal(t)
	return raw, err == nil
}

// change lets edit change the entries (and deletion markers) of a shard and
// stores them when it says it did, again when another replica wrote in
// between.
func (cs *ConvStore) change(ctx context.Context, shard int, edit func(m map[string]convEntry, t tombs) (bool, error)) error {
	b := cs.shards[shard]
	var err error
	for attempt := range store.CASAttempts {
		if err = store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		var snap store.Snapshot
		if snap, err = b.Load(ctx); err != nil {
			return err
		}
		m := readShard(snap)
		t := readTombs(snap.Data[tombKey])
		changed, eerr := edit(m, t)
		if eerr != nil {
			return eerr
		}
		if !changed {
			return nil
		}
		data := make(map[string][]byte, len(m))
		for k, e := range m {
			raw, err := e.encode()
			if err != nil {
				return err
			}
			data[k] = raw
		}
		// Keys this version does not know are kept.
		for k, v := range snap.Data {
			if !validConvID(k) && k != tombKey {
				data[k] = v
			}
		}
		if raw, ok := t.encode(cs.now()); ok {
			data[tombKey] = raw
		}
		if err = b.Save(ctx, snap, data); err == nil {
			return nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	return err
}

func entryBytes(id string, e convEntry) int {
	raw, _ := e.encode()
	return len(id) + len(raw)
}

// lruOf is the least recently used entry of m other than keep; "" when none.
func lruOf(m map[string]convEntry, keep string, match func(convEntry) bool) string {
	var id string
	var at convMeta
	for k, e := range m {
		if k == keep || (match != nil && !match(e)) {
			continue
		}
		if id == "" || older(e.meta, k, at, id) {
			id, at = k, e.meta
		}
	}
	return id
}

// ---- operations ----

// get returns the record of conversation id when it belongs to owner on
// cluster. A record that does not open is deleted.
func (cs *ConvStore) get(ctx context.Context, id, owner, cluster string) (*convRecord, convMeta, bool, error) {
	if !validConvID(id) {
		return nil, convMeta{}, false, nil
	}
	m, err := cs.load(ctx, shardOf(id))
	if err != nil {
		return nil, convMeta{}, false, err
	}
	e, ok := m[id]
	if !ok || e.meta.Owner != owner || e.meta.Cluster != cluster {
		return nil, convMeta{}, false, nil
	}
	rec, ok := cs.open(id, e)
	if !ok {
		cs.log.Warn("ai: a stored conversation cannot be opened and is deleted")
		_, _ = cs.remove(ctx, id, func(x convEntry) bool { return x.meta.Seq == e.meta.Seq })
		return nil, convMeta{}, false, nil
	}
	return rec, e.meta, true, nil
}

// put stores rec as the successor of write base (0: a new conversation). It
// returns the sequence of the new write. A shard that grows too large loses
// its least recently used conversations.
func (cs *ConvStore) put(ctx context.Context, rec *convRecord, base uint64, last time.Time, prop string) (uint64, error) {
	e, err := cs.seal(rec, last, prop)
	if err != nil {
		return 0, err
	}
	var seq uint64
	var evicted int
	err = cs.change(ctx, shardOf(rec.ID), func(m map[string]convEntry, t tombs) (bool, error) {
		cur, ok := m[rec.ID]
		switch {
		case ok && (cur.meta.Seq != base || cur.meta.Owner != rec.User || cur.meta.Cluster != rec.Cluster):
			return false, errConvConflict
		case !ok && base != 0:
			// Deleted elsewhere (by its owner, an admin, retention).
			return false, errConvConflict
		case !ok:
			// A first write: refused when the owner's conversations were
			// deleted after this one was started (on any replica).
			if at, dead := t[ownerHash(rec.User)]; dead && rec.Born.UnixMilli() <= at {
				return false, errConvDeleted
			}
		}
		ne := e
		ne.meta.Seq = base + 1
		m[rec.ID] = ne
		total := 0
		for k, x := range m {
			total += entryBytes(k, x)
		}
		evicted = 0
		for total > maxShardBytes {
			v := lruOf(m, rec.ID, nil)
			if v == "" {
				return false, errConvTooBig
			}
			total -= entryBytes(v, m[v])
			delete(m, v)
			evicted++
		}
		seq = ne.meta.Seq
		return true, nil
	})
	if err != nil {
		return 0, err
	}
	if evicted > 0 {
		cs.log.Info("ai: a full conversation shard dropped its least recently used conversations", "shard", shardOf(rec.ID), "dropped", evicted)
	}
	return seq, nil
}

// remove deletes conversation id when match accepts its entry. It reports
// whether one was deleted.
func (cs *ConvStore) remove(ctx context.Context, id string, match func(convEntry) bool) (bool, error) {
	if !validConvID(id) {
		return false, nil
	}
	done := false
	err := cs.change(ctx, shardOf(id), func(m map[string]convEntry, _ tombs) (bool, error) {
		e, ok := m[id]
		done = ok && match(e)
		if done {
			delete(m, id)
		}
		return done, nil
	})
	return done && err == nil, err
}

// deleteWhere deletes the entries match accepts in every shard and returns how
// many. With tomb set it also writes a deletion marker for that owner in every
// shard. It goes on after a shard that fails and returns the first error.
func (cs *ConvStore) deleteWhere(ctx context.Context, tomb string, tombAt time.Time, match func(id string, e convEntry) bool) (int, error) {
	n := 0
	var first error
	for i := range cs.shards {
		k := 0
		err := cs.change(ctx, i, func(m map[string]convEntry, t tombs) (bool, error) {
			before := len(m)
			maps.DeleteFunc(m, match)
			k = before - len(m) // this attempt only: a retry starts again
			if tomb != "" {
				// Never earlier than a marker already there (a retry carries the
				// time of the deletion it repeats).
				h := ownerHash(tomb)
				t[h] = max(t[h], tombAt.UnixMilli())
				return true, nil
			}
			return k > 0, nil
		})
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		n += k
	}
	return n, first
}

// DeleteOwner deletes every stored conversation of a username and leaves a
// deletion marker in every shard, so that a conversation started before now
// whose first write is still to come (on any replica) is not stored after.
func (cs *ConvStore) DeleteOwner(ctx context.Context, owner string) (int, error) {
	return cs.DeleteOwnerBefore(ctx, owner, time.Time{})
}

// DeleteOwnerBefore is DeleteOwner as of at: it deletes the conversations of
// owner last used at or before at, and its marker says at. A retry of a
// deletion that failed passes the time of the first try, so that what the
// person (or a new account of that name) started since is kept. A zero at is
// now, and deletes all of them.
func (cs *ConvStore) DeleteOwnerBefore(ctx context.Context, owner string, at time.Time) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*convStoreTimeout)
	defer cancel()
	if at.IsZero() {
		return cs.deleteWhere(ctx, owner, cs.now(), func(_ string, e convEntry) bool { return e.meta.Owner == owner })
	}
	cut := at.UnixMilli()
	return cs.deleteWhere(ctx, owner, at, func(_ string, e convEntry) bool { return e.meta.Owner == owner && e.meta.lastMs() <= cut })
}

// storedSummary is one stored conversation of a list.
type storedSummary struct {
	Summary
	last int64 // Unix milliseconds
}

// list returns the conversations of an identity, from every shard.
func (cs *ConvStore) list(ctx context.Context, owner, cluster, identityKey string) ([]storedSummary, error) {
	kh := keyHash(identityKey)
	var out []storedSummary
	for i := range cs.shards {
		m, err := cs.load(ctx, i)
		if err != nil {
			return nil, err
		}
		for id, e := range m {
			if e.meta.Owner != owner || e.meta.Cluster != cluster || e.meta.Key != kh {
				continue
			}
			s, ok := cs.openSummary(id, e)
			if !ok {
				continue
			}
			out = append(out, storedSummary{
				Summary: Summary{ID: id, Title: s.Title, Model: s.Model, Updated: time.Unix(e.meta.Last, 0).UTC().Format(time.RFC3339)},
				last:    e.meta.lastMs(),
			})
		}
	}
	return out, nil
}

// findProposal returns the conversation of owner that waits on card cardID.
// Cards get IDs of their conversation's shard, so one shard is read.
func (cs *ConvStore) findProposal(ctx context.Context, cardID, owner string) (string, bool, error) {
	m, err := cs.load(ctx, shardOf(cardID))
	if err != nil {
		return "", false, err
	}
	ph := propHash(cardID)
	for id, e := range m {
		if e.meta.Owner == owner && e.meta.Prop == ph {
			return id, true, nil
		}
	}
	return "", false, nil
}

// ConvUsage is what the admin console shows of one account's stored
// conversations: how many and how big, never what they say.
type ConvUsage struct {
	User  string `json:"user"`
	Count int    `json:"count"`
	Bytes int    `json:"bytes"`
}

// Usage counts the stored conversations per account, most bytes first.
func (cs *ConvStore) Usage(ctx context.Context) ([]ConvUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*convStoreTimeout)
	defer cancel()
	by := map[string]*ConvUsage{}
	for i := range cs.shards {
		m, err := cs.load(ctx, i)
		if err != nil {
			return nil, err
		}
		for id, e := range m {
			u := by[e.meta.Owner]
			if u == nil {
				u = &ConvUsage{User: e.meta.Owner}
				by[e.meta.Owner] = u
			}
			u.Count++
			u.Bytes += entryBytes(id, e)
		}
	}
	out := make([]ConvUsage, 0, len(by))
	for _, u := range by {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].User < out[j].User
	})
	return out, nil
}

// Sweep applies the retention: a conversation unused for convRetention is
// deleted, and an account keeps its maxStoredPerUser most recently used ones.
// keep says which conversations are in use here and must stay.
func (cs *ConvStore) Sweep(ctx context.Context, keep func(id string) bool) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*convStoreTimeout)
	defer cancel()
	cutoff := cs.now().Add(-convRetention).Unix()
	type ref struct {
		id   string
		meta convMeta
	}
	byOwner := map[string][]ref{}
	for i := range cs.shards {
		m, err := cs.load(ctx, i)
		if err != nil {
			return 0, err
		}
		for id, e := range m {
			if e.meta.Last >= cutoff {
				byOwner[e.meta.Owner] = append(byOwner[e.meta.Owner], ref{id, e.meta})
			}
		}
	}
	// extra: the conversations beyond the limit, with the last use seen; one
	// used since (on any replica) is not deleted.
	extra := map[string]int64{}
	for _, rs := range byOwner {
		if len(rs) <= maxStoredPerUser {
			continue
		}
		sort.Slice(rs, func(i, j int) bool { return older(rs[j].meta, rs[j].id, rs[i].meta, rs[i].id) })
		for _, r := range rs[maxStoredPerUser:] {
			extra[r.id] = r.meta.lastMs()
		}
	}
	if testHookSweep != nil {
		testHookSweep()
	}
	return cs.deleteWhere(ctx, "", time.Time{}, func(id string, e convEntry) bool {
		if keep != nil && keep(id) {
			return false
		}
		if e.meta.Last < cutoff {
			return true
		}
		last, over := extra[id]
		return over && e.meta.lastMs() <= last
	})
}

// trimOwner deletes the least recently used conversations of owner beyond
// maxStoredPerUser, never keep.
func (cs *ConvStore) trimOwner(ctx context.Context, owner, keep string) error {
	type ref struct {
		id   string
		meta convMeta
	}
	var rs []ref
	for i := range cs.shards {
		m, err := cs.load(ctx, i)
		if err != nil {
			return err
		}
		for id, e := range m {
			if e.meta.Owner == owner {
				rs = append(rs, ref{id, e.meta})
			}
		}
	}
	if len(rs) <= maxStoredPerUser {
		return nil
	}
	// Newest first, keep before all; ties of the same millisecond keep the
	// one started last.
	sort.Slice(rs, func(i, j int) bool {
		if (rs[i].id == keep) != (rs[j].id == keep) {
			return rs[i].id == keep
		}
		return older(rs[j].meta, rs[j].id, rs[i].meta, rs[i].id)
	})
	var first error
	for _, r := range rs[maxStoredPerUser:] {
		last := r.meta.lastMs()
		if _, err := cs.remove(ctx, r.id, func(e convEntry) bool { return e.meta.Owner == owner && e.meta.lastMs() <= last }); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// DeleteStoredOwner deletes the stored conversations of owner from shards
// without the key (the `k9w user` command: disable, reset-2fa, delete).
func DeleteStoredOwner(ctx context.Context, shards []store.Backend, owner string) (int, error) {
	return DeleteStoredOwnerBefore(ctx, shards, owner, time.Time{})
}

// DeleteStoredOwnerBefore is DeleteStoredOwner as of at (see DeleteOwnerBefore).
func DeleteStoredOwnerBefore(ctx context.Context, shards []store.Backend, owner string, at time.Time) (int, error) {
	if len(shards) != store.ConvShards {
		return 0, errors.New("ai: wrong number of conversation shards")
	}
	cs := &ConvStore{shards: shards, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
	return cs.DeleteOwnerBefore(ctx, owner, at)
}
