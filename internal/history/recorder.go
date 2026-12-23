package history

// The recorder: what it knows of the objects now, the queue of changes to
// store, and one writer. Nothing here blocks a request or a watch.

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// Defaults of the limits.
const (
	DefaultRetention   = 30 * 24 * time.Hour
	DefaultMaxVersions = 50
)

const (
	// maxCacheBytes and maxCacheObjects bound what is kept in memory to show
	// the state before a first change.
	maxCacheBytes   = 16 << 20
	maxCacheObjects = 50_000
	queueSize       = 1024
	maxPending      = 512
	maxPendingBytes = 8 << 20
	writeTimeout    = 20 * time.Second
)

// writeDelay is how long the writer gathers changes before it stores them;
// a variable so that tests can shorten it.
var writeDelay = time.Second

// Options of New.
type Options struct {
	// Shards are the stores of the documents (at least one).
	Shards []store.Backend
	// Key is a secret of the installation, shared by its replicas: the
	// documents are sealed and Secret values hashed with keys derived from it.
	// Nil (dev mode, memory only) stores the documents unsealed.
	Key []byte
	// Client returns the client with k9w's own credentials that watches.
	Client func() (*kube.Client, error)
	// Own reports objects of k9w itself, which are never recorded.
	Own         func(gvr kube.GVR, ns, name string) bool
	Retention   time.Duration
	MaxVersions int
	Logger      *slog.Logger
	Now         func() time.Time
	// Poll replaces how often the stored switch of the Secret history is read
	// again (tests).
	Poll time.Duration
}

type cached struct {
	hash, rv, uid, manager string
	at                     int64
	packed                 []byte // the body, deflated; nil when over the budget
}

// Recorder records and serves the history.
type Recorder struct {
	docs    *docStore
	hashKey []byte
	client  func() (*kube.Client, error)
	own     func(gvr kube.GVR, ns, name string) bool
	log     *slog.Logger
	now     func() time.Time

	mu         sync.Mutex
	cache      map[string]cached
	cacheBytes int
	stored     map[string]string // hash of the newest stored version
	status     map[kube.GVR]string
	dropped    int
	cancel     context.CancelFunc
	// secretsOn is the switch of the Secret history; secretsAllowed says the
	// last list of the Secrets was answered.
	secretsOn, secretsAllowed bool

	// ctl serializes starting and stopping the watch of the Secrets; it guards
	// run, secretStop and secretDone.
	ctl        sync.Mutex
	run        *watching
	secretStop context.CancelFunc
	secretDone chan struct{}
	poll       time.Duration

	queue chan entry
	flush chan chan struct{}
	wg    sync.WaitGroup // the watches
	once  sync.Once
	stop  chan struct{} // ends the writer
	done  chan struct{} // the writer ended
}

func derive(key []byte, purpose string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(purpose))
	return m.Sum(nil)
}

// New returns a recorder with its writer running. Start begins the watches.
// Secrets are not recorded until SetSecrets (or the stored switch) says so.
func New(o Options) *Recorder {
	if o.Retention <= 0 {
		o.Retention = DefaultRetention
	}
	if o.MaxVersions <= 0 {
		o.MaxVersions = DefaultMaxVersions
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Poll <= 0 {
		o.Poll = settingsPoll
	}
	if o.Own == nil {
		o.Own = func(kube.GVR, string, string) bool { return false }
	}
	r := &Recorder{
		client: o.Client, own: o.Own, log: o.Logger, now: o.Now, poll: o.Poll,
		cache: map[string]cached{}, stored: map[string]string{}, status: map[kube.GVR]string{},
		queue: make(chan entry, queueSize), flush: make(chan chan struct{}),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	r.docs = &docStore{shards: o.Shards, keep: o.Retention, max: o.MaxVersions, now: o.Now, log: o.Logger}
	if o.Key != nil {
		r.docs.key, r.hashKey = derive(o.Key, "k9w history seal"), derive(o.Key, "k9w history hash")
	} else {
		r.hashKey = make([]byte, 32)
		_, _ = rand.Read(r.hashKey)
	}
	go r.write()
	return r
}

// Own reports whether the object is k9w's own and so not recorded.
func (r *Recorder) Own(gvr kube.GVR, ns, name string) bool {
	// Whatever the release is called, the history's own Secrets, and those
	// of the events and of the statistics per user, are never recorded: they are
	// written often, and every write of one would be a change to record.
	if gvr.Group == "" && gvr.Resource == "secrets" &&
		(name == store.UserStatsSecretName || strings.HasPrefix(name, store.HistorySecretPrefix) || strings.HasPrefix(name, store.EventsSecretPrefix)) {
		return true
	}
	return r.own(gvr, ns, name)
}

// skipped objects are noise: Helm keeps its releases in Secrets, and the token
// of a ServiceAccount is written by the cluster.
func skipped(k Kind, obj kube.Object) bool {
	if !k.IsSecret() {
		return false
	}
	t, _ := obj["type"].(string)
	return t == "helm.sh/release.v1" || t == "kubernetes.io/service-account-token"
}

type state struct {
	key string
	v   Version
}

func keyOf(k Kind, obj kube.Object) (key, ns, name string) {
	meta, _ := obj["metadata"].(map[string]any)
	ns, _ = meta["namespace"].(string)
	name, _ = meta["name"].(string)
	return k.key(ns, name), ns, name
}

// stateOf normalizes an object; ok is false for one that is not recorded.
func (r *Recorder) stateOf(k Kind, obj kube.Object) (state, bool) {
	key, ns, name := keyOf(k, obj)
	if name == "" || r.Own(k.GVR, ns, name) || skipped(k, obj) {
		return state{}, false
	}
	body, hash, err := Canonical(Normalize(k, obj, r.hashKey))
	if err != nil {
		return state{}, false
	}
	if len(body) > MaxBody {
		body = ""
	}
	meta, _ := obj["metadata"].(map[string]any)
	uid, _ := meta["uid"].(string)
	rv, _ := meta["resourceVersion"].(string)
	return state{key: key, v: Version{T: r.now().UnixMilli(), UID: uid, RV: rv, Hash: hash, Body: body, Manager: Manager(obj)}}, true
}

// Observe takes the state of an object as a list or a watch shows it. A change
// of what is stored is recorded as made outside k9w.
func (r *Recorder) Observe(k Kind, obj kube.Object) {
	s, ok := r.stateOf(k, obj)
	if !ok {
		return
	}
	r.mu.Lock()
	if k.IsSecret() && !r.secretsOn {
		r.mu.Unlock()
		return
	}
	old, known := r.cache[s.key]
	// A status change leaves the hash as it was.
	if known && old.hash == s.v.Hash {
		r.mu.Unlock()
		return
	}
	stored, has := r.stored[s.key]
	r.remember(s)
	r.mu.Unlock()
	switch {
	case known:
		r.enqueue(entry{key: s.key, v: s.v, prev: unpack(old)})
	case has && stored != s.v.Hash:
		// It changed while k9w was not watching.
		r.enqueue(entry{key: s.key, v: s.v})
	}
}

// Written records the state an account's write through k9w left.
func (r *Recorder) Written(k Kind, obj kube.Object, user, via string) {
	s, ok := r.stateOf(k, obj)
	if !ok || user == "" {
		return
	}
	s.v.User, s.v.Via, s.v.Manager = user, via, ""
	e := entry{key: s.key, v: s.v}
	r.mu.Lock()
	// A Secret is recorded only while the switch is on and k9w may watch
	// Secrets.
	if k.IsSecret() && (!r.secretsOn || !r.secretsAllowed) {
		r.mu.Unlock()
		return
	}
	old, known := r.cache[s.key]
	switch {
	case known && old.hash == s.v.Hash:
		e.noop = true
	case known:
		e.prev = unpack(old)
		r.remember(s)
	}
	r.mu.Unlock()
	r.enqueue(e)
}

// Forget drops a deleted object from the memory; its history stays.
func (r *Recorder) Forget(k Kind, obj kube.Object) {
	key, _, _ := keyOf(k, obj)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forget(key)
}

// forget drops one object; r.mu is held.
func (r *Recorder) forget(key string) {
	if old, ok := r.cache[key]; ok {
		r.cacheBytes -= len(old.packed)
		delete(r.cache, key)
	}
}

// remember keeps the state of an object; r.mu is held.
func (r *Recorder) remember(s state) {
	r.forget(s.key)
	if len(r.cache) >= maxCacheObjects {
		return
	}
	c := cached{hash: s.v.Hash, rv: s.v.RV, uid: s.v.UID, manager: s.v.Manager, at: s.v.T}
	if s.v.Body != "" && r.cacheBytes < maxCacheBytes {
		c.packed = pack(s.v.Body)
		r.cacheBytes += len(c.packed)
	}
	r.cache[s.key] = c
}

var packers = sync.Pool{New: func() any { w, _ := flate.NewWriter(nil, flate.BestSpeed); return w }}

func pack(s string) []byte {
	var b bytes.Buffer
	w := packers.Get().(*flate.Writer)
	defer packers.Put(w)
	w.Reset(&b)
	_, _ = io.WriteString(w, s)
	_ = w.Close()
	return bytes.Clone(b.Bytes())
}

// unpack is the cached state as the version before a change; nil without a body.
func unpack(c cached) *Version {
	if c.packed == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(c.packed)), MaxBody+1))
	if err != nil {
		return nil
	}
	return &Version{T: c.at, UID: c.uid, RV: c.rv, Hash: c.hash, Body: string(b), Manager: c.manager}
}

func (r *Recorder) enqueue(e entry) {
	select {
	case r.queue <- e:
	default:
		r.mu.Lock()
		r.dropped++
		n := r.dropped
		r.mu.Unlock()
		if n == 1 || n%100 == 0 {
			r.log.Warn("history: changes arrive faster than they can be stored; some are not recorded", "dropped", n)
		}
	}
}

func size(e entry) int {
	n := len(e.v.Body)
	if e.prev != nil {
		n += len(e.prev.Body)
	}
	return n
}

// batch is what the writer has not stored yet, bounded.
type batch struct {
	entries []entry
	bytes   int
}

func (b *batch) add(e entry) {
	b.entries, b.bytes = append(b.entries, e), b.bytes+size(e)
	for len(b.entries) > maxPending || b.bytes > maxPendingBytes && len(b.entries) > 1 {
		b.bytes -= size(b.entries[0])
		b.entries = b.entries[1:]
	}
}

// write is the one writer: it gathers what arrives for a moment and stores it,
// shard by shard. What cannot be stored is tried again, within bounds.
func (r *Recorder) write() {
	defer close(r.done)
	var pending batch
	var timer <-chan time.Time
	delay := writeDelay
	commit := func() {
		timer = nil
		for drained := false; !drained; {
			select {
			case e := <-r.queue:
				pending.add(e)
			default:
				drained = true
			}
		}
		byShard := map[int][]entry{}
		for _, e := range pending.entries {
			i := r.docs.shard(e.key)
			byShard[i] = append(byShard[i], e)
		}
		pending = batch{}
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		failed := false
		for i, es := range byShard {
			if err := r.docs.add(ctx, i, es); err != nil {
				r.log.Warn("history: cannot store changes; they are tried again", "shard", i, "err", err)
				failed = true
				for _, e := range es {
					pending.add(e)
				}
				continue
			}
			r.mu.Lock()
			for _, e := range es {
				if !e.noop {
					r.stored[e.key] = e.v.Hash
				}
			}
			r.mu.Unlock()
		}
		if failed {
			delay = min(2*delay, time.Minute)
			timer = time.After(delay)
		} else {
			delay = writeDelay
		}
	}
	for {
		select {
		case e := <-r.queue:
			pending.add(e)
			if timer == nil {
				timer = time.After(delay)
			}
		case <-timer:
			commit()
		case done := <-r.flush:
			commit()
			close(done)
		case <-r.stop:
			commit()
			return
		}
	}
}

// Flush stores what is waiting, or gives up when ctx ends.
func (r *Recorder) Flush(ctx context.Context) {
	if r == nil {
		return
	}
	done := make(chan struct{})
	select {
	case r.flush <- done:
	case <-ctx.Done():
		return
	case <-r.done:
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Close stops the watches and stores what is waiting.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		cancel := r.cancel
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		// No watch of the Secrets is started from here on.
		r.ctl.Lock()
		r.run = nil
		r.ctl.Unlock()
		r.wg.Wait()
		close(r.stop)
		<-r.done
	})
}

// Versions returns the recorded versions of an object, oldest first.
func (r *Recorder) Versions(ctx context.Context, k Kind, ns, name string) ([]*Version, error) {
	if r.Own(k.GVR, ns, name) {
		return nil, nil
	}
	return r.docs.versions(ctx, k.key(ns, name))
}

// State is the normalized form of an object and its hash, to compare it with
// the versions.
func (r *Recorder) State(k Kind, obj kube.Object) (kube.Object, string, error) {
	o := Normalize(k, obj, r.hashKey)
	_, hash, err := Canonical(o)
	return o, hash, err
}
