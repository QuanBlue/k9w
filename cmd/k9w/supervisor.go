package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
)

// built is one app generation, as the supervisor needs it.
type built struct {
	srv      *http.Server
	stop     func(context.Context) error // graceful shutdown of srv and its connections
	close    func()                      // releases the app
	audit    audit.Auditor
	announce func(addr net.Addr)
}

// buildFunc assembles an app for cfg. The real one is app.New plus an
// http.Server; tests supply a fake.
type buildFunc func(ctx context.Context, cfg *config.Config, sup *supervisor) (*built, error)

// generation is a running app.
type generation struct {
	cfg   *config.Config
	file  *settings.File // the settings it was started with
	b     *built
	relay *relay
	errc  chan error
}

// supervisor runs the app and restarts it in the process when the settings
// change: new app first, then the old one drains. It implements app.Supervisor.
// Any failure falls back to the previous working settings; a restart that
// cannot start anything leaves the running server in place.
type supervisor struct {
	args   []string
	getenv func(string) string
	stderr io.Writer
	log    *slog.Logger
	store  *settings.Store // nil: no settings (dev and in-cluster mode, --ignore-settings)
	build  buildFunc
	listen func(addr string) (net.Listener, error)
	now    func() time.Time

	restartTimeout time.Duration // drain time of the old server in a restart
	exitTimeout    time.Duration // drain time at exit

	restartc chan string
	// rekey, if set, reads the keys again before a restart (a restore may
	// have replaced them).
	rekey func()
	// restoreBackoff are the waits between the tries to start after a
	// restore; after the last, the process exits.
	restoreBackoff []time.Duration

	mu        sync.Mutex
	startedAt time.Time
	queued    []audit.Event // rollback audit lines, written once an app exists
}

func newSupervisor(args []string, getenv func(string) string, stderr io.Writer, log *slog.Logger, st *settings.Store, build buildFunc) *supervisor {
	s := &supervisor{
		args: args, getenv: getenv, stderr: stderr, log: log, store: st, build: build,
		listen:         func(a string) (net.Listener, error) { return net.Listen("tcp", a) },
		now:            time.Now,
		restartTimeout: 5 * time.Second,
		exitTimeout:    10 * time.Second,
		restartc:       make(chan string, 1),
		restoreBackoff: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second},
	}
	if st != nil {
		st.OnIntegrity = s.integrityEvent
	}
	return s
}

// integrityEvent logs and queues (for the audit log of the next app) what the
// settings store found in the file: its first signing, or a failed MAC.
func (s *supervisor) integrityEvent(migrated bool) {
	ev := audit.Event{Action: audit.IntegrityViolation, Resource: "settings", Outcome: audit.Denied}
	if migrated {
		ev = audit.Event{Action: audit.IntegrityMigrated, Resource: "settings", Outcome: audit.Success}
		s.log.Warn("integrity migration: the settings file was signed for the first time", "file", s.store.Path())
	} else {
		s.log.Error("integrity violation: the settings file was changed outside k9w; it is ignored and moved aside", "file", s.store.Path())
	}
	s.mu.Lock()
	s.queued = append(s.queued, ev)
	s.mu.Unlock()
}

// app.Supervisor.

// Restart asks for a restart; requests made while one is queued merge into
// it. A restore's reload takes priority: it is never lost behind a queued
// settings restart (only the reload reads the restored keys without falling
// back to the running settings).
func (s *supervisor) Restart(reason string) {
	for {
		select {
		case s.restartc <- reason:
			return
		default:
		}
		select {
		case queued := <-s.restartc:
			if queued == app.RestoreReason {
				reason = queued
			}
		default:
		}
	}
}

// Confirm clears the pending change.
func (s *supervisor) Confirm() error {
	if s.store == nil {
		return settings.ErrNothingPending
	}
	_, err := s.store.Confirm(s.now())
	return err
}

// Pending returns the change awaiting confirmation.
func (s *supervisor) Pending() *settings.Pending {
	if s.store == nil {
		return nil
	}
	f, err := s.store.Load()
	if err != nil {
		return nil
	}
	return f.Pending
}

// RestartedAt is when the running app started.
func (s *supervisor) RestartedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startedAt
}

// Args are the serve arguments without the settings overlay.
func (s *supervisor) Args() []string { return slices.Clone(s.args) }

// Getenv reads the environment the supervisor was started with.
func (s *supervisor) Getenv(k string) string { return s.getenv(k) }

// Store is the settings file.
func (s *supervisor) Store() *settings.Store { return s.store }

// candidate is a set of settings to try. rollback marks one that replaces
// what is on disk: it is saved (and audited) once it starts.
type candidate struct {
	file     *settings.File
	rollback bool
	keys     []string
	details  []string
	failed   bool // the file on disk is unusable: keep a copy aside
	// token names the file as it was read to make the list (settings.Store.Snapshot).
	// A write the candidate causes applies only if the file still is that one: a
	// restore may have replaced it while the candidate was built.
	token string
}

func emptyFile() *settings.File {
	return &settings.File{Version: settings.Version, Values: map[string]string{}}
}

// candidatesFrom lists the settings to try, best first: what is on disk, then
// the previous values of a pending change, then (with fallback) the settings
// the running app has, and at the very first start no settings at all. After a
// restore there is no fallback: the running app's settings are the replaced ones.
func (s *supervisor) candidatesFrom(cur *generation, fallback bool) []candidate {
	if s.store == nil {
		return []candidate{{file: emptyFile()}}
	}
	f, token, err := s.store.Snapshot()
	if err != nil {
		s.log.Error("settings file unusable; starting without it", "file", s.store.Path(), "err", err)
		return []candidate{{file: emptyFile(), rollback: true, failed: true, token: token}}
	}
	var out []candidate
	rolled := func() candidate {
		p := f.Clone()
		keys := p.Pending.Keys
		p.Values, p.Pending = p.Pending.Previous, nil
		return candidate{file: p, rollback: true, keys: keys, details: rollbackDetails(keys, f.Values, p.Values)}
	}
	switch {
	case f.Pending.Expired(s.now()):
		s.log.Warn("a settings change was not confirmed in time; restoring the previous settings", "keys", f.Pending.Keys)
		out = append(out, rolled())
	case f.Pending != nil:
		out = append(out, candidate{file: f}, rolled())
	default:
		out = append(out, candidate{file: f})
		if cur != nil && fallback {
			// The allowlist is changed live by the groups API, so the
			// fallback keeps the one now on disk, not the start-time one.
			prev := keepLiveGroups(cur.file.Values, f.Values)
			if !maps.Equal(prev, f.Values) {
				keys := diffKeys(prev, f.Values)
				out = append(out, candidate{file: &settings.File{Version: settings.Version, Values: prev}, rollback: true, keys: keys, details: rollbackDetails(keys, f.Values, prev)})
			}
		}
	}
	if cur == nil && len(f.Values) > 0 {
		out = append(out, candidate{file: emptyFile(), rollback: true, failed: true})
	}
	for i := range out {
		out[i].token = token
	}
	return out
}

// start builds, listens and serves the first candidate that works. cur, if
// any, keeps running; its listener is reused when the address is the same.
// The returned generation is serving; the caller retires cur.
func (s *supervisor) start(ctx context.Context, cur *generation) (*generation, error) {
	g, _, err := s.startFrom(ctx, cur, true)
	return g, err
}

// startFrom is start with the choice of a fallback. It also returns the token of
// the settings file it read (empty without a store), for a write that must not
// overwrite a file changed since.
func (s *supervisor) startFrom(ctx context.Context, cur *generation, fallback bool) (*generation, string, error) {
	var first error
	cands := s.candidatesFrom(cur, fallback)
	token := ""
	if len(cands) > 0 {
		token = cands[0].token
	}
	for i, c := range cands {
		out := io.Discard
		if cur == nil && i == 0 {
			out = s.stderr
		}
		g, err := s.prepare(ctx, c.file, cur, out)
		if err != nil {
			if i == 0 {
				first = err
			}
			if errors.Is(err, flag.ErrHelp) {
				return nil, token, err
			}
			s.log.Error("cannot start with these settings", "err", err)
			continue
		}
		if c.rollback {
			s.persistRollback(c)
		}
		s.flushAudit(g)
		// Only now can a client reach the generation: the file and the
		// audit log already tell what happened before it.
		s.activate(g)
		return g, token, nil
	}
	return nil, token, first
}

// persistRollback writes a fallback to disk and queues the audit line. It
// writes only if the file is still the one the candidates were made from: a
// restore that landed while the candidate was built has replaced it, and the
// reload that follows the restore must find the restored settings.
func (s *supervisor) persistRollback(c candidate) {
	if s.store == nil {
		return
	}
	token := c.token
	if c.failed {
		switch err := s.store.QuarantineIf(token); {
		case errors.Is(err, settings.ErrChanged):
			s.log.Warn("the settings file changed while the app was started; it is left as it is", "file", s.store.Path())
			s.queueRollback(c)
			return
		case err != nil:
			s.log.Error("cannot move the unusable settings file aside", "err", err)
		default:
			token = "absent" // the file is gone now
		}
	}
	if _, err := s.store.UpdateIf(token, func(f *settings.File) error {
		f.Values, f.Pending = maps.Clone(c.file.Values), nil
		if f.Values == nil {
			f.Values = map[string]string{}
		}
		return nil
	}); errors.Is(err, settings.ErrChanged) {
		s.log.Warn("the settings file changed while the app was started; it is left as it is", "file", s.store.Path())
	} else if err != nil {
		s.log.Error("cannot save the restored settings", "err", err)
	}
	s.queueRollback(c)
}

// queueRollback logs a rollback of the running settings and queues its audit line.
func (s *supervisor) queueRollback(c candidate) {
	s.log.Warn("settings rolled back", "keys", strings.Join(c.keys, ","))
	s.mu.Lock()
	details := c.details
	if len(details) == 0 {
		details = []string{""}
	}
	for _, d := range details {
		s.queued = append(s.queued, audit.Event{Action: audit.SettingsRollback, Resource: "settings", Name: strings.Join(c.keys, ","), Outcome: audit.Success, Detail: d})
	}
	s.mu.Unlock()
}

// flushAudit writes the queued rollback lines to the new app's audit log.
func (s *supervisor) flushAudit(g *generation) {
	s.mu.Lock()
	queued := s.queued
	s.queued = nil
	s.mu.Unlock()
	if g.b.audit == nil {
		return
	}
	for _, e := range queued {
		g.b.audit.Record(e)
	}
}

// prepare loads the config, builds the app and gets the listener, but serves
// nothing yet.
func (s *supervisor) prepare(ctx context.Context, f *settings.File, cur *generation, out io.Writer) (*generation, error) {
	args := append(slices.Clone(s.args), f.Overlay()...)
	cfg, err := config.Load(args, s.getenv, out)
	if err != nil {
		return nil, err
	}
	// A kubeconfig or context set on the web is checked when it is saved, but
	// the file it names is read again at every start, and may have changed:
	// building a client from one that signs in with a command would run it.
	if s.refuseKubeconfig(f) {
		if err := app.KubeconfigPolicy(cfg.Kubeconfig, cfg.Context, func(msg string, err error) { s.log.Warn(msg, "err", err) }); err != nil {
			s.log.Error("the kubeconfig set in the settings is refused", "err", err)
			return nil, fmt.Errorf("kubeconfig from the settings: %w", err)
		}
	}
	b, err := s.build(ctx, cfg, s)
	if err != nil {
		return nil, fmt.Errorf("%s mode: %w", cfg.Mode, err)
	}
	var rl *relay
	if cur != nil && cur.cfg.Listen == cfg.Listen {
		rl = cur.relay
	} else {
		ln, err := s.listen(cfg.Listen)
		switch {
		case err == nil:
			rl = newRelay(ln)
		case cur != nil && errors.Is(err, syscall.EADDRINUSE) && samePort(cur.cfg.Listen, cfg.Listen):
			// Another host on the port the running server holds: its socket
			// has to go first. It comes back if this one cannot be opened.
			if err := cur.relay.swap(s.listen, cfg.Listen); err != nil {
				b.close()
				return nil, err
			}
			rl = cur.relay
		default:
			b.close()
			return nil, err
		}
	}
	return &generation{cfg: cfg, file: f, b: b, relay: rl, errc: make(chan error, 1)}, nil
}

// samePort reports whether two listen addresses use one port, other than "any".
func samePort(a, b string) bool {
	_, pa, errA := net.SplitHostPort(a)
	_, pb, errB := net.SplitHostPort(b)
	return errA == nil && errB == nil && pa == pb && pa != "0"
}

// refuseKubeconfig reports whether the settings set a kubeconfig or context,
// which then must pass app.KubeconfigPolicy (one given on the command line is
// the operator's, as at the first start).
func (s *supervisor) refuseKubeconfig(f *settings.File) bool {
	_, kc := f.Values["kubeconfig"]
	_, cx := f.Values["context"]
	return kc || cx
}

// activate starts serving g; from here on the old generation gets no new
// connections.
func (s *supervisor) activate(g *generation) {
	v := g.relay.view()
	go func() { g.errc <- g.b.srv.Serve(v) }()
	s.mu.Lock()
	s.startedAt = s.now()
	s.mu.Unlock()
	if g.b.announce != nil {
		g.b.announce(g.relay.Addr())
	}
}

// retire drains and releases an old generation after its successor serves.
func (s *supervisor) retire(old, next *generation) {
	if next == nil || old.relay != next.relay {
		_ = old.relay.Close()
	}
	timeout := s.restartTimeout
	if next == nil {
		timeout = s.exitTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := old.b.stop(ctx); err != nil {
		s.log.Warn("shutdown did not finish; some audit lines may be missing", "err", err)
	}
	old.b.close()
}

// run starts the app and keeps it running until ctx ends. stop releases the
// signal handling, so that a second signal ends the process at once.
func (s *supervisor) run(ctx context.Context, stop func()) int {
	cur, err := s.start(ctx, nil)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(s.stderr, "k9w: %v\n", err)
		return 1
	}
	for {
		timer := s.pendingTimer()
		select {
		case <-ctx.Done():
			timer.Stop()
			s.log.Info("shutting down")
			stop()
			s.retire(cur, nil)
			return 0
		case err := <-cur.errc:
			timer.Stop()
			if !errors.Is(err, http.ErrServerClosed) {
				s.log.Error("server failed", "err", err)
				s.retire(cur, nil)
				return 1
			}
			// Only a retired server returns this; the loop has replaced it.
			continue
		case reason := <-s.restartc:
			timer.Stop()
			if reason == app.RestoreReason {
				next, ok := s.reloadAfterRestore(ctx, cur)
				if !ok {
					s.retire(cur, nil)
					return 1
				}
				cur = next
				continue
			}
			cur = s.restart(ctx, cur, reason)
		case <-timer.C:
			// Deadline reached. A confirm in between cleared the pending
			// change on disk; then there is nothing to do.
			if p := s.Pending(); p.Expired(s.now()) {
				cur = s.restart(ctx, cur, "unconfirmed settings change")
			}
		}
	}
}

// reloadAfterRestore replaces cur by a generation built from the restored
// state. It never falls back to cur or to its settings: they hold the replaced
// keys (cur's writes are refused). It tries again with backoff; if nothing
// starts, ok is false and run exits non-zero, so that the pod (or whoever
// runs k9w) starts it again, from the restored state.
func (s *supervisor) reloadAfterRestore(ctx context.Context, cur *generation) (_ *generation, ok bool) {
	for i := 0; ; i++ {
		s.log.Info("restarting", "reason", app.RestoreReason, "attempt", i+1)
		if s.rekey != nil {
			s.rekey()
		}
		next, _, err := s.startFrom(ctx, cur, false)
		if err == nil {
			s.retire(cur, next)
			return next, true
		}
		if i >= len(s.restoreBackoff) {
			s.log.Error("the state was restored, but this server cannot start with it; exiting, to start again from the restored state", "err", err)
			return cur, false
		}
		s.log.Warn("the start after a restore failed; trying again", "err", err, "in", s.restoreBackoff[i])
		t := time.NewTimer(s.restoreBackoff[i])
		select {
		case <-ctx.Done():
			t.Stop()
			return cur, true // the loop shuts down
		case <-t.C:
		}
	}
}

// restart replaces cur by a new generation. If nothing can start, cur stays.
func (s *supervisor) restart(ctx context.Context, cur *generation, reason string) *generation {
	s.log.Info("restarting", "reason", reason)
	if s.rekey != nil {
		s.rekey()
	}
	next, token, err := s.startFrom(ctx, cur, true)
	if err != nil {
		s.log.Error("restart failed; the running server stays", "err", err)
		if s.store != nil {
			// Make the file match what is running, unless it is not the file
			// the restart read: a restore may have replaced it meanwhile.
			_, err := s.store.UpdateIf(token, func(f *settings.File) error {
				had := f.Pending != nil
				live := f.Values
				*f = *cur.file.Clone()
				f.Values = keepLiveGroups(f.Values, live)
				if !had {
					f.Pending = nil // already confirmed (or none)
				}
				return nil
			})
			if errors.Is(err, settings.ErrChanged) {
				s.log.Warn("the settings file changed while the restart was tried; it is left as it is", "file", s.store.Path())
			}
		}
		return cur
	}
	s.retire(cur, next)
	return next
}

// pendingTimer fires when the pending change's deadline passes; it never
// fires if none is pending.
func (s *supervisor) pendingTimer() *time.Timer {
	d := 365 * 24 * time.Hour
	if p := s.Pending(); p != nil {
		d = max(0, p.Deadline.Sub(s.now())) + 100*time.Millisecond
	}
	return time.NewTimer(d)
}

// rollbackDetails says what a rollback puts back: the rejected value was, the
// restored one is. A setting absent from a file is its flag or default.
func rollbackDetails(keys []string, rejected, restored map[string]string) []string {
	val := func(m map[string]string, k string) string {
		if v, ok := m[k]; ok {
			return v
		}
		return "default"
	}
	var cs []settings.Change
	for _, k := range keys {
		cs = append(cs, settings.Change{Key: k, Old: val(rejected, k), New: val(restored, k)})
	}
	return settings.AuditDetails(cs)
}

// keepLiveGroups returns a copy of vals whose "groups" value is the one in
// live. The groups API persists the allowlist without a restart, so a fallback
// to the start-time values must not undo groups created or deleted since.
func keepLiveGroups(vals, live map[string]string) map[string]string {
	out := maps.Clone(vals)
	if out == nil {
		out = map[string]string{}
	}
	if v, ok := live["groups"]; ok {
		out["groups"] = v
	} else {
		delete(out, "groups")
	}
	return out
}

// diffKeys lists the keys whose value differs between a and b.
func diffKeys(a, b map[string]string) []string {
	var out []string
	for _, k := range settings.Keys {
		va, oka := a[k.Name]
		vb, okb := b[k.Name]
		if oka != okb || va != vb {
			out = append(out, k.Name)
		}
	}
	return out
}
