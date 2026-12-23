package events

// The stored records. A shard (Secret k9w-events-0..7, or a file) holds two
// values per user, the refusals and the ordinary questions, each gzipped and
// sealed by itself. The name of a value is a keyed hash of the user, and the
// sealing binds the shard and that name: a value that was moved to another
// user or shard does not open. Refusals and questions being apart, each has its
// own quota, and a write opens only what it changes.
//
// Every write is a compare-and-swap; the value "meta" notes the last batch of
// each process, so that a write that failed in an unclear way is not added
// twice.

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

const (
	// Schema is the format of the stored records.
	Schema = 1
	// maxStored is the largest shard written, well below the 1 MiB a Secret
	// may have.
	maxStored = 900 << 10
	// The records kept per user of each part, and maxValue the bytes a part may
	// take: one user never fills a shard.
	maxRefusals  = 1000
	maxAI        = 1000
	maxSignIns   = 300
	maxQuestions = 1000
	maxValue     = 160 << 10
	// maxDecoded bounds what a stored value may expand to.
	maxDecoded = 32 << 20

	metaKey = "meta"
	// The parts of a user, each with limits of its own: nobody pushes the
	// questions the assistant refused out of the log with cheap refusals, and
	// nobody else does with sign-ins in the user's name.
	refusalsPart = ".r"
	aiPart       = ".a"
	signInPart   = ".l"
	questionPart = ".q"
	// sweepEvery is how often a write also drops the expired records of the
	// users it does not touch.
	sweepEvery = time.Hour

	appliedKeep = 7 * 24 * time.Hour
	maxApplied  = 128
)

// record is an Event as stored.
type record struct {
	ID        string `json:"i"`
	T         int64  `json:"t"` // unix milliseconds
	IP        string `json:"ip,omitempty"`
	Channel   string `json:"ch,omitempty"`
	Sender    string `json:"se,omitempty"`
	Type      string `json:"ty"`
	Reason    string `json:"re,omitempty"`
	Cluster   string `json:"cl,omitempty"`
	Namespace string `json:"ns,omitempty"`
	Resource  string `json:"rs,omitempty"`
	Name      string `json:"n,omitempty"`
	Verb      string `json:"v,omitempty"`
	Question  string `json:"q,omitempty"`
	Hash      string `json:"h,omitempty"`
	Model     string `json:"m,omitempty"`
	TokensIn  int64  `json:"in,omitempty"`
	TokensOut int64  `json:"out,omitempty"`
	MS        int64  `json:"ms,omitempty"`
	Outcome   string `json:"o,omitempty"`
	Count     int    `json:"c,omitempty"` // 0 is 1
}

func toRecord(e *Event) record {
	r := record{e.ID, e.Time.UnixMilli(), e.IP, e.Channel, e.Sender, e.Type, e.Reason, e.Cluster, e.Namespace, e.Resource, e.Name, e.Verb,
		e.Question, e.Hash, e.Model, e.TokensIn, e.TokensOut, e.Duration.Milliseconds(), e.Outcome, e.Count}
	if r.Count == 1 {
		r.Count = 0
	}
	return r
}

func (r *record) event(user string) Event {
	return Event{ID: r.ID, Time: time.UnixMilli(r.T).UTC(), User: user, IP: r.IP, Channel: r.Channel, Sender: r.Sender, Type: r.Type, Reason: r.Reason,
		Cluster: r.Cluster, Namespace: r.Namespace, Resource: r.Resource, Name: r.Name, Verb: r.Verb, Question: r.Question, Hash: r.Hash,
		Model: r.Model, TokensIn: r.TokensIn, TokensOut: r.TokensOut, Duration: time.Duration(r.MS) * time.Millisecond, Outcome: r.Outcome, Count: max(r.Count, 1)}
}

// value holds the refusals or the questions of one user, oldest first.
type value struct {
	Version int      `json:"version"`
	User    string   `json:"user"`
	Records []record `json:"records"`
}

type applied struct {
	Seq uint64 `json:"seq"`
	At  int64  `json:"at"`
}

type meta struct {
	Version int                `json:"version"`
	Applied map[string]applied `json:"applied,omitempty"`
	Swept   int64              `json:"swept,omitempty"` // unix seconds
}

type docs struct {
	shards         []store.Backend
	sealKey, names []byte
	writer         string
	now            func() time.Time
	log            *slog.Logger
}

func derive(key []byte, purpose string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(purpose))
	return m.Sum(nil)
}

func newDocs(shards []store.Backend, key []byte, writer string, now func() time.Time, log *slog.Logger) *docs {
	return &docs{shards: shards, sealKey: derive(key, "k9w events seal"), names: derive(key, "k9w events names"), writer: writer, now: now, log: log}
}

func (d *docs) shard(user string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(user))
	return int(h.Sum32() % uint32(len(d.shards)))
}

// key is the name of the value of user, without its part.
func (d *docs) key(user string) string { return hex.EncodeToString(derive(d.names, user)[:16]) }

// partLimit is every part and the records of a user it keeps.
var partLimit = map[string]int{questionPart: maxQuestions, signInPart: maxSignIns, refusalsPart: maxRefusals, aiPart: maxAI}

// reasonCooldown is the reason of a message refused unread during a cooldown:
// as cheap to repeat as any request.
const reasonCooldown = "cooldown"

func partOf(e *Event) string {
	switch e.Type {
	case TypeAIQuestion:
		return questionPart
	case TypeAIBlocked:
		if e.Reason == reasonCooldown {
			return refusalsPart
		}
		return aiPart
	case TypeAIPolicy, TypeAILeak, TypeAIRefused:
		return aiPart
	case TypeFailedLogin, TypeFailedTOTP, TypeLockout:
		return signInPart
	}
	return refusalsPart
}

func aad(shard int, name string) []byte {
	return []byte("k9w-events:" + strconv.Itoa(shard) + ":" + name)
}

// open reads the value name of a shard into v.
func (d *docs) open(shard int, name string, raw []byte, v any) error {
	raw, err := store.Open(d.sealKey, aad(shard, name), raw)
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	plain, err := io.ReadAll(io.LimitReader(zr, maxDecoded+1))
	if err != nil {
		return err
	}
	if len(plain) > maxDecoded {
		return errors.New("events: a stored value is too large")
	}
	var ver struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(plain, &ver); err != nil {
		return err
	}
	if ver.Version > Schema {
		return errNewer
	}
	return json.Unmarshal(plain, v)
}

func (d *docs) seal(shard int, name string, v any) ([]byte, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, _ = zw.Write(plain)
	_ = zw.Close()
	return store.Seal(d.sealKey, aad(shard, name), out.Bytes())
}

// commit adds a batch to its shard, unless an earlier try already did.
func (d *docs) commit(ctx context.Context, i int, b *batch) error {
	return d.change(ctx, i, func(w *write) (bool, error) {
		now := d.now()
		if w.meta.Applied[d.writer].Seq >= b.seq {
			return false, nil
		}
		if now.Unix()-w.meta.Swept >= int64(sweepEvery/time.Second) {
			if err := w.sweep(); err != nil {
				return false, err
			}
			w.meta.Swept = now.Unix()
		}
		groups := map[quota][]*queued{}
		for _, e := range b.events {
			k := quota{e.User, e.part}
			groups[k] = append(groups[k], e)
		}
		for k, add := range groups {
			name := d.key(k.user) + k.part
			v, err := w.value(name)
			if err != nil {
				return false, err
			}
			if v == nil {
				v = &value{User: k.user}
			}
			for _, e := range add {
				v.add(&e.Event, k.part != questionPart)
			}
			if err := w.put(name, v); err != nil {
				return false, err
			}
		}
		if w.meta.Applied == nil {
			w.meta.Applied = map[string]applied{}
		}
		w.meta.Applied[d.writer] = applied{b.seq, now.Unix()}
		w.meta.prune(now)
		return true, nil
	})
}

func (d *docs) deleteUser(ctx context.Context, i int, user string) error {
	return d.change(ctx, i, func(w *write) (bool, error) {
		found := false
		for part := range partLimit {
			name := d.key(user) + part
			_, ok := w.data[name]
			found = found || ok
			delete(w.data, name)
		}
		return found, nil
	})
}

// write is one try to change a shard.
type write struct {
	d    *docs
	i    int
	meta meta
	data map[string][]byte
}

// change reads shard i, lets edit change it and writes it back, again when
// another process wrote in between. edit reports whether there is anything to
// write.
func (d *docs) change(ctx context.Context, i int, edit func(*write) (bool, error)) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := d.shards[i].Load(ctx)
		if err != nil {
			return err
		}
		w := &write{d: d, i: i, data: maps.Clone(snap.Data)}
		if w.data == nil {
			w.data = map[string][]byte{}
		}
		if raw := w.data[metaKey]; len(raw) > 0 {
			switch err := d.open(i, metaKey, raw, &w.meta); {
			case errors.Is(err, errNewer):
				return err
			case err != nil:
				// Sealed with keys that were replaced (a restore), or damaged.
				d.log.Warn("events: the stored event log cannot be read; it starts again", "shard", i, "err", err)
				w.meta = meta{}
			}
		}
		ok, err := edit(w)
		if err != nil || !ok {
			return err
		}
		w.meta.Version = Schema
		if w.data[metaKey], err = d.seal(i, metaKey, w.meta); err != nil {
			return err
		}
		if err := w.fit(); err != nil {
			return err
		}
		err = d.shards[i].Save(ctx, snap, w.data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

func (m *meta) prune(now time.Time) {
	old := now.Add(-appliedKeep).Unix()
	maps.DeleteFunc(m.Applied, func(_ string, a applied) bool { return a.At < old })
	if over := len(m.Applied) - maxApplied; over > 0 {
		ids := slices.SortedFunc(maps.Keys(m.Applied), func(x, y string) int { return cmp.Compare(m.Applied[x].At, m.Applied[y].At) })
		for _, id := range ids[:over] {
			delete(m.Applied, id)
		}
	}
}

// value opens a value; nil when there is none, or none that can be read.
func (w *write) value(name string) (*value, error) {
	raw := w.data[name]
	if len(raw) == 0 {
		return nil, nil
	}
	v := &value{}
	err := w.d.open(w.i, name, raw, v)
	if errors.Is(err, errNewer) {
		return nil, err
	}
	if err != nil {
		w.d.log.Warn("events: stored records cannot be read and are dropped", "shard", w.i, "err", err)
		return nil, nil
	}
	return v, nil
}

// put stores v within the limits of one user, the oldest records dropped.
func (w *write) put(name string, v *value) error {
	v.expire(w.d.now())
	if n := len(v.Records) - partLimit[name[strings.LastIndexByte(name, '.'):]]; n > 0 {
		v.Records = v.Records[n:]
	}
	v.Version = Schema
	for len(v.Records) > 0 {
		raw, err := w.d.seal(w.i, name, v)
		if err != nil {
			return err
		}
		if len(raw) <= maxValue {
			w.data[name] = raw
			return nil
		}
		// About what fits, so that a flood costs few tries.
		keep := len(v.Records) * maxValue / len(raw) * 19 / 20
		v.Records = v.Records[max(1, len(v.Records)-keep):]
	}
	delete(w.data, name)
	return nil
}

func (v *value) expire(now time.Time) {
	old := now.Add(-Retention).UnixMilli()
	v.Records = slices.DeleteFunc(v.Records, func(r record) bool { return r.T < old })
}

func (v *value) dropOldest() { v.Records = v.Records[max(1, len(v.Records)/8):] }

// sweep drops the expired records of every user, and what cannot be read.
func (w *write) sweep() error {
	for _, name := range slices.Sorted(maps.Keys(w.data)) {
		if name == metaKey {
			continue
		}
		v, err := w.value(name)
		if err != nil {
			return err
		}
		if v == nil {
			delete(w.data, name)
			continue
		}
		n := len(v.Records)
		if v.expire(w.d.now()); len(v.Records) == n {
			continue
		}
		if err := w.put(name, v); err != nil {
			return err
		}
	}
	return nil
}

// fit makes the shard fit: ordinary questions go before any refusal, and always
// from the largest value, the oldest first.
func (w *write) fit() error {
	for {
		total, questions := 0, false
		for name, raw := range w.data {
			total += len(raw)
			questions = questions || strings.HasSuffix(name, questionPart)
		}
		if total <= maxStored {
			return nil
		}
		big := ""
		for _, name := range slices.Sorted(maps.Keys(w.data)) {
			if name == metaKey || strings.HasSuffix(name, questionPart) != questions {
				continue
			}
			if big == "" || len(w.data[name]) > len(w.data[big]) {
				big = name
			}
		}
		if big == "" {
			return errors.New("events: the event log does not fit in its store")
		}
		v, err := w.value(big)
		if err != nil {
			return err
		}
		if v == nil {
			delete(w.data, big)
			continue
		}
		v.dropOldest()
		if err := w.put(big, v); err != nil {
			return err
		}
	}
}

// add inserts e in order of time. An identical refusal within MergeWindow of a
// stored one only raises its count.
func (v *value) add(e *Event, mergeSame bool) {
	r := toRecord(e)
	at := len(v.Records)
	for at > 0 && v.Records[at-1].T > r.T {
		at--
	}
	if mergeSame {
		want := identityOf(e)
		same := func(i int) bool {
			o := v.Records[i].event(e.User)
			if identityOf(&o) != want {
				return false
			}
			v.Records[i].Count = o.Count + e.Count
			return true
		}
		window := MergeWindow.Milliseconds()
		for i := at - 1; i >= 0 && r.T-v.Records[i].T < window; i-- {
			if same(i) {
				return
			}
		}
		for i := at; i < len(v.Records) && v.Records[i].T-r.T < window; i++ {
			if same(i) {
				return
			}
		}
	}
	v.Records = slices.Insert(v.Records, at, r)
}

// search returns the newest records of q: all that decide the page and whether
// there is more.
func (d *docs) search(ctx context.Context, q Query) ([]Event, error) {
	first, last := 0, len(d.shards)
	if q.User != "" {
		first = d.shard(q.User)
		last = first + 1
	}
	var out []Event
	for i := first; i < last; i++ {
		snap, err := d.shards[i].Load(ctx)
		if err != nil {
			return nil, err
		}
		for name, raw := range snap.Data {
			question := strings.HasSuffix(name, questionPart)
			if name == metaKey || q.User != "" && !strings.HasPrefix(name, d.key(q.User)+".") ||
				q.Type != "" && question != (q.Type == TypeAIQuestion) {
				continue
			}
			v := &value{}
			if err := d.open(i, name, raw, v); err != nil {
				if errors.Is(err, errNewer) {
					return nil, err
				}
				// Sealed with keys that were replaced (a restore), or damaged.
				d.log.Warn("events: stored records cannot be read", "shard", i, "err", err)
				continue
			}
			for j := range v.Records {
				if e := v.Records[j].event(v.User); q.Match(&e) {
					out = append(out, e)
				}
			}
		}
		out = q.newest(out)
	}
	return out, nil
}

// CheckShard reads every value of a stored shard with the conversation key of
// k9w-keys: a value that does not open, or of a newer format, is an error.
func CheckShard(shard int, data map[string][]byte, convKey []byte) error {
	d := newDocs(make([]store.Backend, 1), convKey, "", time.Now, slog.New(slog.DiscardHandler))
	for name, raw := range data {
		var v any = &value{}
		if name == metaKey {
			v = &meta{}
		}
		if err := d.open(shard, name, raw, v); err != nil {
			if errors.Is(err, errNewer) {
				return store.ErrNewerSchema
			}
			return err
		}
	}
	return nil
}
