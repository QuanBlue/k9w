package ai

// How the Service keeps its conversations in the ConvStore (ADR 0014).
//
// The conversations in Service.convs are a cache of the store. A finished turn
// marks its conversation dirty and saves it before the "done" event (a save
// that fails is tried again), so that the next message may reach any replica.
// Other changes are saved after convSaveDelay. A turn that is still running lives only here: a replica that dies
// in it loses that turn and nothing before it. Before a conversation is used
// it is read again from the store unless this replica has unsaved changes, so
// whichever replica gets the next question continues it.
//
// Two tabs (or replicas) that continue the same conversation: each save names
// the write it is based on (conv.seq). The second one is refused, its copy
// dropped, and the browser that sends the next turn with the revision it was
// given (ClientTurn.Rev) is told to reload.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	// convSaveDelay is how long a finished turn waits before it is saved, so
	// that changes close together make one write.
	convSaveDelay = 2 * time.Second
	// convSweepEvery is how often the retention runs.
	convSweepEvery = 10 * time.Minute
)

// convRetryDelay is the wait before a failed save is tried again (a variable
// for the tests).
var convRetryDelay = 5 * time.Second

// errConvBusy: a save that must store now could not, because a turn runs on
// the conversation (its state is written when the turn ends).
var errConvBusy = errors.New("ai: the conversation has a running turn")

const (
	noteConflict = "This conversation was just updated in another tab or window. Reload it to continue."
	noteConvRead = "The stored conversations cannot be read just now. Try again in a moment."
)

// SetConversations makes cs the store of the conversations. It is called once,
// before the service serves; without it conversations stay in memory.
func (s *Service) SetConversations(cs *ConvStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cs != nil || cs == nil || s.closed {
		return
	}
	s.cs = cs
	ctx, cancel := context.WithCancel(context.Background())
	s.stopSweep = cancel
	go s.sweepStored(ctx)
}

// ConversationStore says where the conversations are kept: ConvSecret,
// ConvFile, or "memory".
func (s *Service) ConversationStore() string {
	if s.cs == nil {
		return "memory"
	}
	return s.cs.Kind()
}

func (s *Service) sweepStored(ctx context.Context) {
	t := time.NewTicker(convSweepEvery)
	defer t.Stop()
	for {
		n, err := s.cs.Sweep(ctx, s.inUse)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("ai: the retention of the stored conversations failed", "err", err)
		}
		if n > 0 {
			s.log.Info("ai: stored conversations deleted by retention", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// inUse reports whether this replica has unsaved changes or a running turn
// on conversation id.
func (s *Service) inUse(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.convs[id]
	return c != nil && (c.running || c.dirty)
}

// newRev is the revision of a conversation after a turn: a counter, so it can
// be told apart in logs, and random bits, so two replicas that both continued
// revision n never give the same one.
func newRev(prev string) string {
	n := 0
	_, _ = fmt.Sscanf(prev, "%d.", &n)
	return fmt.Sprintf("%d.%s", n+1, newID()[:8])
}

// cardIDFor is a new card ID in the shard of conversation conv, so that the
// replica a write lands on finds the proposal by reading one shard.
func cardIDFor(conv string) string {
	want := shardOf(conv)
	for {
		id := newID()
		if shardOf(id) == want {
			return id
		}
	}
}

// recordLocked is c as it is stored. The caller holds Service.mu.
func (c *conv) recordLocked() *convRecord {
	rec := &convRecord{
		V: convRecordVersion, ID: c.id, Key: c.key, User: c.user, Cluster: c.cluster, Rev: c.rev,
		Model: c.model, Title: c.title, Last: c.last.UTC(), Born: c.born.UTC(), History: slices.Clone(c.history), Size: c.size,
		Items: slices.Clone(c.items), Usage: c.usage, NS: c.ns, Goal: c.goal, Memo: c.memo, CtxUsed: c.ctxUsed, CtxMax: c.ctxMax,
	}
	if p := c.pend; p != nil {
		rec.Pend = &pendRec{
			Kind: p.kind, Calls: slices.Clone(p.calls), Pre: slices.Clone(p.pre), Idx: p.idx, Question: p.question,
			Card: p.card, ItemIdx: p.itemIdx, Expires: p.expires, Used: p.used, Finished: p.finished,
			Conflicted: p.conflicted, ExecOutcome: p.execOutcome, ExecDetail: p.execDetail,
		}
	}
	return rec
}

// convFromRecord rebuilds a conversation read from the store at write seq.
func convFromRecord(rec *convRecord, seq uint64) *conv {
	c := &conv{
		id: rec.ID, key: rec.Key, user: rec.User, cluster: rec.Cluster, rev: rec.Rev, seq: seq,
		model: rec.Model, title: rec.Title, last: rec.Last, born: rec.Born, history: rec.History, size: rec.Size,
		items: rec.Items, usage: rec.Usage, ns: rec.NS, goal: rec.Goal, memo: rec.Memo, ctxUsed: rec.CtxUsed, ctxMax: rec.CtxMax,
	}
	if p := rec.Pend; p != nil && validPend(p, len(rec.Items)) {
		c.pend = &pending{
			kind: p.Kind, calls: p.Calls, pre: p.Pre, idx: p.Idx, question: p.Question, card: p.Card,
			itemIdx: p.ItemIdx, expires: p.Expires, used: p.Used, finished: p.Finished,
			conflicted: p.Conflicted, execOutcome: p.ExecOutcome, execDetail: p.ExecDetail,
		}
	}
	return c
}

// validPend checks the indexes of a stored pending before they are used.
func validPend(p *pendRec, items int) bool {
	return (p.Kind == "question" || p.Kind == "proposal") && p.Idx >= 0 && p.Idx < len(p.Calls) &&
		len(p.Pre) == len(p.Calls) && p.ItemIdx >= 0 && p.ItemIdx < items
}

// pendingProp is the card ID c waits on, for the plain header.
func (c *conv) pendingProp() string {
	if c.pend != nil && c.pend.kind == "proposal" {
		return c.pend.card.ID
	}
	return ""
}

// markDirtyLocked notes a change of c to save after delay. The caller holds
// Service.mu.
func (s *Service) markDirtyLocked(c *conv, delay time.Duration) {
	if s.cs == nil || s.closed || s.convs[c.id] != c {
		return
	}
	c.dirty = true
	c.gen++
	if c.saveTimer != nil {
		c.saveTimer.Stop()
	}
	c.saveTimer = time.AfterFunc(delay, func() { s.saveLater(c) })
}

func (s *Service) saveLater(c *conv) {
	ctx, cancel := context.WithTimeout(context.Background(), convStoreTimeout)
	defer cancel()
	s.retryAfter(c, s.save(ctx, c, false))
}

// retryAfter schedules another save of c after a save that failed for a
// reason that may pass (the store could not be reached), so that the copy
// does not stay unsaved, and kept out of refresh and retention, for good.
func (s *Service) retryAfter(c *conv, err error) {
	if err == nil || errors.Is(err, errConvConflict) || errors.Is(err, errConvTooBig) ||
		errors.Is(err, errConvDeleted) || errors.Is(err, errConvBusy) {
		return
	}
	s.log.Warn("ai: a conversation could not be saved; trying again", "err", err)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.convs[c.id] == c && c.dirty {
		if c.saveTimer != nil {
			c.saveTimer.Stop()
		}
		c.saveTimer = time.AfterFunc(convRetryDelay, func() { s.saveLater(c) })
	}
}

// save writes c when it has unsaved changes and no running turn. It returns
// errConvConflict when the stored conversation changed elsewhere (c is then
// dropped here) or c is no longer this replica's copy. With must, a running
// turn is errConvBusy instead of a quiet skip: the caller needs the state
// stored now.
func (s *Service) save(ctx context.Context, c *conv, must bool) error {
	if !lockCtx(ctx, &c.saveMu) {
		return ctx.Err()
	}
	defer c.saveMu.Unlock()
	s.mu.Lock()
	if s.convs[c.id] != c {
		s.mu.Unlock()
		return errConvConflict
	}
	if c.running {
		s.mu.Unlock()
		if must {
			return errConvBusy
		}
		return nil
	}
	if !c.dirty {
		// Written already, by a save that started after the change.
		s.mu.Unlock()
		return nil
	}
	rec, base, gen, last, prop := c.recordLocked(), c.seq, c.gen, c.last, c.pendingProp()
	s.mu.Unlock()

	seq, err := s.cs.put(ctx, rec, base, last, prop)

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err == nil:
		if s.convs[c.id] == c {
			c.seq = seq
			c.local = false
			if c.gen == gen {
				c.dirty = false
			}
		}
		if base == 0 {
			// A new conversation: the account keeps its most recent ones.
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 4*convStoreTimeout)
				defer cancel()
				if err := s.cs.trimOwner(ctx, rec.User, rec.ID); err != nil {
					s.log.Warn("ai: the conversations of an account could not be trimmed", "err", err)
				}
			}()
		}
		return nil
	case errors.Is(err, errConvConflict), errors.Is(err, errConvDeleted):
		if errors.Is(err, errConvDeleted) {
			s.log.Info("ai: a conversation started before its owner's conversations were deleted is dropped")
		} else {
			s.log.Info("ai: a conversation was changed on another replica or tab; this copy is dropped")
		}
		if s.convs[c.id] == c && !c.running {
			s.dropLocked(c)
		}
		c.dirty = false
		return errConvConflict
	case errors.Is(err, errConvTooBig):
		// Kept here, not read from the store, until it is idle: the stored
		// copy, if any, is the last one that fitted.
		s.log.Warn("ai: a conversation is too large to store; this replica keeps it until it is idle")
		if s.convs[c.id] == c {
			c.local = true
		}
		c.dirty = false
		return err
	}
	return err
}

// doneSaveTimeout bounds how long the end of a turn waits for its save.
const doneSaveTimeout = 3 * time.Second

// saveBeforeDone writes the conversation of a turn that just ended. A failure
// is tried again later, like a timed save.
func (s *Service) saveBeforeDone(c *conv) {
	if s.cs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), doneSaveTimeout)
	defer cancel()
	s.retryAfter(c, s.save(ctx, c, false))
}

// waitSave returns once a save of c that is writing has ended.
func (c *conv) waitSave() {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
}

// saveNow writes c at once (proposal decisions, which another replica may
// check next). With must, a running turn makes it fail (errConvBusy) instead
// of leaving the write to the end of the turn. A failure that may pass is
// tried again later, like a timed save.
func (s *Service) saveNow(c *conv, must bool) error {
	if s.cs == nil {
		return nil
	}
	s.mu.Lock()
	if c.saveTimer != nil {
		c.saveTimer.Stop()
	}
	c.dirty = true
	c.gen++
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), convStoreTimeout)
	defer cancel()
	err := s.save(ctx, c, must)
	s.retryAfter(c, err)
	return err
}

// lockCtx locks mu, or gives up when ctx ends: a save waits for the one
// writing before it, which may be stuck on a store that does not answer.
func lockCtx(ctx context.Context, mu *sync.Mutex) bool {
	for !mu.TryLock() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
	return true
}

// flushAll saves every conversation with unsaved changes (shutdown) within
// d; what is not written by then is lost, and logged.
func (s *Service) flushAll(cs []*conv, d time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	for i, c := range cs {
		if ctx.Err() != nil {
			s.log.Warn("ai: conversations not saved at shutdown: no time left", "count", len(cs)-i)
			return
		}
		if err := s.save(ctx, c, false); err != nil && !errors.Is(err, errConvConflict) {
			s.log.Warn("ai: a conversation could not be saved at shutdown", "err", err)
		}
	}
}

// closeFlushTimeout bounds the saves of Close: it runs after the requests
// drained, within the pod's grace period (see App.CloseWithin).
const closeFlushTimeout = 5 * time.Second

// refresh makes the cached copy of conversation conv of id the stored one,
// unless this replica has unsaved changes or a running turn on it. A
// conversation that is no longer stored leaves the cache. The copy counts as
// used now, so the sweep that follows does not drop what was just read.
func (s *Service) refresh(ctx context.Context, id kube.Identity, conv string) error {
	if s.cs == nil || !validConvID(conv) {
		return nil
	}
	key := id.Key()
	s.mu.Lock()
	c := s.convs[conv]
	busy := c != nil && (c.running || c.dirty || c.local)
	if busy && c.key == key {
		c.touched = s.now()
	}
	s.mu.Unlock()
	if busy {
		s.dropDeleted(ctx, key, conv)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, convStoreTimeout)
	defer cancel()
	rec, meta, found, err := s.cs.get(ctx, conv, id.Username, id.Cluster)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c = s.convs[conv]
	if c != nil && (c.running || c.dirty || c.local) {
		return nil
	}
	if !found || rec.Key != key {
		if c != nil && c.key == key {
			s.dropLocked(c)
		}
		return nil
	}
	if c != nil {
		if c.seq == meta.Seq {
			c.touched = s.now()
			return nil
		}
		s.dropLocked(c)
	}
	// The cache keeps its bounds (an idle copy makes room); the stored copy
	// is what counts, so a full cache still takes it.
	s.makeRoomLocked(key)
	c = convFromRecord(rec, meta.Seq)
	c.touched = s.now()
	s.convs[conv] = c
	return nil
}

// dropDeleted drops the idle copies of identity key that this replica holds
// without the store having them (unsaved changes, or too large to store) when
// their owner's conversations were deleted after they were started, on any
// replica: DeleteUser only reaches the copies of the replica it runs on, and
// the deletion marker of the store is what the others see. only limits it to
// one conversation. A marker that cannot be read leaves the copy as it is; the
// next access, and its save, check again.
func (s *Service) dropDeleted(ctx context.Context, key, only string) {
	if s.cs == nil {
		return
	}
	type cand struct {
		c    *conv
		id   string
		user string
		born time.Time
	}
	var cands []cand
	s.mu.Lock()
	for _, c := range s.convs {
		if c.key == key && (only == "" || c.id == only) && (c.dirty || c.local) && !c.running {
			cands = append(cands, cand{c, c.id, c.user, c.born})
		}
	}
	s.mu.Unlock()
	for _, x := range cands {
		cctx, cancel := context.WithTimeout(ctx, convStoreTimeout)
		dead, err := s.cs.deletedAfter(cctx, x.id, x.user, x.born)
		cancel()
		if err != nil {
			s.log.Warn("ai: the deletion markers cannot be read", "err", err)
			continue
		}
		if !dead {
			continue
		}
		s.mu.Lock()
		if s.convs[x.id] == x.c && !x.c.running {
			if x.c.saveTimer != nil {
				x.c.saveTimer.Stop()
			}
			x.c.dirty = false
			s.dropLocked(x.c)
		}
		s.mu.Unlock()
	}
}

// DeleteUser removes every conversation of a username, here and in the store:
// the account was deleted, disabled, had its second factors reset, or signed
// out everywhere. Other replicas drop their copies when they next see the
// deletion marker (dropDeleted).
func (s *Service) DeleteUser(ctx context.Context, username string) error {
	return s.DeleteUserBefore(ctx, username, time.Time{})
}

// DeleteUserBefore is DeleteUser as of at: the conversations started after at
// (by the person since, or by a new account of that name) are kept. A retry of
// a deletion that failed passes the time of the first try; a zero at is now.
func (s *Service) DeleteUserBefore(ctx context.Context, username string, at time.Time) error {
	dropped := s.dropUserBefore(username, at)
	if s.cs == nil {
		return nil
	}
	// A save already writing one of them (a first save is not refused by a
	// missing record) ends before the delete; later ones find the copy dropped.
	for _, c := range dropped {
		c.waitSave()
	}
	n, err := s.cs.DeleteOwnerBefore(ctx, username, at)
	if n > 0 {
		s.log.Info("ai: deleted the stored conversations of an account", "count", n)
	}
	return err
}

// ConversationUsage is how many conversations each account has stored and
// how big they are, for the admin console; nil without a store. It never
// returns what a conversation says.
func (s *Service) ConversationUsage(ctx context.Context) ([]ConvUsage, error) {
	if s.cs == nil {
		return nil, nil
	}
	return s.cs.Usage(ctx)
}

// FlushConversations saves now every conversation with unsaved changes and no
// running turn (a shutdown calls it early, through App.Flush).
func (s *Service) FlushConversations() {
	if s.cs == nil {
		return
	}
	var cs []*conv
	s.mu.Lock()
	for _, c := range s.convs {
		if c.dirty && !c.running {
			cs = append(cs, c)
		}
	}
	s.mu.Unlock()
	s.flushAll(cs, 2*convStoreTimeout)
}
