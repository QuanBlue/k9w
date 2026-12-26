package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// Options for NewService.
type Options struct {
	Config *Config
	// Reader returns the read-only view of the cluster for one identity. The
	// application passes factory.For(id) then ReadOnly(); the service has no
	// other way to reach the cluster.
	Reader func(kube.Identity) (Reader, error)
	// ReadOnly is the server's read-only feature flag: proposals are then
	// never executable. ReadOnlyFn, when set, supplies it dynamically.
	ReadOnly   bool
	ReadOnlyFn func() bool
	// ExecEnabled is the server's exec feature flag: connect proposals are
	// executable only when pod exec is enabled. ExecEnabledFn supplies it
	// dynamically.
	ExecEnabled   bool
	ExecEnabledFn func() bool
	// EnabledFn, when set, says whether the assistant is on now (feature-ai can
	// be switched at runtime). While it is off nobody may use the assistant and
	// nothing is sent to a model provider.
	EnabledFn func() bool
	// SecretReveal is the server's secret-reveal flag; it changes nothing for
	// the assistant today (Secrets are never proposed for apply) and is kept
	// so the card can say why. SecretRevealFn, when set, supplies it
	// dynamically.
	SecretReveal   bool
	SecretRevealFn func() bool
	// Protect is the protected-namespace check of the write gate for a write
	// of id to one object (internal/protect Target): the message the write
	// would be refused with, or "". A card whose write it refuses is shown as
	// blocked. nil checks nothing.
	Protect func(id kube.Identity, gvr kube.GVR, ns, name string) string
	// Can asks the API server, as id, whether it may do a (a
	// SelfSubjectAccessReview). A card whose write it denies is shown as not
	// allowed; the write itself is refused by the API server whatever the card
	// says. nil asks nothing.
	Can   func(ctx context.Context, id kube.Identity, a kube.Access) (bool, error)
	Audit audit.Auditor
	// Reads records what a turn reads in the audit log; nil records none.
	Reads *audit.Reads
	// Stats counts turns, tool calls and proposal decisions for the Statistics
	// page; nil counts nothing.
	Stats *stats.Collector
	// Events takes what the assistant refused, and the questions as far as the
	// configuration's questionLog allows; nil keeps nothing.
	Events events.Sink
	Logger *slog.Logger
	Now    func() time.Time
	// HTTPClient is used for model calls; nil builds a client that goes through
	// the address policy Net.
	HTTPClient *http.Client
	// Net is the address policy of the model providers (nil: DefaultNetPolicy).
	Net *netguard.Policy
	// RightSizing answers the rightsizing tool; nil leaves the tool out.
	RightSizing RightSizingFunc
	// RightSizingOn says whether right-sizing is on now; nil: always on.
	RightSizingOn func() bool
	// RightSizingFor returns the rightsizing tool for cluster, nil when off
	// or unavailable on that cluster. When set, it wins over RightSizing.
	RightSizingFor func(cluster string) RightSizingFunc
	// PromHTTPClient replaces the client of the Prometheus (tests).
	PromHTTPClient *http.Client
	// NewProvider replaces ProviderConfig.NewProvider in tests.
	NewProvider func(*ProviderConfig) (Provider, error)
	// Usage holds the daily token counts and cooldowns of the whole
	// deployment (UsageKind: UsageSecret or UsageFile); nil keeps them in
	// memory. Replicas is how many replicas serve. The requests per minute are
	// counted per replica, each against the whole limit: a browser tab sends its
	// turns over one WebSocket, so they all reach one replica, and a limit split
	// between replicas would refuse a user long before the limit.
	Usage     store.Backend
	UsageKind string
	Replicas  int
	// UserLanguage returns the answer language preference (k9w.ai.language) of
	// user ("en", "vi", "auto", or "" when unset). nil defaults to LangAuto.
	UserLanguage func(ctx context.Context, user string) string
}

// Service is the assistant: conversations in memory, the agent loop, the
// proposals waiting for a decision. It is safe for concurrent use.
//
// Nothing here writes to the cluster. The service reads through the Reader it
// is given; a change happens only when a person confirms a proposal and the
// existing write handler carries it out (BeginProposal checks that request
// against the proposal).
type Service struct {
	opt   Options
	aud   audit.Auditor
	log   *slog.Logger
	now   func() time.Time
	sleep func(context.Context, time.Duration) error

	// st is the effective configuration and keys (see setState).
	st atomic.Pointer[state]
	// promFor is the per-cluster metrics source (SetPromSource); nil: none.
	promFor atomic.Pointer[func(cluster string) *PromEndpoint]
	// promStatusFor is SetPromSourceStatus: returns the endpoint or a reason
	// when a source is configured for the cluster but cannot be built.
	promStatusFor atomic.Pointer[func(cluster string) (*PromEndpoint, string)]
	// promRawFor reports whether raw PromQL is enabled via deployment metrics config.
	promRawFor atomic.Pointer[func(cluster string) bool]
	// rightSizingFor overrides RightSizing + RightSizingOn per cluster when set.
	rightSizingFor atomic.Pointer[func(cluster string) RightSizingFunc]
	// clusterPolicy returns per-cluster AI model availability ("all", "selected", "off").
	clusterPolicy atomic.Pointer[func(cluster string) (mode string, models []string)]
	// userLanguage overrides Options.UserLanguage once the prefs store is wired.
	userLanguage atomic.Pointer[func(ctx context.Context, user string) string]

	mu      sync.Mutex
	closed  bool
	convs   map[string]*conv
	running map[string]*conv // by identity key: the conversation with a running turn
	lim     *limiter
	// usage counts tokens and cooldowns, for the whole deployment when it has
	// a store.
	usage *ledger
	// cs keeps the conversations of every replica; nil keeps them here only
	// (dev mode, tests). stopSweep ends its retention.
	cs        *ConvStore
	stopSweep context.CancelFunc

	// pmu guards gen and providers: the adapters built for state gen, by
	// provider, key kind and (for an own key) username.
	pmu       sync.Mutex
	gen       uint64
	providers map[string]Provider
}

// noteOff answers a turn while the assistant is switched off.
const noteOff = "The assistant is switched off on this server."

// ErrNotAllowed is returned when the identity may not use the assistant.
var ErrNotAllowed = errors.New("ai: not allowed for this user")

// NewService validates o and builds the service.
func NewService(o Options) (*Service, error) {
	if o.Config == nil || o.Reader == nil {
		return nil, errors.New("ai: missing configuration or reader")
	}
	if o.HTTPClient == nil {
		o.HTTPClient = GuardedClient(o.Net)
	}
	s := &Service{
		opt:       o,
		aud:       o.Audit,
		log:       o.Logger,
		now:       o.Now,
		sleep:     sleepCtx,
		convs:     map[string]*conv{},
		running:   map[string]*conv{},
		lim:       newLimiter(),
		providers: map[string]Provider{},
	}
	if s.aud == nil {
		s.aud = audit.Nop{}
	}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.setState(fileState(o.Config))
	s.usage = newLedger(o.Usage, o.UsageKind, s.now, s.log)
	s.usage.start()
	return s, nil
}

// setState makes st the effective configuration. Turns that are running keep
// the state, provider and key they started with; the provider cache starts
// over, so no adapter outlives a change of configuration or key.
func (s *Service) setState(st *state) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	s.gen++
	st.gen = s.gen
	s.providers = map[string]Provider{}
	s.st.Store(st)
}

func (s *Service) state() *state { return s.st.Load() }

// SetUserLanguage sets the lookup for a user's answer language preference
// (k9w.ai.language). Pass nil to clear it.
func (s *Service) SetUserLanguage(fn func(ctx context.Context, user string) string) {
	if fn == nil {
		s.userLanguage.Store(nil)
		return
	}
	s.userLanguage.Store(&fn)
}

// LanguageOf is the answer language user chose (k9w.ai.language), allow-listed,
// or "" when they chose none or no lookup is wired.
func (s *Service) LanguageOf(ctx context.Context, user string) string {
	if user == "" {
		return ""
	}
	fn := s.opt.UserLanguage
	if fp := s.userLanguage.Load(); fp != nil {
		fn = *fp
	}
	if fn == nil {
		return ""
	}
	if v := fn(ctx, user); v != "" {
		return NormalizeLanguage(v)
	}
	return ""
}

func (s *Service) resolveLanguage(ctx context.Context, id kube.Identity, explicit string) string {
	if explicit != "" {
		return NormalizeLanguage(explicit)
	}
	if id.Dev || id.Username == "" {
		return LangAuto
	}
	return NormalizeLanguage(s.LanguageOf(ctx, id.Username))
}

// Usage is the usage of every person today, most tokens first, at most 200
// rows: the central counts plus what this process has not written yet.
func (s *Service) Usage() []UsageRow {
	s.usage.refresh(context.Background())
	return s.usage.rows(s.now())
}

// UsageSince is when counting started, and UsageStore where the counts are
// (UsageSecret, UsageFile or UsageMemory).
func (s *Service) UsageSince() time.Time { return s.usage.since() }

// UsageStore says where the usage counts are kept.
func (s *Service) UsageStore() string { return s.usage.kind }

// FlushUsage writes what this process counted to the central store now.
func (s *Service) FlushUsage() {
	if err := s.usage.flush(); err != nil {
		s.log.Warn("ai: cannot write the usage counters", "err", err)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) record(e audit.Event) { s.aud.Record(e) }

// provider returns the adapter of pc with the given key for state st. It is
// built once per state, provider and key kind; an adapter with a person's own
// key is cached for that person only. An adapter for a state that is no
// longer current is built but not cached.
func (s *Service) provider(st *state, pc *ProviderConfig, user, key, kind string) (Provider, error) {
	ck := pc.ID + "\x00" + kind
	if kind == KeyOwn {
		ck += "\x00" + user
	}
	s.pmu.Lock()
	defer s.pmu.Unlock()
	current := st.gen == s.gen
	if p, ok := s.providers[ck]; ok && current {
		return p, nil
	}
	p, err := s.build(pc, key)
	if err != nil {
		return nil, err
	}
	if current {
		s.providers[ck] = p
	}
	return p, nil
}

// build makes a new adapter for pc with key.
func (s *Service) build(pc *ProviderConfig, key string) (Provider, error) {
	withKey := *pc
	withKey.key = key
	var p Provider
	var err error
	if s.opt.NewProvider != nil {
		p, err = s.opt.NewProvider(&withKey)
	} else {
		p, err = withKey.newProvider(s.opt.HTTPClient, s.log)
	}
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("ai: no provider")
	}
	return p, nil
}

// ModelPrice returns the price of a model ("provider/model") in USD per million
// input and output tokens as the admin entered it; ok is false when none was.
func (s *Service) ModelPrice(ref string) (in, out float64, ok bool) {
	for _, p := range s.state().cfg.Providers {
		for _, m := range p.Models {
			if p.ID+"/"+m.ID == ref {
				return m.PriceIn, m.PriceOut, m.PriceIn > 0 || m.PriceOut > 0
			}
		}
	}
	return 0, 0, false
}

// DropUnsaved cancels every running turn and forgets every cached
// conversation without saving it: a restore is replacing the state, and what
// is unsaved was sealed with the keys it replaces (the stores refuse it
// anyway). A later Close has nothing left to save. It returns how many
// conversations had unsaved changes or a running turn.
func (s *Service) DropUnsaved() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.convs {
		if c.saveTimer != nil {
			c.saveTimer.Stop()
		}
		if c.dirty || c.running {
			n++
		}
		c.dirty = false
		s.dropLocked(c)
	}
	for _, c := range s.running {
		if c.cancel != nil {
			c.cancel()
		}
	}
	return n
}

// Close stops running turns, saves the conversations with unsaved changes and
// drops every conversation.
func (s *Service) Close() {
	var dirty []*conv
	closed := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return true
		}
		for _, c := range s.convs {
			if c.saveTimer != nil {
				c.saveTimer.Stop()
			}
			if c.dirty && !c.running {
				dirty = append(dirty, c)
			}
		}
		return false
	}()
	if closed {
		return
	}
	if s.cs != nil {
		s.flushAll(dirty, closeFlushTimeout)
	}
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.closed = true
		if s.stopSweep != nil {
			s.stopSweep()
		}
		for _, c := range s.convs {
			if c.saveTimer != nil {
				c.saveTimer.Stop()
			}
			s.dropLocked(c)
		}
		for _, c := range s.running {
			if c.cancel != nil {
				c.cancel()
			}
		}
	}()
	s.usage.close()
}

// Configured reports whether at least one provider with at least one model is
// set up: without one the assistant has nothing to talk to, so the browser
// does not offer it.
func (s *Service) Configured() bool {
	for _, p := range s.state().cfg.Providers {
		if len(p.Models) > 0 {
			return true
		}
	}
	return false
}

func (s *Service) readOnly() bool {
	if s.opt.ReadOnlyFn != nil {
		return s.opt.ReadOnlyFn()
	}
	return s.opt.ReadOnly
}

func (s *Service) execEnabled() bool {
	if s.opt.ExecEnabledFn != nil {
		return s.opt.ExecEnabledFn()
	}
	return s.opt.ExecEnabled
}

// Enabled reports whether the assistant is switched on (Options.EnabledFn).
func (s *Service) Enabled() bool { return s.opt.EnabledFn == nil || s.opt.EnabledFn() }

// StopTurns cancels every running turn, a Telegram group's included: the
// assistant was switched off. The conversations stay.
func (s *Service) StopTurns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.running {
		if c.cancel != nil {
			c.cancel()
		}
	}
}

func (s *Service) secretReveal() bool {
	if s.opt.SecretRevealFn != nil {
		return s.opt.SecretRevealFn()
	}
	return s.opt.SecretReveal
}

// SetClusterPolicy sets the function returning a cluster's AI policy: mode
// ("all", "selected", or "off") and enabled model refs ("<provider>/<model>").
func (s *Service) SetClusterPolicy(fn func(cluster string) (mode string, models []string)) {
	if fn == nil {
		s.clusterPolicy.Store(nil)
		return
	}
	s.clusterPolicy.Store(&fn)
}

// SetRightSizingFor sets the per-cluster right-sizing lookup used by the agent.
func (s *Service) SetRightSizingFor(fn func(cluster string) RightSizingFunc) {
	if fn == nil {
		s.rightSizingFor.Store(nil)
		return
	}
	s.rightSizingFor.Store(&fn)
}

func normClusterID(cluster string) string {
	if cluster == "" {
		return "default"
	}
	return cluster
}

func (s *Service) clusterPolicyFor(cluster string) (string, []string) {
	if fp := s.clusterPolicy.Load(); fp != nil && *fp != nil {
		return (*fp)(normClusterID(cluster))
	}
	return "all", nil
}

// ConfiguredFor reports whether at least one configured model is enabled on
// cluster under the cluster's AI policy.
func (s *Service) ConfiguredFor(cluster string) bool {
	if s.clusterOff(cluster) {
		return false
	}
	for _, p := range s.state().cfg.Providers {
		for _, m := range p.Models {
			if s.modelAllowedOnCluster(cluster, p.ID+"/"+m.ID) {
				return true
			}
		}
	}
	return false
}

// StopClusterTurns cancels running turns on cluster whose policy no longer
// allows them (the cluster was turned off, or its model was removed).
func (s *Service) StopClusterTurns(cluster string) {
	target := normClusterID(cluster)
	mode, models := s.clusterPolicyFor(target)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.running {
		if normClusterID(c.cluster) != target {
			continue
		}
		allowed := mode == "all" || (mode == "selected" && slices.Contains(models, c.model))
		if !allowed && c.cancel != nil {
			c.cancel()
		}
	}
}

func (s *Service) clusterOff(cluster string) bool {
	mode, _ := s.clusterPolicyFor(cluster)
	return mode != "all" && mode != "selected"
}

func (s *Service) modelAllowedOnCluster(cluster, ref string) bool {
	mode, models := s.clusterPolicyFor(cluster)
	switch mode {
	case "all":
		return true
	case "selected":
		return slices.Contains(models, ref)
	default:
		return false
	}
}

// ConfiguredModels lists all configured models across all providers, for the
// per-cluster AI model selector in Admin > Clusters.
func (s *Service) ConfiguredModels() []ModelInfo {
	st := s.state()
	out := []ModelInfo{}
	for i := range st.cfg.Providers {
		p := &st.cfg.Providers[i]
		for _, m := range p.Models {
			out = append(out, ModelInfo{
				Ref:      p.ID + "/" + m.ID,
				Label:    m.Label,
				Provider: p.ID,
			})
		}
	}
	return out
}

// Allowed reports whether id may use the assistant on its cluster.
func (s *Service) Allowed(id kube.Identity) bool {
	return s.Enabled() && !s.clusterOff(id.Cluster) && s.state().cfg.Allowed(id.AccountGroups(), id.Dev)
}

// Info is what the browser needs to offer the assistant to id: each model
// says which key a turn of id would use, and whether it can be used at all.
func (s *Service) Info(id kube.Identity) (Info, error) {
	st := s.state()
	if !s.Enabled() || s.clusterOff(id.Cluster) || !st.cfg.Allowed(id.AccountGroups(), id.Dev) {
		return Info{}, ErrNotAllowed
	}
	info := Info{Models: []ModelInfo{}, ReadOnly: s.readOnly(), ToolCallsPerTurn: st.cfg.toolLimit(), QuestionLog: st.cfg.QuestionLogLevel()}
	for i := range st.cfg.Providers {
		p := &st.cfg.Providers[i]
		_, kind := st.keyFor(p, id.Username)
		provAllowed := false
		for _, m := range p.Models {
			ref := p.ID + "/" + m.ID
			if !s.modelAllowedOnCluster(id.Cluster, ref) {
				continue
			}
			provAllowed = true
			info.Models = append(info.Models, ModelInfo{
				Ref: ref, Label: m.Label, Provider: p.ID, Redact: p.RedactOn(),
				Key: kind, Unavailable: !usable(p, kind),
			})
		}
		if provAllowed && st.userKeys && p.AllowUserKeys && !id.Dev {
			info.UserKeys = true
		}
	}
	return info, nil
}

// Conversations lists id's conversations, newest first.
// With a store they are the stored ones and those this replica has not saved
// yet; when the store cannot be read, the ones this replica holds.
func (s *Service) Conversations(id kube.Identity) []Summary {
	key := id.Key()
	type row struct {
		Summary
		last time.Time
	}
	rows := map[string]row{}
	stored := false
	if s.cs != nil {
		s.dropDeleted(context.Background(), key, "")
		ctx, cancel := context.WithTimeout(context.Background(), convStoreTimeout)
		list, err := s.cs.list(ctx, id.Username, id.Cluster, key)
		cancel()
		if err != nil {
			s.log.Warn("ai: the stored conversations cannot be listed", "err", err)
		} else {
			stored = true
			for _, r := range list {
				rows[r.ID] = row{r.Summary, time.UnixMilli(r.last)}
			}
		}
	}
	s.mu.Lock()
	s.sweepLocked(s.now())
	for _, c := range s.convs {
		if c.key != key {
			continue
		}
		// A copy that is saved but no longer stored was deleted elsewhere.
		if _, ok := rows[c.id]; stored && !ok && !c.dirty && !c.running {
			continue
		}
		// The store keeps the last use in milliseconds: a copy here that is as
		// recent wins, so what it has not saved yet is listed.
		if r, ok := rows[c.id]; !ok || c.dirty || c.running || !c.last.Before(r.last) {
			rows[c.id] = row{c.summary(), c.last}
		}
	}
	s.mu.Unlock()
	out := make([]row, 0, len(rows))
	for _, r := range rows {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b row) int {
		if x := b.last.Compare(a.last); x != 0 {
			return x
		}
		return strings.Compare(a.ID, b.ID)
	})
	res := make([]Summary, len(out))
	for i, r := range out {
		res[i] = r.Summary
	}
	return res
}

// ErrConvRead is returned by ReadConversation when the store cannot be read:
// the conversation may well exist.
var ErrConvRead = errors.New("ai: the stored conversations cannot be read just now")

// Conversation is ReadConversation for callers that need no reason.
func (s *Service) Conversation(id kube.Identity, conv string) (Snapshot, bool) {
	snap, ok, _ := s.ReadConversation(id, conv)
	return snap, ok
}

// ReadConversation returns one of id's conversations, as stored unless this
// replica has newer changes. It reports false when there is none, with
// ErrConvRead when that is not known.
func (s *Service) ReadConversation(id kube.Identity, conv string) (Snapshot, bool, error) {
	var readErr error
	if err := s.refresh(context.Background(), id, conv); err != nil {
		s.log.Warn("ai: a stored conversation cannot be read", "err", err)
		readErr = ErrConvRead
	}
	key := id.Key()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	c := s.convs[conv]
	if c == nil || c.key != key {
		return Snapshot{}, false, readErr
	}
	return c.snapshot(), true, nil
}

// Delete removes one of id's conversations, here and in the store, stopping
// its turn.
func (s *Service) Delete(id kube.Identity, convID string) bool {
	key := id.Key()
	dropped := func() *conv {
		s.mu.Lock()
		defer s.mu.Unlock()
		c := s.convs[convID]
		if c == nil || c.key != key {
			return nil
		}
		if c.saveTimer != nil {
			c.saveTimer.Stop()
		}
		c.dirty = false
		s.dropLocked(c)
		return c
	}()
	found := dropped != nil
	if s.cs == nil {
		return found
	}
	if dropped != nil {
		// A first save that is writing ends before the delete; later ones
		// find the copy dropped.
		dropped.waitSave()
	}
	ctx, cancel := context.WithTimeout(context.Background(), convStoreTimeout)
	defer cancel()
	kh := keyHash(key)
	gone, err := s.cs.remove(ctx, convID, func(e convEntry) bool {
		return e.meta.Owner == id.Username && e.meta.Cluster == id.Cluster && e.meta.Key == kh
	})
	if err != nil {
		s.log.Warn("ai: a stored conversation could not be deleted", "err", err)
	}
	return found || gone
}

// ErrBadTitle is returned by Rename for a title that is empty after trimming,
// longer than 80 runes or has control characters.
var ErrBadTitle = errors.New("ai: the title must be 1 to 80 characters without control characters")

// cleanTitle trims title and checks it.
func cleanTitle(title string) (string, error) {
	t := strings.TrimSpace(title)
	if n := utf8.RuneCountInString(t); n < 1 || n > 80 || !utf8.ValidString(t) {
		return "", ErrBadTitle
	}
	for _, r := range t {
		if unicode.IsControl(r) {
			return "", ErrBadTitle
		}
	}
	return t, nil
}

// Rename sets the title of one of id's conversations. ok is false when id has
// no such conversation (another account's included). The stored copy is
// updated with the same compare-and-swap as every save, so a rename on one
// replica is not lost to a save on another; the last use (and with it the
// retention) is not touched.
func (s *Service) Rename(id kube.Identity, convID, title string) (sum Summary, ok bool, err error) {
	title, err = cleanTitle(title)
	if err != nil {
		return Summary{}, true, err
	}
	key := id.Key()
	for try := 0; try < 3; try++ {
		if err := s.refresh(context.Background(), id, convID); err != nil {
			return Summary{}, true, err
		}
		s.mu.Lock()
		c := s.convs[convID]
		if c == nil || c.key != key {
			s.mu.Unlock()
			return Summary{}, false, nil
		}
		c.title = title
		sum = c.summary()
		s.mu.Unlock()
		if s.cs == nil {
			return sum, true, nil
		}
		err = s.saveNow(c, false)
		if !errors.Is(err, errConvConflict) {
			return sum, true, err
		}
		// Changed elsewhere meanwhile: this copy was dropped; read it again.
	}
	return Summary{}, true, errConvConflict
}

// DropUser removes the conversations of a username that this replica holds
// (logout); the stored ones stay (see DeleteUser).
func (s *Service) DropUser(username string) { s.dropUser(username, false) }

// dropUser drops the conversations of username held here and returns them;
// with all false, the ones with unsaved changes stay until they are saved.
func (s *Service) dropUser(username string, all bool) []*conv {
	return s.dropUserWhere(username, all, time.Time{})
}

// dropUserBefore drops every copy of username started at or before at.
func (s *Service) dropUserBefore(username string, at time.Time) []*conv {
	return s.dropUserWhere(username, true, at)
}

func (s *Service) dropUserWhere(username string, all bool, at time.Time) []*conv {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*conv
	for _, c := range s.running {
		// Report turns share the running slot but have no saved conversation.
		if s.convs[c.id] == nil && c.user == username && (at.IsZero() || !c.born.After(at)) && c.cancel != nil {
			c.cancel()
		}
	}
	for _, c := range s.convs {
		if c.user != username || (!at.IsZero() && c.born.After(at)) {
			continue
		}
		if !all && c.dirty && !c.running {
			continue
		}
		if c.saveTimer != nil {
			c.saveTimer.Stop()
		}
		c.dirty = false
		s.dropLocked(c)
		out = append(out, c)
	}
	return out
}

// ---- one turn ----

const (
	noteInternal  = "Something went wrong inside the assistant. Try again."
	noteSizeLimit = "This conversation has reached its size limit. Use /compact to shorten what the assistant carries, or /new to start a new conversation."
)

// endInfo is how a turn ended.
type endInfo struct {
	End, Code, Note string
	// failed marks a turn that ended in a provider or internal error, for audit.
	failed bool
}

// emitter delivers events to the browser. Once the browser is gone it stops
// delivering and cancels the turn; the closing EvDone is sent exactly once.
type emitter struct {
	mu       sync.Mutex
	emit     func(Event) bool
	cancel   context.CancelFunc
	gone     bool
	finished bool
}

func (e *emitter) send(ev Event) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone || e.finished {
		return false
	}
	if !e.emit(ev) {
		e.gone = true
		if e.cancel != nil {
			e.cancel()
		}
		return false
	}
	return true
}

// done sends the closing event unless one was sent already.
func (e *emitter) done(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finished {
		return
	}
	e.finished = true
	e.emit(ev)
}

// rejection refuses a turn before it starts.
type rejection struct{ code, note string }

// Turn runs one turn for id and reports it through emit, ending with one
// EvDone event (also for errors). It returns when the turn is over or ctx
// ends. msg is a ClientTurn as JSON, untrusted. emit returning false means the
// browser is gone. ip is the client address, for the audit log.
func (s *Service) Turn(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(Event) bool) {
	s.TurnWithFinding(ctx, id, ip, msg, nil, emit)
}

// TurnWithFinding allows a browser turn to request one stored finding.
func (s *Service) TurnWithFinding(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, lookup FindingLookup, emit func(Event) bool) {
	if emit == nil {
		emit = func(Event) bool { return true }
	}
	em := &emitter{emit: emit}
	t := &turn{s: s, id: id, ip: ip, em: em, findingLookup: lookup}
	t.runTurn(ctx, msg)
}

func (t *turn) runTurn(ctx context.Context, msg json.RawMessage) {
	defer func() {
		if r := recover(); r != nil {
			t.abort(endInfo{End: EndError, Code: "internal", Note: noteInternal, failed: true})
		}
	}()
	t.key = t.id.Key()
	if t.begin(ctx, msg) {
		t.run()
	}
}

func (t *turn) reject(code, note string) {
	if code == "rate_limited" {
		t.s.opt.Stats.Refuse(t.account(), "rate_limited")
		t.noteEvent(events.Event{Type: events.TypeRateLimited, Reason: "ai", Outcome: "denied"}, "")
	}
	t.em.done(Event{Ev: EvDone, End: EndError, Code: code, Note: note})
}

// abort ends the turn after a panic: whatever else fails, the browser gets its
// closing event.
func (t *turn) abort(end endInfo) {
	defer func() {
		if recover() != nil {
			t.reject(end.Code, end.Note)
		}
	}()
	t.finish(end)
	t.reject(end.Code, end.Note)
}

// begin checks the message and the limits and commits the message to the
// conversation. It reports false when the turn is over already.
func (t *turn) begin(parent context.Context, msg json.RawMessage) bool {
	s := t.s
	now := s.now()
	t.st = s.state()
	if s.clusterOff(t.id.Cluster) {
		s.record(audit.Event{Time: now, User: t.id.Username, SourceIP: t.ip, Action: audit.FeatureDenied, Resource: "ai", Outcome: audit.Denied, Detail: "cluster=" + normClusterID(t.id.Cluster)})
		t.reject("forbidden", "The assistant is turned off for this cluster.")
		return false
	}
	if t.svc == nil && !t.st.cfg.Allowed(t.id.AccountGroups(), t.id.Dev) {
		s.record(audit.Event{Time: now, User: t.id.Username, SourceIP: t.ip, Action: audit.FeatureDenied, Resource: "ai", Outcome: audit.Denied})
		t.reject("forbidden", "The assistant is not available for your account.")
		return false
	}
	ct, err := decodeTurn(msg)
	if err != nil {
		t.reject("bad_request", err.Error())
		return false
	}
	// The counts and the cooldown of the other replicas, before they decide.
	s.usage.refresh(parent)
	// The conversation as another replica may have left it.
	if ct.Conv != "" {
		if err := s.refresh(parent, t.id, ct.Conv); err != nil {
			s.log.Warn("ai: a stored conversation cannot be read", "err", err)
			t.reject("busy", noteConvRead)
			return false
		}
	}
	explicitLang := ""
	if t.svc != nil {
		explicitLang = t.svc.lang
	}
	t.lang = s.resolveLanguage(parent, t.id, explicitLang)
	if rej := t.screen(parent, ct, now); rej != nil {
		t.reject(rej.code, rej.note)
		return false
	}
	if ct.FindingID != "" {
		if rej := t.loadFinding(parent, &ct); rej != nil {
			t.reject(rej.code, rej.note)
			return false
		}
	}
	t.kind = ct.Kind
	t.ctx, t.cancel = context.WithCancel(parent)
	t.em.cancel = t.cancel
	t.ask, t.t0 = ct.Kind == TurnAsk, now
	if t.reportMode == "" {
		t.said = words(ct)
	}
	t.files = filesDetail(ct.Files)

	rej, preEnd, audits := func() (*rejection, *endInfo, []audit.Event) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return t.admitLocked(ct, now)
	}()
	for _, e := range audits {
		s.record(e)
	}
	if rej != nil {
		t.cancel()
		t.reject(rej.code, rej.note)
		return false
	}
	if t.reportMode == "" {
		t.em.send(Event{Ev: EvConv, Conv: t.c.id})
	}
	if preEnd != nil {
		t.finish(*preEnd)
		return false
	}
	if note := hiddenNote(ct.Files); note != "" {
		t.sys(note)
	}
	return true
}

// admitLocked applies steps 3 to 5 of Turn. On success it has marked the
// conversation as running, appended the person's message to its history and
// set t.c, t.pc and t.mc; a turn that is accepted but cannot go on (size cap)
// comes back with preEnd. Nothing is changed when it returns a rejection,
// except that a request is counted against the rate limit.
func (t *turn) admitLocked(ct ClientTurn, now time.Time) (rej *rejection, preEnd *endInfo, audits []audit.Event) {
	s := t.s
	if s.closed {
		return &rejection{"internal", "The assistant is shutting down."}, nil, nil
	}
	// Under s.mu: a turn is either refused here or in s.running, where
	// StopTurns and StopClusterTurns find it.
	if !s.Enabled() {
		return &rejection{"forbidden", noteOff}, nil, nil
	}
	if s.clusterOff(t.id.Cluster) {
		return &rejection{"forbidden", "The assistant is turned off for this cluster."}, nil, nil
	}
	s.sweepLocked(now)

	// The conversation and the model.
	fresh := ct.Conv == ""
	var c *conv
	model := ct.Model
	if fresh {
		switch {
		case ct.Kind != TurnAsk:
			return &rejection{"bad_request", "A new conversation starts with a question."}, nil, nil
		case model == "":
			return &rejection{"bad_request", "Choose a model."}, nil, nil
		}
	} else {
		c = s.convs[ct.Conv]
		if c == nil || c.key != t.key {
			return &rejection{"not_found", "That conversation does not exist (any more)."}, nil, nil
		}
		if ct.Rev != "" && c.rev != "" && !constantEq(ct.Rev, c.rev) {
			return &rejection{"conflict", noteConflict}, nil, nil
		}
		if t.findingData != "" && c.pend != nil {
			return &rejection{"bad_request", "Finish the pending question or proposal first."}, nil, nil
		}
		if model == "" {
			model = c.model
		}
	}
	pc, mc, ok := t.st.cfg.Model(model)
	if !ok {
		return &rejection{"bad_request", "That model is not available."}, nil, nil
	}
	if !s.modelAllowedOnCluster(t.id.Cluster, model) {
		return &rejection{"forbidden", "That model is not enabled for this cluster."}, nil, nil
	}
	key, kind := t.st.keyFor(pc, t.id.Username)
	if !usable(pc, kind) {
		note := "This model needs an API key and none is set. Ask an admin to set a shared key for it."
		if t.st.userKeys && pc.AllowUserKeys && !t.id.Dev {
			note = "This model needs an API key and none is set. Add your own key (:aikeys) or ask an admin to set a shared key."
		}
		return &rejection{"no_key", note}, nil, nil
	}
	own := kind == KeyOwn
	t.ukey = usageKey(t.id.Username, own)

	lim := t.st.cfg.limitsFor(t.id.Username, t.id.AccountGroups(), own)
	if lim.TokensPerDay > 0 && !s.usage.usable(now) {
		return &rejection{"busy", "The count of today's tokens cannot be read just now. Try again in a moment."}, nil, nil
	}
	if lim.TokensPerDay > 0 && s.usage.tokensToday(t.ukey, now) >= int64(lim.TokensPerDay) {
		return &rejection{"rate_limited", fmt.Sprintf(
			"The daily limit of %d tokens is used up. It resets at 00:00 UTC; try again in about %s.",
			lim.TokensPerDay, humanWait(untilMidnight(now)))}, nil, nil
	}
	t.tokenLimit = lim.TokensPerDay
	if lim.RequestsPerMinute > 0 {
		if w := s.lim.requestWait(t.ukey, now, lim.RequestsPerMinute); w > 0 {
			return &rejection{"rate_limited", fmt.Sprintf(
				"The limit of %d requests per minute is reached; try again in about %s.",
				lim.RequestsPerMinute, humanWait(w))}, nil, nil
		}
	}
	if s.running[t.key] != nil {
		return &rejection{"busy", "Another request of yours is still running. Wait for it to finish or stop it."}, nil, nil
	}
	// Counted with or without a limit: the admin console shows the usage.
	s.lim.noteRequest(t.ukey, now)
	s.usage.addRequest(t.ukey, now)

	// What the message does to the history.
	var (
		msg      Message
		items    []Item
		decided  *pending // a proposal this message decides
		decision string   // its outcome
		p        *pending
	)
	userMsg := Message{Role: RoleUser, Text: scopeNote(ct.NS, ct.Goal) + contextNote(ct.Context) + mentionNote(ct.Mentions) + ct.Text + filesNote(ct.Files)}
	if t.svc != nil {
		userMsg.Text = t.svc.preface() + userMsg.Text
	}
	if !fresh {
		p = c.pend
	}
	switch {
	case fresh || (ct.Kind == TurnAsk && p == nil):
		msg = userMsg
		items = []Item{{Kind: ItemUser, Text: ct.Text}}
	case ct.Kind == TurnAsk && p.kind == "question":
		msg = p.resultsMessage("The person answered:\n" + wrapUntrusted(ct.Text) + filesNote(ct.Files))
		items = []Item{{Kind: ItemAnswer, Text: ct.Text}}
	case ct.Kind == TurnAsk:
		var text string
		text, decision = p.decision(now, OutcomeRejected, "the person wrote a new message instead")
		msg = p.resultsMessage(text + "\n\nThe person then wrote a new message:\n\n" + userMsg.Text)
		shown := ct.Text
		if t.findingRef != "" {
			shown += "\n" + t.findingRef
		}
		items = []Item{{Kind: ItemUser, Text: shown}}
		decided = p
	case ct.Kind == TurnCompact:
		if p != nil {
			return &rejection{"bad_request", "Answer the question or decide on the proposal first."}, nil, nil
		}
	case ct.Kind == TurnAnswer:
		if p == nil || p.kind != "question" || ct.Question != p.question.ID {
			return &rejection{"bad_request", "No question is waiting for that answer."}, nil, nil
		}
		text := ct.Text
		if ct.Choice != nil {
			if *ct.Choice >= len(p.question.Options) {
				return &rejection{"bad_request", "That choice does not exist."}, nil, nil
			}
			text = p.question.Options[*ct.Choice]
		}
		msg = p.resultsMessage("The person answered:\n" + wrapUntrusted(text) + filesNote(ct.Files))
		items = []Item{{Kind: ItemAnswer, Text: text}}
	default: // TurnResult
		if p == nil || p.kind != "proposal" || !constantEq(ct.Proposal, p.card.ID) {
			return &rejection{"bad_request", "No proposal is waiting for that result."}, nil, nil
		}
		var text string
		text, decision = p.decision(now, ct.Outcome, ct.Detail)
		msg = p.resultsMessage(text)
		decided = p
	}

	for i := range items {
		items[i].Files = fileInfos(ct.Files)
		items[i].Logged = t.findingData == "" && t.st.cfg.QuestionLogLevel() != events.LevelOff
	}

	// Commit.
	if fresh {
		if t.reportMode == "" && !s.makeRoomLocked(t.key) {
			return &rejection{"busy", "The assistant is busy; try again in a moment."}, nil, nil
		}
		c = &conv{id: newID(), key: t.key, user: t.id.Username, cluster: t.id.Cluster, title: titleOf(cmp.Or(t.findingRef, ct.Text)), born: now}
		if t.reportMode == "" {
			s.convs[c.id] = c
		}
	}
	c.model = model
	c.last = now
	if ct.Kind == TurnAsk {
		c.ns, c.goal = ct.NS, ct.Goal
	}
	t.ns = c.ns
	c.running, c.cancel = true, t.cancel
	s.running[t.key] = c
	t.c, t.pc, t.mc, t.acquired = c, pc, mc, true
	t.apiKey, t.keyKind = key, kind

	if decided != nil {
		c.items[decided.itemIdx].Outcome = decision
		s.opt.Stats.Proposal(t.account(), decision)
		audits = append(audits, withIP(proposalAudit(c, decided, decision, now), t.ip))
	}
	if ct.Kind == TurnCompact {
		return nil, nil, audits
	}
	if c.size+messageSize(msg) > maxConvBytes {
		// Answer what waits so the history stays valid, then stop.
		if p != nil {
			c.forceLocked(Message{Role: RoleUser, ToolResults: interrupted(p.calls)})
			c.pend = nil
		}
		return nil, &endInfo{End: EndLimit, Note: noteSizeLimit}, audits
	}
	c.appendLocked(msg)
	c.items = append(c.items, items...)
	if p != nil {
		c.pend = nil
	}
	return nil, nil, audits
}

func withIP(e audit.Event, ip netip.Addr) audit.Event {
	e.SourceIP = ip
	return e
}

func constantEq(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var d byte
	for i := 0; i < len(a); i++ {
		d |= a[i] ^ b[i]
	}
	return d == 0
}
