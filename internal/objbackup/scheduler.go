package objbackup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/store"
)

// Bucket is what the scheduler needs of a bucket; *objstore.Client has it.
type Bucket interface {
	Put(ctx context.Context, key string, body []byte, o objstore.PutOptions) error
	Get(ctx context.Context, key string) (io.ReadCloser, int64, error)
	Head(ctx context.Context, key string) (objstore.Object, error)
	List(ctx context.Context, prefix string) ([]objstore.Object, error)
	Delete(ctx context.Context, key string) error
}

// Triggers of a run.
const (
	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
)

// Defaults.
const (
	DefaultKeep    = 14
	DefaultCatchup = 6 * time.Hour
	// DefaultPrefix is where the backups go in the bucket.
	DefaultPrefix = "k9w/"
	// SafetyDir is below the prefix: the safety backups of restores from the
	// bucket. Retention never touches them.
	SafetyDir = "safety/"
	// MaxAttempts is how often a scheduled slot is tried before it is given
	// up (the next slot runs as usual), RetryDelay the wait in between.
	MaxAttempts = 3
	RetryDelay  = 15 * time.Minute
	// ClaimTTL is how long a claim keeps the other replicas off.
	ClaimTTL = 30 * time.Minute
	tick     = 30 * time.Second
	// MaxKeep bounds the retention.
	MaxKeep = 1000
)

// ErrBusy: a run is in progress.
var ErrBusy = errors.New("objbackup: a backup to object storage is running")

// Options configure a Scheduler.
type Options struct {
	Bucket Bucket
	// Prefix ends with '/' or is empty.
	Prefix string
	Cron   *Cron
	// Keep is how many scheduled backups stay (the newest).
	Keep int
	// Catchup is how late a missed slot may still run (after a restart).
	Catchup    time.Duration
	Recipients []backup.Recipient
	// NoConversations leaves the assistant's conversations out.
	NoConversations bool
	// Env opens the installation (its raw stores).
	Env func() (*backup.Env, error)
	// State is the store of the shared entry.
	State   store.Backend
	Audit   audit.Auditor
	Log     *slog.Logger
	Now     func() time.Time
	Version string
	// Replica names this process (the pod name).
	Replica string
	// Paused reports a restore holding the lock: no run starts meanwhile.
	Paused func() bool
	// Tick, ClaimTTL and RetryDelay replace the defaults (tests).
	Tick, ClaimTTL, RetryDelay time.Duration
}

// Scheduler runs the scheduled backups of one process.
type Scheduler struct {
	o     Options
	clock claimClock

	mu       sync.Mutex
	cached   State
	cachedOK bool
	running  bool
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// New checks o.
func New(o Options) (*Scheduler, error) {
	switch {
	case o.Bucket == nil || o.Cron == nil || o.Env == nil || o.State == nil:
		return nil, errors.New("objbackup: bucket, schedule, installation and state are required")
	case len(o.Recipients) == 0:
		return nil, errors.New("objbackup: no recipient: set the age public keys (age1...) the backups are encrypted to")
	case o.Keep < 1 || o.Keep > MaxKeep:
		return nil, fmt.Errorf("objbackup: keep must be from 1 to %d", MaxKeep)
	case o.Prefix != "" && (!strings.HasSuffix(o.Prefix, "/") || !objstore.ValidKey(o.Prefix)):
		return nil, errors.New("objbackup: the prefix must be a valid key ending with '/' (or empty)")
	}
	for _, r := range o.Recipients {
		if _, ok := r.(*backup.X25519Recipient); !ok {
			return nil, errors.New("objbackup: scheduled backups are encrypted to public keys only")
		}
	}
	if o.Catchup <= 0 {
		o.Catchup = DefaultCatchup
	}
	if o.Audit == nil {
		o.Audit = audit.Nop{}
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Paused == nil {
		o.Paused = func() bool { return false }
	}
	if o.Tick <= 0 {
		o.Tick = tick
	}
	if o.ClaimTTL <= 0 {
		o.ClaimTTL = ClaimTTL
	}
	if o.RetryDelay <= 0 {
		o.RetryDelay = RetryDelay
	}
	return &Scheduler{o: o}, nil
}

// Start runs the schedule until Stop: a first check at once (a slot missed
// while no replica ran is caught up), then every tick.
func (s *Scheduler) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(s.o.Tick)
		defer t.Stop()
		for {
			s.Tick(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// Stop ends the schedule and waits for a run of this process to end.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	c := s.cancel
	s.mu.Unlock()
	if c != nil {
		c()
	}
	s.wg.Wait()
}

func (s *Scheduler) remember(st State) {
	s.mu.Lock()
	s.cached, s.cachedOK = st, true
	s.mu.Unlock()
}

// Tick runs the slot that is due, if this replica wins it.
func (s *Scheduler) Tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := s.o.Now()
	if st, err := Read(ctx, s.o.State); err == nil {
		s.remember(st)
	}
	if s.o.Paused() {
		return
	}
	slot := s.o.Cron.Prev(now)
	if slot.IsZero() {
		return
	}
	var claim *Claim
	st, err := update(ctx, s.o.State, func(st *State) error {
		claim = nil
		switch {
		case s.clock.active(st.Run, now):
			return errNotNow
		case !slot.After(st.Done):
			return errNotNow
		case now.Sub(slot) > s.o.Catchup:
			return errNotNow
		case st.Retry.Equal(slot) && now.Before(st.RetryAfter):
			return errNotNow
		}
		claim = s.newClaim(TriggerSchedule, slot, now)
		st.Run = claim
		return nil
	})
	if errors.Is(err, errNotNow) {
		s.remember(st)
		return
	}
	if err != nil {
		s.o.Log.Warn("backup schedule: cannot read or claim the slot", "err", err)
		return
	}
	s.remember(st)
	if !s.begin() {
		return
	}
	defer s.end()
	s.run(ctx, claim, "")
}

func (s *Scheduler) newClaim(trigger string, slot, now time.Time) *Claim {
	return &Claim{ID: rand.Text(), Slot: slot, Trigger: trigger, By: s.o.Replica, At: now.UTC(), TTLSeconds: int64(s.o.ClaimTTL / time.Second)}
}

func (s *Scheduler) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *Scheduler) end() {
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

// RunNow starts a backup at once, in the background, unless one runs (on any
// replica): ErrBusy. by names who asked, for the audit log.
func (s *Scheduler) RunNow(ctx context.Context, by string) (*Claim, error) {
	if s.o.Paused() {
		return nil, ErrBusy
	}
	if !s.begin() {
		return nil, ErrBusy
	}
	now := s.o.Now()
	var claim *Claim
	st, err := update(ctx, s.o.State, func(st *State) error {
		if s.clock.active(st.Run, now) {
			return ErrBusy
		}
		claim = s.newClaim(TriggerManual, time.Time{}, now)
		st.Run = claim
		return nil
	})
	if err != nil {
		s.end()
		return nil, err
	}
	s.remember(st)
	s.mu.Lock()
	base := context.Background()
	if s.cancel == nil {
		// Not started (CLI, tests): the run still ends with Stop.
		var c context.CancelFunc
		base, c = context.WithCancel(base)
		s.cancel = c
	}
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.end()
		s.run(base, claim, by)
	}()
	return claim, nil
}

// run makes the backup, uploads it, removes the old ones and records the
// result. Old backups are removed only after the upload succeeded.
func (s *Scheduler) run(ctx context.Context, c *Claim, by string) Result {
	r := Result{ID: c.ID, Trigger: c.Trigger, Slot: c.Slot, By: c.By, Started: s.o.Now().UTC()}
	err := s.upload(ctx, &r)
	if err == nil {
		r.OK = true
		r.Deleted, err = s.prune(ctx, r.Key)
		if err != nil {
			r.PruneError = short(err.Error(), 300)
			s.o.Log.Warn("backup schedule: the backup was uploaded, but old ones could not be removed", "key", r.Key, "err", err)
		}
	} else {
		r.Error = short(err.Error(), 300)
	}
	r.Finished = s.o.Now().UTC()
	s.finish(context.WithoutCancel(ctx), c, r)
	ev := audit.Event{Action: audit.BackupUpload, User: by, Resource: "backup", Name: AuditName(r.Key), Outcome: audit.Success,
		Detail: fmt.Sprintf("trigger=%s bytes=%d sha256=%s deleted=%d", r.Trigger, r.Bytes, short(r.SHA256, 16), r.Deleted)}
	if r.PruneError != "" {
		ev.Detail += " prune=failed"
	}
	if !r.OK {
		ev.Outcome = audit.Failure
		ev.Detail = fmt.Sprintf("trigger=%s error=%s", r.Trigger, errorCode(err))
		s.o.Log.Error("backup schedule: the backup to object storage failed", "trigger", r.Trigger, "err", r.Error)
	} else {
		s.o.Log.Info("backup schedule: backup uploaded", "trigger", r.Trigger, "key", r.Key, "bytes", r.Bytes, "deleted", r.Deleted)
	}
	s.o.Audit.Record(ev)
	return r
}

func (s *Scheduler) upload(ctx context.Context, r *Result) error {
	env, err := s.o.Env()
	if err != nil {
		return fmt.Errorf("opening the installation: %w", err)
	}
	var buf bytes.Buffer
	res, err := backup.Export(ctx, env, &buf, backup.ExportOptions{NoConversations: s.o.NoConversations, Version: s.o.Version, Now: s.o.Now}, backup.MultiRecipient(s.o.Recipients))
	if err != nil {
		return fmt.Errorf("making the backup: %w", err)
	}
	key := s.o.Prefix + backup.FileName(r.Started)
	r.Key = key // also when the upload fails: the status and the audit name it
	meta := map[string]string{"k9w-version": metaValue(s.o.Version), "k9w-sha256": res.SHA256}
	if id := res.Manifest.Installation; id != "" {
		meta["k9w-installation"] = metaValue(id)
	}
	if err := s.o.Bucket.Put(ctx, key, buf.Bytes(), objstore.PutOptions{Meta: meta, IfNoneMatch: true}); err != nil {
		return err
	}
	r.Bytes, r.SHA256 = res.Bytes, res.SHA256
	return nil
}

// backupName matches the scheduled backups directly under the prefix.
var backupName = regexp.MustCompile(`^k9w-backup-\d{8}-\d{6}\.k9wb$`)

// prune removes the scheduled backups beyond the newest Keep. The names
// carry their UTC time, so they sort by age; keep is never the reason the
// backup just uploaded goes (a replica whose clock is behind names it older).
func (s *Scheduler) prune(ctx context.Context, keep string) (int, error) {
	objs, err := s.o.Bucket.List(ctx, s.o.Prefix)
	if err != nil {
		return 0, err
	}
	var names []string
	for _, o := range objs {
		if rest, ok := strings.CutPrefix(o.Key, s.o.Prefix); ok && backupName.MatchString(rest) {
			names = append(names, o.Key)
		}
	}
	slices.Sort(names)
	slices.Reverse(names)
	kept := map[string]bool{keep: true}
	n := 1
	for _, k := range names {
		if n >= s.o.Keep {
			break
		}
		if !kept[k] {
			kept[k] = true
			n++
		}
	}
	deleted := 0
	var errs []error
	for _, k := range names {
		if kept[k] {
			continue
		}
		if err := s.o.Bucket.Delete(ctx, k); err != nil {
			errs = append(errs, err)
			continue
		}
		deleted++
	}
	return deleted, errors.Join(errs...)
}

// finish records the result in the shared entry.
func (s *Scheduler) finish(ctx context.Context, c *Claim, r Result) {
	now := s.o.Now()
	st, err := update(ctx, s.o.State, func(st *State) error {
		if st.Run != nil && st.Run.ID == c.ID {
			st.Run = nil
		}
		if st.Last == nil || !r.Finished.Before(st.Last.Finished) {
			rr := r
			st.Last = &rr
		}
		if r.OK && (st.LastOK == nil || !r.Finished.Before(st.LastOK.Finished)) {
			rr := r
			st.LastOK = &rr
		}
		if c.Trigger != TriggerSchedule {
			return nil
		}
		switch {
		case r.OK:
			if c.Slot.After(st.Done) {
				st.Done = c.Slot
			}
			if !st.Retry.After(c.Slot) {
				st.Retry, st.Attempts, st.RetryAfter = time.Time{}, 0, time.Time{}
			}
		default:
			if st.Retry.Equal(c.Slot) {
				st.Attempts++
			} else {
				st.Retry, st.Attempts = c.Slot, 1
			}
			st.RetryAfter = now.Add(s.o.RetryDelay).UTC()
			if st.Attempts >= MaxAttempts {
				if c.Slot.After(st.Done) {
					st.Done = c.Slot
				}
				st.Retry, st.Attempts, st.RetryAfter = time.Time{}, 0, time.Time{}
			}
		}
		return nil
	})
	if err != nil {
		s.o.Log.Error("backup schedule: cannot record the result", "err", err)
		return
	}
	s.remember(st)
}

// Status is what the admin console shows.
type Status struct {
	Endpoint    string    `json:"endpoint"`
	Bucket      string    `json:"bucket"`
	Prefix      string    `json:"prefix"`
	Credentials string    `json:"credentials"`
	Schedule    string    `json:"schedule"`
	Keep        int       `json:"keep"`
	Recipients  []string  `json:"recipients"`
	NextRun     time.Time `json:"nextRun,omitzero"`
	// Conversations: the assistant's conversations are in the backups.
	Conversations bool    `json:"conversations"`
	Running       *Claim  `json:"running,omitempty"`
	Last          *Result `json:"last,omitempty"`
	LastOK        *Result `json:"lastOK,omitempty"`
	// Warning is the problem the header shows ("" when none).
	Warning string `json:"warning,omitempty"`
}

// Status reads the shared entry.
func (s *Scheduler) Status(ctx context.Context, endpoint, credentials string) (Status, error) {
	st, err := Read(ctx, s.o.State)
	if err != nil {
		return Status{}, err
	}
	s.remember(st)
	now := s.o.Now()
	out := Status{Endpoint: endpoint, Bucket: bucketName(s.o.Bucket), Prefix: s.o.Prefix, Credentials: credentials,
		Schedule: s.o.Cron.String(), Keep: s.o.Keep, NextRun: s.o.Cron.Next(now), Conversations: !s.o.NoConversations,
		Last: st.Last, LastOK: st.LastOK, Warning: s.warning(st, now)}
	for _, r := range s.o.Recipients {
		if x, ok := r.(*backup.X25519Recipient); ok {
			out.Recipients = append(out.Recipients, x.String())
		}
	}
	if s.clock.active(st.Run, now) {
		out.Running = st.Run
	}
	return out, nil
}

func bucketName(b Bucket) string {
	if n, ok := b.(interface{ Bucket() string }); ok {
		return n.Bucket()
	}
	return ""
}

// Warning is the problem of the scheduled backups the header shows to
// administrators, from what this process last read (no store read).
func (s *Scheduler) Warning() string {
	s.mu.Lock()
	st, ok := s.cached, s.cachedOK
	s.mu.Unlock()
	if !ok {
		return ""
	}
	return s.warning(st, s.o.Now())
}

func (s *Scheduler) warning(st State, now time.Time) string {
	if st.Last != nil && !st.Last.OK {
		return fmt.Sprintf("the last backup to object storage failed (%s): %s", st.Last.Finished.UTC().Format(time.RFC3339), st.Last.Error)
	}
	if st.LastOK != nil {
		prev := s.o.Cron.Prev(now)
		period := s.o.Cron.Next(prev).Sub(prev)
		if now.Sub(st.LastOK.Finished) > 2*period+s.o.Catchup {
			return fmt.Sprintf("no backup to object storage since %s", st.LastOK.Finished.UTC().Format(time.RFC3339))
		}
	}
	return ""
}

// Entry is an object of the bucket, as the admin console lists them.
type Entry struct {
	objstore.Object
	// Kind is "scheduled" (a backup under the prefix), "safety" (the safety
	// backup of a restore) or "other".
	Kind string `json:"kind"`
	// Version is the k9w release that wrote it (its metadata; for the newest
	// ones only).
	Version string `json:"version,omitempty"`
}

// maxHeads bounds the objects whose metadata a listing reads.
const maxHeads = 30

// List returns the objects under the prefix, newest first, with the version
// of the newest.
func (s *Scheduler) List(ctx context.Context) ([]Entry, error) {
	return ListBucket(ctx, s.o.Bucket, s.o.Prefix)
}

// ListBucket is List for any bucket and prefix (the CLI).
func ListBucket(ctx context.Context, b Bucket, prefix string) ([]Entry, error) {
	objs, err := b.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(objs))
	for _, o := range objs {
		rest := strings.TrimPrefix(o.Key, prefix)
		kind := "other"
		switch {
		case backupName.MatchString(rest):
			kind = "scheduled"
		case strings.HasPrefix(rest, SafetyDir) && strings.HasSuffix(rest, ".k9wb"):
			kind = "safety"
		}
		out = append(out, Entry{Object: o, Kind: kind})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if c := b.LastModified.Compare(a.LastModified); c != 0 {
			return c
		}
		return strings.Compare(b.Key, a.Key)
	})
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range out {
		if i >= maxHeads || out[i].Kind == "other" {
			continue
		}
		wg.Add(1)
		go func(e *Entry) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if h, err := b.Head(ctx, e.Key); err == nil {
				e.Version = h.Meta["k9w-version"]
			}
		}(&out[i])
	}
	wg.Wait()
	return out, nil
}

// MaxFetch bounds a backup read from the bucket into memory.
const MaxFetch = 128 << 20

// Fetch reads key into memory, at most max bytes.
func Fetch(ctx context.Context, b Bucket, key string, max int64) ([]byte, error) {
	if max <= 0 || max > MaxFetch {
		max = MaxFetch
	}
	rc, n, err := b.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if n > max {
		return nil, fmt.Errorf("object storage: %s is %d bytes, more than %d", key, n, max)
	}
	data, err := io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil {
		return nil, fmt.Errorf("object storage: reading %s: %w", key, err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("object storage: %s is more than %d bytes", key, max)
	}
	return data, nil
}

// SafetyKey is where the safety backup of a restore made at t goes.
func SafetyKey(prefix string, t time.Time) string {
	return prefix + SafetyDir + "k9w-safety-" + t.UTC().Format("20060102-150405") + ".k9wb"
}

// SafetyWriter returns a backup.RestoreOptions.Safety that uploads the safety
// backup to SafetyKey when it is closed, never over an existing object.
func SafetyWriter(ctx context.Context, b Bucket, bucket, prefix string, now func() time.Time) func() (io.WriteCloser, string, error) {
	return func() (io.WriteCloser, string, error) {
		key := SafetyKey(prefix, now())
		return &uploadOnClose{ctx: ctx, b: b, key: key}, "s3://" + bucket + "/" + key, nil
	}
}

type uploadOnClose struct {
	ctx context.Context
	b   Bucket
	key string
	buf bytes.Buffer
}

func (u *uploadOnClose) Write(p []byte) (int, error) { return u.buf.Write(p) }

func (u *uploadOnClose) Close() error {
	return u.b.Put(u.ctx, u.key, u.buf.Bytes(), objstore.PutOptions{IfNoneMatch: true, Meta: map[string]string{"k9w-safety": "true"}})
}

func short(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// metaValue keeps a metadata value to printable ASCII.
func metaValue(s string) string {
	b := []byte(short(s, 100))
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '_'
		}
	}
	return string(b)
}

// errorCode is a short, audit-safe name of what failed.
func errorCode(err error) string {
	var e *objstore.Error
	switch {
	case errors.As(err, &e) && e.Code != "":
		return e.Code
	case errors.As(err, &e):
		return fmt.Sprintf("http-%d", e.Status)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	case errors.Is(err, backup.ErrBusy):
		return "state-busy"
	case err != nil && strings.Contains(err.Error(), "making the backup"):
		return "export"
	case err != nil && strings.Contains(err.Error(), "credentials"), err != nil && strings.Contains(err.Error(), "web identity"):
		return "credentials"
	}
	return "upload"
}

// AuditName is the name an object has in the audit log: its last path
// element (the audit log refuses '/' in names; the prefix is configuration).
func AuditName(key string) string {
	if key == "" {
		return ""
	}
	return path.Base(key)
}
