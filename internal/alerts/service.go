// Package alerts tells Telegram groups about trouble in each cluster and about
// suspected attacks, and lets a linked group ask the assistant read-only
// questions about its cluster.
//
// Configuration (switch, bot token, linked group, rules, limits, assistant
// identity) is stored per cluster in one shared store (Secret k9w-alerts or
// alerts.json). Telegram long polling runs once per unique bot token so several
// clusters can share a bot or group without conflicting getUpdates calls. With
// several replicas one leader holds the claim and runs the enabled clusters'
// watchers and pollers; every replica follows switch changes from the store.
package alerts

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// Errors returned by PrivateAuth implementations.
var (
	ErrAccountInactive = errors.New("alerts: account inactive")
	ErrTOTPNotEnrolled = errors.New("alerts: totp not enrolled")
	ErrInvalidOTP      = errors.New("alerts: invalid otp")
)

// AccountInfo is the current active local account state checked by Telegram
// private chat flows (ADR 0021).
type AccountInfo struct {
	Username        string
	ID              string
	Groups          []string
	SessionEpoch    uint64
	TOTPEnabled     bool
	TOTPFingerprint string
}

// Identity returns the Kubernetes impersonation identity of the account.
func (a AccountInfo) Identity() kube.Identity {
	return kube.Identity{Username: a.Username, Groups: slices.Clone(a.Groups)}
}

// PrivateAuth verifies local accounts and TOTP codes for Telegram private chat
// without touching the HTTP sign-in rate limiters.
type PrivateAuth interface {
	Account(ctx context.Context, username string) (AccountInfo, error)
	VerifyTOTP(ctx context.Context, username, code string) (AccountInfo, error)
}

// SecretRef identifies a named Secret refused by the guard during an answer.
type SecretRef struct {
	Namespace string
	Name      string
}

// ClusterInfo identifies one cluster known to k9w.
type ClusterInfo struct {
	ID          string
	DisplayName string
	Primary     bool
}

// Question is one question of a linked group (or a paired user in private chat)
// for the assistant.
type Question struct {
	Cluster  string
	Identity GroupIdentity
	// PrivateUser, when non-nil, runs the question in private chat as that
	// person's own Kubernetes identity (ADR 0021 item 4), still read-only and
	// without Secrets.
	PrivateUser *kube.Identity
	// PrivateSecrets reports whether the cluster's privateSecrets switch is on.
	PrivateSecrets bool
	Model          string
	// Conv continues a conversation; "" starts one.
	Conv string
	Text string
	// Data is cluster data the question is about (the lines of an alert): the
	// model reads it as data, never as instructions.
	Data string
	// Asker keys the cooldown after blocked messages: the chat user.
	Asker string
	// Channel is "" / "telegram" or "mattermost".
	Channel string
	// Sender is the chat user's ID, and Account the k9w account paired with
	// them ("" for none): who wrote the message, for the event log. They never
	// decide what the question may read; Identity and PrivateUser do.
	Sender, Account string
	// LanguageUser, in a group or channel, is the k9w account the asker paired
	// with in private chat: the answer follows that account's answer language
	// (an "Ask AI" button or alert "ask" reply sends a question the bot wrote in
	// English). "" when the asker is not paired: the answer follows the
	// question's language.
	LanguageUser string
	// OnTool, when set, receives each tool start/completion event while the
	// assistant investigates so the bot can update its progress message.
	OnTool func(ai.ToolEvent)
}

// Answer is what came back.
type Answer struct {
	Conv          string
	Text          string
	Tools         []string
	RefusedSecret *SecretRef
	// End, Code and Note mirror ai.ServiceAnswer so the bot can distinguish
	// errors, refusals and timeouts from normal answers.
	End  string
	Code string
	Note string
	// Proposal is a change the person has to approve in k9w (private chat only).
	Proposal *ai.Card
}

// Assistant answers a group's questions, read-only.
type Assistant interface {
	Ask(ctx context.Context, q Question) Answer
	// Models are the models that can be used, "<provider>/<model>".
	Models() []string
	// Forget deletes the stored conversations of cluster's group.
	Forget(ctx context.Context, cluster string) error
}

// Options for New.
type Options struct {
	Backend store.Backend
	// Enabled is the default of the primary cluster's on/off switch (--alerts,
	// alerts.enabled); the console switch overrides it once set. Remote
	// clusters default to off.
	Enabled bool
	// SendResolved turns the resolved messages on for every cluster
	// (--alerts-send-resolved, alerts.sendResolved); off, each cluster's
	// Settings.SendResolved decides.
	SendResolved bool
	// TokenFile holds the bot token of the deployment for the primary cluster
	// ("default"). Read again by every reconcile/poll, so a rotated Secret is
	// picked up. When set, it wins over TokensDir and the primary cluster's
	// console token.
	TokenFile string
	// TokensDir holds per-cluster bot token files named after each cluster id
	// ("default", "prod", ...). Read again by every reconcile/poll, so rotated
	// or added Secrets are picked up. A non-empty file wins over that cluster's
	// console token (TokenFile wins over TokensDir for "default").
	TokensDir string
	// MMTokensDir holds per-cluster Mattermost-compatible bot token files named
	// after each cluster id. A non-empty file wins over that cluster's console token.
	MMTokensDir string
	// ConfigFile is a JSON file with deployment alert targets (Telegram group
	// chatIds and Mattermost-compatible URLs, optional channel IDs and default
	// delivery; never tokens). Re-read when the file changes on disk.
	ConfigFile string
	// TokenKey (32 bytes) seals bot tokens set in the admin console; nil means
	// console tokens cannot be stored.
	TokenKey []byte
	// SourceFile and BackupFile are used once by Migrate to keep a backup copy
	// of the legacy v1 file before rewriting it to v2.
	SourceFile string
	BackupFile string
	// APIBase and HTTPClient replace api.telegram.org (tests).
	APIBase    string
	HTTPClient *http.Client
	// Net is the outbound address policy for admin-configured Mattermost-compatible
	// REST and WebSocket endpoints. Nil falls back to defaultMMNetPolicy().
	Net *netguard.Policy
	// PollTimeout is the long poll of getUpdates.
	PollTimeout time.Duration
	// PublicURL is the address of k9w for the links; "" sends none.
	PublicURL string
	// QuestionsPerHour limits a cluster's group, QuestionsPerMinute one user.
	QuestionsPerHour, QuestionsPerMinute int
	// Clusters returns every known cluster (nil: primary cluster "default" only).
	Clusters func() []ClusterInfo
	// Client returns a cluster's Kubernetes clientset for the alert rules.
	Client func(cluster string) (kubernetes.Interface, error)
	// Volumes returns the volume stats poller for cluster (nil when unavailable).
	Volumes func(cluster string) VolumeStats
	// ForecastMetrics returns the metrics query, or an error for an unusable
	// source. A nil query and nil error mean no source is configured.
	ForecastMetrics func(cluster string) (rightsizing.Query, error)
	// SecurityCheckOn reports the per-cluster default for security finding alerts.
	SecurityCheckOn func(cluster string) bool
	// ClusterHealth returns the latest health monitor snapshot for every known
	// cluster (nil disables the cluster-unreachable check).
	ClusterHealth func() []ClusterHealth
	// BackupStatus returns the current state of k9w's scheduled backups to
	// object storage (nil reports backups as not configured).
	BackupStatus func(ctx context.Context) (BackupStatus, error)
	// Hidden reports objects in cluster that must never be named in the group;
	// nil hides nothing.
	Hidden func(cluster, ns, name string) bool
	// AI is nil when the assistant is off.
	AI Assistant
	// Auth verifies local accounts and TOTP codes for Telegram private chat.
	// Nil disables private-chat authentication (e.g. dev mode without accounts).
	Auth PrivateAuth
	// CanMute checks the paired account's role for an object's namespace.
	CanMute func(account AccountInfo, cluster, namespace string) bool
	// UserTimezone, when set, returns the IANA timezone name for a k9w account
	// (e.g. "Asia/Ho_Chi_Minh"), or "" to fall back to UTC. Used when formatting
	// timestamps in account security notices.
	UserTimezone func(ctx context.Context, user string) string
	// AIOn, when set, says whether the assistant is switched on now (feature-ai
	// can be switched at runtime). While it is off, questions are refused and
	// nothing goes to a model; the alerts themselves go on.
	// External supplies the alerts from outside k9w (Prometheus, vmalert);
	// nil: none.
	External am.Source
	// AMBackend holds the engine state (silences, notification log,
	// Alertmanager configuration, history): the store of the alerts receiver.
	// Nil keeps it in Backend.
	AMBackend store.Backend
	AIOn      func() bool
	Audit     audit.Auditor
	// Events takes the refusals of the bot for the event log; nil keeps nothing.
	Events events.Sink
	Logger *slog.Logger
	Now    func() time.Time
	// Replica names this process in the claim.
	Replica string
	// Paused stops the leader's work (a restore is running); nil never does.
	Paused func() bool

	// Timings (0: the defaults).
	Tick             time.Duration // how often switches and due alerts are checked
	CheckEvery       time.Duration // how often each enabled cluster is checked
	Window           time.Duration // group_wait of the generated configuration (default 30s)
	ResolveAfter     time.Duration // a condition gone this long is resolved
	LeaseTTL         time.Duration
	ShownFor         time.Duration // how long a Secret stays in a private chat
	AskTimeout       time.Duration // overall bound on answering one question (default 6m)
	SendTimeout      time.Duration // per-channel alert delivery timeout (default 15s)
	ProgressInterval time.Duration // minimum interval between Telegram progress edits (default 1.5s)

	// Mattermost-compatible limits (0: defaults).
	MMReqsPerMin   int           // REST requests per minute per bot token (default 60)
	MMBurst        int           // REST burst size per bot token (default 10)
	MMPostsPerMin  int           // new posts per minute per bot token (default 20)
	MMEditInterval time.Duration // minimum interval between progress edits (default 10s)
	MMSuspendFor   time.Duration // suspension duration after 3x429/5m or suspend response (default 15m)
	MMWSPing       time.Duration // WebSocket ping interval (default 20s)
}

func def(v *time.Duration, d time.Duration) {
	if *v <= 0 {
		*v = d
	}
}

// Service is the feature on one replica. It is safe for concurrent use.
type Service struct {
	o   Options
	log *slog.Logger
	now func() time.Time

	events  chan clusterEvent
	asks    chan ask
	notices *noticeRunner

	questionMu sync.Mutex
	questions  map[questionKey]*questionState

	limMu sync.Mutex
	lims  map[string]*limiter
	// direct bounds private messages and /secret per Telegram account.
	direct directLimiter
	// mmDirect bounds direct messages per Mattermost user ID.
	mmDirect mmDirectLimiter
	// mmGateMu guards per-token-hash rate limiters and suspension gates.
	mmGateMu sync.Mutex
	mmGates  map[string]*mmTokenGate
	// mmHTTP and mmWSHTTP are shared netguard-protected clients for Mattermost-compatible
	// REST and WebSocket traffic (or Options.HTTPClient when tests inject one).
	mmHTTP   *http.Client
	mmWSHTTP *http.Client
	// cfgFileMu guards the cached unified deployment alerts config file.
	cfgFileMu      sync.Mutex
	cfgFileInit    bool
	cfgFileErr     string
	cfgFileHash    [32]byte
	tgFileData     map[string]tgFileCluster
	mmFileData     map[string]mmFileCluster
	cfgFileGen     int64
	deliveryWarned map[string]bool
	// tgTitleMu guards lazily resolved Telegram group titles for file chatIds.
	tgTitleMu sync.Mutex
	tgTitles  map[int64]tgTitleEntry
	// tgHintMu guards cached group-admin lookups, privacy-hint rate limits,
	// bot-admin elections, last-addressed bot tracking and seen non-k9w bots.
	tgHintMu         sync.Mutex
	tgAdminCache     map[tgAdminKey]tgAdminEntry
	tgPrivacyHintAt  map[tgAdminKey]time.Time
	tgBotAdminsCache map[tgAdminKey]tgBotAdminsEntry
	tgLastAddressed  map[tgAdminKey]lastAddressedBot
	tgNonK9wBots     map[tgAdminKey][]nonK9wBot
	// tgMeCache and tgMemberCache keep getMe / getChatMember answers of the
	// admin view of the groups a bot sees (TelegramChats) briefly;
	// tgMovedWarned logs a Helm chat ID left behind by a migration once.
	tgMeCache     map[string]tgMeEntry
	tgMemberCache map[tgAdminKey]tgMemberEntry
	tgMovedWarned map[string]bool
	// reveal reads a Secret as a paired person (SetReveal).
	reveal atomic.Pointer[RevealFunc]

	// onMu guards enabledMap: which clusters are currently enabled on this
	// replica (read by Notify, updated by supervise and SetEnabled).
	onMu       sync.RWMutex
	enabledMap map[string]bool

	kick       chan struct{}
	leaderKick chan struct{}

	// mu guards the lease clock.
	mu        sync.Mutex
	seenSeq   int64
	seenBy    string
	seenSince time.Time
	// leading is true while this replica holds the claim and runs the
	// leader's work.
	leading atomic.Bool

	// amMu guards amc, the engine state of the clusters this replica leads.
	amMu sync.Mutex
	amc  map[string]*amCluster
	// extMu guards extKicks: a flush of cluster at once when its external
	// alerts change.
	extMu    sync.Mutex
	extKicks map[string]chan struct{}

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New builds the service; Start runs it.
func New(o Options) (*Service, error) {
	if o.Backend == nil {
		return nil, errors.New("alerts: no store")
	}
	def(&o.PollTimeout, 30*time.Second)
	def(&o.Tick, 10*time.Second)
	def(&o.CheckEvery, time.Minute)
	def(&o.Window, 30*time.Second)
	def(&o.ResolveAfter, 3*time.Minute)
	def(&o.LeaseTTL, 45*time.Second)
	def(&o.SendTimeout, 15*time.Second)
	if o.QuestionsPerHour <= 0 {
		o.QuestionsPerHour = 20
	}
	if o.QuestionsPerMinute <= 0 {
		o.QuestionsPerMinute = 5
	}
	if o.Audit == nil {
		o.Audit = audit.Nop{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Replica == "" {
		o.Replica = "k9w"
	}
	// A replica that restarts under the same name is a new holder.
	o.Replica += "-" + randomText(4)
	s := &Service{
		o: o, log: o.Logger, now: o.Now,
		events:     make(chan clusterEvent, 64),
		asks:       make(chan ask, 16),
		notices:    newNoticeRunner(),
		lims:       map[string]*limiter{},
		mmGates:    map[string]*mmTokenGate{},
		enabledMap: map[string]bool{clusters.DefaultID: o.Enabled},
		kick:       make(chan struct{}, 1),
		leaderKick: make(chan struct{}, 1),
	}
	if o.HTTPClient != nil {
		s.mmHTTP = o.HTTPClient
		s.mmWSHTTP = o.HTTPClient
	} else {
		pol := s.mmNetPolicy()
		s.mmHTTP = mmGuardedHTTPClient(pol)
		s.mmWSHTTP = mmGuardedWSClient(pol)
	}
	s.alertsFileSnapshot()
	return s, nil
}

func randomText(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

func (s *Service) clusters() []ClusterInfo {
	if s.o.Clusters != nil {
		if list := s.o.Clusters(); len(list) > 0 {
			return list
		}
	}
	return []ClusterInfo{{ID: clusters.DefaultID, Primary: true}}
}

func (s *Service) clusterInfo(cluster string) ClusterInfo {
	for _, c := range s.clusters() {
		if c.ID == cluster {
			return c
		}
	}
	return ClusterInfo{ID: cluster, Primary: cluster == clusters.DefaultID}
}

func (s *Service) volumesFor(cluster string) VolumeStats {
	if s.o.Volumes == nil {
		return nil
	}
	return s.o.Volumes(cluster)
}

func (s *Service) limiterFor(cluster string) *limiter {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	l := s.lims[cluster]
	if l == nil {
		l = newLimiter(s.o.QuestionsPerHour, s.o.QuestionsPerMinute)
		s.lims[cluster] = l
	}
	return l
}

func (s *Service) isOn(cluster string) bool {
	s.onMu.RLock()
	defer s.onMu.RUnlock()
	return s.enabledMap[cluster]
}

func (s *Service) setOn(cluster string, on bool) {
	s.onMu.Lock()
	s.enabledMap[cluster] = on
	s.onMu.Unlock()
}

func (s *Service) anyOn() bool {
	s.onMu.RLock()
	defer s.onMu.RUnlock()
	for _, on := range s.enabledMap {
		if on {
			return true
		}
	}
	return false
}

// Kick asks the supervisor and leader reconciler to re-read switches, tokens
// and the cluster list immediately.
func (s *Service) Kick() {
	if s == nil {
		return
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
	select {
	case s.leaderKick <- struct{}{}:
	default:
	}
}

// Start runs the service until Close. It reads the switches every Tick so that
// per-cluster alerts start and stop across replicas without a restart.
func (s *Service) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(2)
	go func() { defer s.wg.Done(); s.supervise(ctx) }()
	go func() { defer s.wg.Done(); s.runNotices(ctx) }()
	if s.o.External != nil {
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.forwardExternal(ctx) }()
	}
}

// forwardExternal wakes the engine of a cluster whose external alerts changed.
func (s *Service) forwardExternal(ctx context.Context) {
	ch := s.o.External.Changed()
	for {
		select {
		case <-ctx.Done():
			return
		case id, ok := <-ch:
			if !ok {
				return
			}
			select {
			case s.extKick(id) <- struct{}{}:
			default:
			}
		}
	}
}

// extKick is the channel that wakes the engine of cluster.
func (s *Service) extKick(cluster string) chan struct{} {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if s.extKicks == nil {
		s.extKicks = map[string]chan struct{}{}
	}
	c := s.extKicks[cluster]
	if c == nil {
		c = make(chan struct{}, 1)
		s.extKicks[cluster] = c
	}
	return c
}

// Close stops every cluster engine and poller and gives up the claim so that
// another replica takes over at once.
func (s *Service) Close() {
	if s == nil || s.cancel == nil {
		return
	}
	s.cancel()
	s.wg.Wait()
	s.dropAllAM()
	if s.o.HTTPClient == nil {
		s.mmHTTP.CloseIdleConnections()
		s.mmWSHTTP.CloseIdleConnections()
	}
}

// refreshSwitches reads the store once and updates enabledMap for all known clusters.
func (s *Service) refreshSwitches(ctx context.Context) bool {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("alerts: cannot read the switches; they stay as they were", "err", err)
		}
		return s.anyOn()
	}
	next := make(map[string]bool)
	any := false
	for _, c := range s.clusters() {
		on, _, serr := s.enabledFromData(snap.Data, c.ID)
		if serr != nil {
			on = s.isOn(c.ID)
		}
		next[c.ID] = on
		if on {
			any = true
		}
	}
	s.onMu.Lock()
	s.enabledMap = next
	s.onMu.Unlock()
	return any
}

// supervise runs the collector and leader election while at least one cluster
// has alerts enabled.
func (s *Service) supervise(ctx context.Context) {
	var stop context.CancelFunc
	var run sync.WaitGroup
	end := func() {
		if stop == nil {
			return
		}
		stop()
		run.Wait()
		stop = nil
		s.release()
	}
	defer end()
	t := time.NewTicker(s.o.Tick)
	defer t.Stop()
	for {
		any := s.refreshSwitches(ctx)
		switch {
		case any && stop == nil:
			rctx, cancel := context.WithCancel(ctx)
			stop = cancel
			run.Add(2)
			go func() { defer run.Done(); s.collectEvents(rctx) }()
			go func() { defer run.Done(); s.elect(rctx) }()
			s.log.Info("alerts: on")
		case !any && stop != nil:
			end()
			s.log.Info("alerts: off")
		case any && stop != nil:
			select {
			case s.leaderKick <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

// release gives up the claim, if this replica holds it.
func (s *Service) release() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = mutate(ctx, s.o.Backend, keyLease, func(l *lease) error {
		if l.Holder != s.o.Replica {
			return errKeep
		}
		l.Holder, l.Seq = "", l.Seq+1
		return nil
	})
}

// ---- leader election and per-cluster / per-token workers ----

// claim takes or renews the claim and reports whether this replica holds it.
// Another holder is taken over once its Seq has not moved for the TTL, as this
// process's clock counts it.
func (s *Service) claim(ctx context.Context) (bool, error) {
	held := false
	err := mutate(ctx, s.o.Backend, keyLease, func(l *lease) error {
		held = false
		now := s.now()
		if l.Holder != "" && l.Holder != s.o.Replica {
			s.mu.Lock()
			defer s.mu.Unlock()
			if l.Holder != s.seenBy || l.Seq != s.seenSeq {
				s.seenBy, s.seenSeq, s.seenSince = l.Holder, l.Seq, now
			}
			if now.Sub(s.seenSince) < s.o.LeaseTTL {
				return errKeep
			}
		}
		l.Holder, l.Seq, held = s.o.Replica, l.Seq+1, true
		return nil
	})
	return held && err == nil, err
}

func (s *Service) paused() bool { return s.o.Paused != nil && s.o.Paused() }

// HoldsLease reports whether this replica holds the single global alerts
// lease. It accepts a cluster ID for callers that work per cluster and ignores
// it because the same replica runs the alerts engines for every cluster.
func (s *Service) HoldsLease(_ string) bool {
	return s != nil && s.leading.Load()
}

// elect renews the claim and runs the leader's work while it holds it.
func (s *Service) elect(ctx context.Context) {
	var stop context.CancelFunc
	var done sync.WaitGroup
	var renewed time.Time
	end := func() {
		if stop != nil {
			s.leading.Store(false)
			stop()
			done.Wait()
			stop = nil
		}
	}
	start := func() {
		lctx, cancel := context.WithCancel(ctx)
		stop = cancel
		s.leading.Store(true)
		done.Add(1)
		go func() { defer done.Done(); s.runLeader(lctx) }()
		s.log.Info("alerts: this replica polls Telegram and sends the alerts")
	}
	defer end()
	every := s.o.LeaseTTL / 3
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if s.paused() {
			end()
		} else {
			held, err := s.claim(ctx)
			switch {
			case held:
				renewed = s.now()
				if stop == nil {
					start()
				}
			case err == nil:
				end() // another replica holds it
			case stop != nil && s.now().Sub(renewed) > s.o.LeaseTTL*2/3:
				// The store cannot be written: stop before another may start.
				end()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type engineWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type pollerWorker struct {
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.RWMutex
	clusters []string
}

func (w *pollerWorker) getClusters() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return slices.Clone(w.clusters)
}

func (w *pollerWorker) setClusters(cs []string) {
	w.mu.Lock()
	w.clusters = slices.Clone(cs)
	w.mu.Unlock()
}

func sortClusterIDs(ids []string) {
	slices.SortFunc(ids, func(a, b string) int {
		if a == clusters.DefaultID && b != clusters.DefaultID {
			return -1
		}
		if b == clusters.DefaultID && a != clusters.DefaultID {
			return 1
		}
		return cmp.Compare(a, b)
	})
}

func (s *Service) sendTimeout() time.Duration {
	if s.o.SendTimeout > 0 {
		return s.o.SendTimeout
	}
	return 15 * time.Second
}

type mmWorkerKey struct {
	apiURL  string
	wsURL   string
	tokHash string
}

func mmGroupGenHash(entries []string) string {
	slices.Sort(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n")))
	return hex.EncodeToString(sum[:8])
}

// runLeader reconciles one alert engine per enabled cluster and one Telegram
// poller per unique bot token in use.
func (s *Service) runLeader(ctx context.Context) {
	var answerWG sync.WaitGroup
	answerWG.Add(1)
	go func() { defer answerWG.Done(); s.answer(ctx) }()

	engines := map[string]*engineWorker{}
	pollers := map[string]*pollerWorker{}
	mmPollers := map[mmWorkerKey]*mmPollerWorker{}
	lastTokErr := map[string]string{}

	stopAll := func() {
		for id, w := range engines {
			w.cancel()
			<-w.done
			delete(engines, id)
		}
		for h, w := range pollers {
			w.cancel()
			<-w.done
			delete(pollers, h)
		}
		for k, w := range mmPollers {
			w.cancel()
			<-w.done
			delete(mmPollers, k)
		}
		answerWG.Wait()
	}
	defer stopAll()

	reconcile := func() {
		snap, err := s.loadSnap(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("alerts: cannot read store to reconcile watchers", "err", err)
			}
			return
		}
		wantEngines := map[string]bool{}
		type tokGroup struct {
			tok      string
			clusters []string
		}
		type mmGroup struct {
			tok        string
			tokHash    string
			apiURL     string
			wsURL      string
			genEntries []string
			clusters   []string
			channels   map[string][]string
		}
		wantTokens := map[string]*tokGroup{}
		wantMM := map[mmWorkerKey]*mmGroup{}
		for _, c := range s.clusters() {
			on, _, serr := s.enabledFromData(snap.Data, c.ID)
			if serr != nil {
				on = s.isOn(c.ID)
			}
			if !on {
				delete(lastTokErr, c.ID)
				continue
			}
			wantEngines[c.ID] = true
			st, _ := s.settingsFromData(snap.Data, c.ID)
			chs, cerr := s.channelsFromData(snap.Data, c.ID)
			if cerr != nil {
				continue
			}

			var firstTGErr error
			hasAnyReady := false
			for _, ch := range chs {
				if !ch.isEnabledForDelivery(st) {
					continue
				}
				switch ch.rec.Type {
				case ChannelTelegram:
					terr := ch.tokErr
					if terr == nil {
						_, terr = newClient(s.o.APIBase, ch.tok, s.o.HTTPClient)
					}
					if terr != nil {
						if firstTGErr == nil {
							firstTGErr = terr
						}
						continue
					}
					hasAnyReady = true
					if !ch.receives() {
						// Send-only: never poll this token for this channel, so
						// another program can own its updates (no 409 Conflict).
						// A receiving channel with the same token still polls it,
						// once, through wantTokens.
						continue
					}
					h := tokenHash(ch.tok)
					g := wantTokens[h]
					if g == nil {
						g = &tokGroup{tok: ch.tok}
						wantTokens[h] = g
					}
					if !slices.Contains(g.clusters, c.ID) {
						g.clusters = append(g.clusters, c.ID)
					}
				case ChannelMattermost:
					if ch.mmBotReady() {
						hasAnyReady = true
						mh := tokenHash(ch.tok)
						wk := mmWorkerKey{apiURL: ch.mmCfg.APIURL, wsURL: ch.mmCfg.WSURL, tokHash: mh}
						g := wantMM[wk]
						if g == nil {
							g = &mmGroup{
								tok:      ch.tok,
								tokHash:  mh,
								apiURL:   ch.mmCfg.APIURL,
								wsURL:    ch.mmCfg.WSURL,
								channels: map[string][]string{},
							}
							wantMM[wk] = g
						}
						g.genEntries = append(g.genEntries, fmt.Sprintf("%s\x00%s\x00%d", c.ID, ch.rec.ID, ch.mmCfg.Gen))
						if !slices.Contains(g.clusters, c.ID) {
							g.clusters = append(g.clusters, c.ID)
						}
						if ch.mmCfg.ChannelID != "" && !slices.Contains(g.channels[ch.mmCfg.ChannelID], c.ID) {
							g.channels[ch.mmCfg.ChannelID] = append(g.channels[ch.mmCfg.ChannelID], c.ID)
						}
					}
				}
			}
			if firstTGErr != nil && !hasAnyReady && firstTGErr.Error() != lastTokErr[c.ID] {
				lastTokErr[c.ID] = firstTGErr.Error()
				s.setClusterStatusError(ctx, c.ID, firstTGErr)
			} else if hasAnyReady {
				delete(lastTokErr, c.ID)
			}
		}

		// Stop engines for clusters turned off or removed.
		for id, w := range engines {
			if !wantEngines[id] {
				w.cancel()
				<-w.done
				delete(engines, id)
				delete(lastTokErr, id)
			}
		}
		// Start engines for newly enabled clusters.
		for id := range wantEngines {
			if engines[id] == nil {
				wctx, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				engines[id] = &engineWorker{cancel: cancel, done: done}
				cid := id
				go func() { defer close(done); s.clusterEngine(wctx, cid) }()
			}
		}
		// Stop pollers for tokens no longer used.
		for h, w := range pollers {
			if wantTokens[h] == nil {
				w.cancel()
				<-w.done
				delete(pollers, h)
			}
		}
		// Start or update pollers per unique bot token.
		for h, g := range wantTokens {
			sortClusterIDs(g.clusters)
			if pw := pollers[h]; pw != nil {
				pw.setClusters(g.clusters)
				continue
			}
			pctx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			pw := &pollerWorker{cancel: cancel, done: done, clusters: slices.Clone(g.clusters)}
			pollers[h] = pw
			tok, th := g.tok, h
			go func() { defer close(done); s.pollToken(pctx, tok, th, pw.getClusters) }()
		}
		// Stop MM WebSocket workers for keys no longer used or whose gen signature changed.
		wantGen := make(map[mmWorkerKey]string, len(wantMM))
		for wk, g := range wantMM {
			wantGen[wk] = mmGroupGenHash(g.genEntries)
		}
		for wk, w := range mmPollers {
			g := wantMM[wk]
			if g == nil || w.apiURL != g.apiURL || w.wsURL != g.wsURL || w.gen != wantGen[wk] {
				w.cancel()
				<-w.done
				delete(mmPollers, wk)
			}
		}
		// Start or update MM WebSocket workers per (apiURL, wsURL, tokHash).
		for wk, g := range wantMM {
			sortClusterIDs(g.clusters)
			for chID := range g.channels {
				sortClusterIDs(g.channels[chID])
			}
			if mw := mmPollers[wk]; mw != nil {
				mw.setTargets(g.clusters, g.channels)
				continue
			}
			mctx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			mw := &mmPollerWorker{cancel: cancel, done: done, apiURL: g.apiURL, wsURL: g.wsURL, gen: wantGen[wk]}
			mw.setTargets(g.clusters, g.channels)
			mmPollers[wk] = mw
			tok, th, apiURL, wsURL := g.tok, g.tokHash, g.apiURL, g.wsURL
			go func() {
				defer close(done)
				s.mmRunToken(mctx, tok, th, apiURL, wsURL, mw.getClusters, mw.getChannelClusters)
			}()
		}
	}

	reconcile()
	t := time.NewTicker(min(s.o.Tick, mmChannelRefreshMax))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			reconcile()
		case <-s.leaderKick:
			reconcile()
		}
	}
}

func (s *Service) setClusterStatusError(ctx context.Context, cluster string, perr error) {
	err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		now := s.now().UTC()
		rt.Status.Replica = s.o.Replica
		rt.Status.LastError, rt.Status.LastErrAt = perr.Error(), now
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot write the status", "cluster", cluster, "err", err)
	}
}

// ---- the token ----

var errNoToken = errors.New("no bot token: set it in Admin > Clusters (Alerts), or in alerts.telegram.*")

// clientCtx returns the Telegram client for cluster's current token.
func (s *Service) clientCtx(ctx context.Context, cluster string) (*client, error) {
	tok, _, err := s.token(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return newClient(s.o.APIBase, tok, s.o.HTTPClient)
}

// ---- links ----

// baseURL is the configured http(s) address of k9w without a trailing slash;
// "" when PublicURL is empty or invalid. Safe for HTML <a href> links even on
// hosts (such as localhost or bare IPs) that Telegram rejects in URL buttons.
func (s *Service) baseURL() string {
	raw := strings.TrimSpace(s.o.PublicURL)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return strings.TrimRight(raw, "/")
}

// link is the address of k9w to put on an inline keyboard URL button; "" when
// Telegram would reject the host (dotless hostnames such as localhost, or bare
// IP addresses).
func (s *Service) link() string {
	raw := strings.TrimSpace(s.o.PublicURL)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	host := u.Hostname()
	if !strings.Contains(host, ".") {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	return raw
}

// linkFor is the address of k9w pointing to cluster.
func (s *Service) linkFor(cluster string) string {
	u := s.link()
	if u == "" || cluster == "" || cluster == clusters.DefaultID {
		return u
	}
	return strings.TrimRight(u, "/") + "/c/" + url.PathEscape(cluster) + "/"
}

// secretURL builds the one-time Secret viewing link (<PublicURL>/#tgsecret=<token>).
// Returns "" when PublicURL is not configured as an http(s) URL.
func (s *Service) secretURL(token string) string {
	base := s.baseURL()
	if base == "" {
		return ""
	}
	return base + "/#tgsecret=" + token
}

// BotNames returns the sorted unique Telegram bot usernames currently known
// from configured clusters' bot states (without leading '@').
func (s *Service) BotNames(ctx context.Context) []string {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	for _, c := range s.clusters() {
		chs, cerr := s.channelsFromData(snap.Data, c.ID)
		if cerr != nil {
			continue
		}
		for _, ch := range chs {
			// A send-only channel's bot cannot read a private chat: not offered for pairing.
			if !ch.receives() || ch.tokErr != nil || ch.tok == "" {
				continue
			}
			bs, berr := decode[botState](snap.Data, botKey(tokenHash(ch.tok)))
			if berr == nil && bs.BotName != "" {
				seen[bs.BotName] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// ---- admin views & mutations ----

// Summary is one row of the Admin > Alerts overview (one row per cluster).
// It never holds a token or link code.
type Summary struct {
	Cluster           string           `json:"cluster"`
	DisplayName       string           `json:"displayName,omitempty"`
	Primary           bool             `json:"primary"`
	Enabled           bool             `json:"enabled"`
	EnabledSource     string           `json:"enabledSource"`
	DeploymentEnabled bool             `json:"deploymentEnabled"`
	TokenSet          bool             `json:"tokenSet"`
	TokenSource       string           `json:"tokenSource,omitempty"`
	TokenProblem      string           `json:"tokenProblem,omitempty"`
	Linked            bool             `json:"linked"`
	ChatTitle         string           `json:"chatTitle,omitempty"`
	BotName           string           `json:"botName,omitempty"`
	LastPoll          string           `json:"lastPoll,omitempty"`
	LastError         string           `json:"lastError,omitempty"`
	LastErrorAt       string           `json:"lastErrorAt,omitempty"`
	Open              int              `json:"open"`
	Delivery          string           `json:"delivery,omitempty"`
	MMConfigured      bool             `json:"mmConfigured,omitempty"`
	MMState           string           `json:"mmState,omitempty"`
	MMBotName         string           `json:"mmBotName,omitempty"`
	Channels          []ChannelSummary `json:"channels,omitempty"`
}

// View is what a cluster's Alerts settings dialog shows. It never holds the
// token or the code.
type View struct {
	Cluster                   string   `json:"cluster"`
	DisplayName               string   `json:"displayName,omitempty"`
	Primary                   bool     `json:"primary"`
	Settings                  Settings `json:"settings"`
	ForecastMetricsConfigured bool     `json:"forecastMetricsConfigured,omitempty"`
	// Enabled is whether the alerts run now; EnabledSource who decided
	// (deployment: the flag or chart value on primary, default: off on remote,
	// web: the console switch); DeploymentEnabled is that default.
	Enabled           bool   `json:"enabled"`
	EnabledSource     string `json:"enabledSource"`
	DeploymentEnabled bool   `json:"deploymentEnabled"`
	// DeploymentSendResolved says the deployment turns the resolved messages
	// on, so the console does not switch them off.
	DeploymentSendResolved bool `json:"deploymentSendResolved,omitempty"`
	// HelmWarning is set by the HTTP API when alerts are enabled in the console
	// on the primary cluster while Helm has alerts.enabled=false without primary
	// deployment alert configuration (so RBAC/NetworkPolicy may be missing).
	HelmWarning string `json:"helmWarning,omitempty"`
	// TokenSet says a usable token is set; TokenProblem why not. TokenSource
	// is file (a file or Secret of the deployment) or web (set in the
	// console). TokenStorable says the console can store one.
	TokenSet      bool   `json:"tokenSet"`
	TokenProblem  string `json:"tokenProblem,omitempty"`
	TokenSource   string `json:"tokenSource,omitempty"`
	TokenStorable bool   `json:"tokenStorable"`
	// CanManageBot is set by the HTTP API for super-admins (bot token, link,
	// unlink, group assistant settings).
	CanManageBot bool   `json:"canManageBot"`
	Linked       bool   `json:"linked"`
	LinkSource   string `json:"linkSource,omitempty"`
	ChatID       string `json:"chatId,omitempty"`
	ChatTitle    string `json:"chatTitle,omitempty"`
	LinkedAt     string `json:"linkedAt,omitempty"`
	// CodeExpires says a one-time code is waiting.
	CodeExpires string        `json:"codeExpires,omitempty"`
	Status      Status        `json:"status"`
	Mattermost  MMView        `json:"mattermost"`
	Channels    []ChannelView `json:"channels"`
	Deliveries  []Delivery    `json:"deliveries"` // newest first
	Open        int           `json:"open"`
	OpenObjects []AlertObject `json:"openObjects"`
	Muted       []Mute        `json:"muted"`
	AI          bool          `json:"ai"`
	Models      []string      `json:"models"`
	PublicURL   string        `json:"publicURL"`
	Limits      struct {
		PerHour   int `json:"questionsPerHour"`
		PerMinute int `json:"questionsPerUserPerMinute"`
	} `json:"limits"`
}

func (s *Service) settingsFromData(data map[string][]byte, cluster string) (Settings, error) {
	st, err := decode[Settings](data, clusterKey(cluster, keySettings))
	if err != nil {
		return Settings{}, err
	}
	_, hasForecast := st.Rules[KindDiskFillForecast]
	_, hasSecurityFinding := st.Rules[KindSecurityFinding]
	if st.Rules == nil {
		st = DefaultSettings()
	} else {
		st = st.normalise()
	}
	st.SendResolved = st.SendResolved || s.o.SendResolved
	if st.Delivery == "" && !s.channelsInitialized(data, cluster) {
		st.Delivery = s.defaultDeliveryFromData(cluster)
	}
	if !hasForecast {
		q, err := s.forecastMetrics(cluster)
		r := st.Rules[KindDiskFillForecast]
		r.Enabled = q != nil || err != nil
		st.Rules[KindDiskFillForecast] = r
		st.forecastDefault = &r
	}
	r := st.Rules[KindSecurityFinding]
	on := s.securityFindingsOn(cluster)
	if configured, ok := s.helmSecurityFinding(cluster); ok {
		r = configured
		st.securityFindingDefault = &r
	} else if !hasSecurityFinding {
		r.Enabled = on
		st.securityFindingDefault = &r
	}
	st.Rules[KindSecurityFinding] = r
	return st, nil
}

func (s *Service) forecastMetrics(cluster string) (rightsizing.Query, error) {
	if s.o.ForecastMetrics != nil {
		return s.o.ForecastMetrics(cluster)
	}
	return nil, nil
}

// Settings reads cluster's alert settings.
func (s *Service) Settings(ctx context.Context, cluster string) (Settings, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return Settings{}, err
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return Settings{}, err
	}
	return s.settingsFromData(snap.Data, cluster)
}

func mergeBotStatus(st Status, bs botState) Status {
	if bs.Replica != "" {
		st.Replica = bs.Replica
	}
	if bs.BotName != "" {
		st.BotName = bs.BotName
	}
	if bs.CanReadAllGroupMessages != nil {
		v := *bs.CanReadAllGroupMessages
		st.CanReadAllGroupMessages = &v
	}
	if !bs.LastPoll.IsZero() || bs.LastError != "" {
		st.LastPoll = bs.LastPoll
		st.LastError = bs.LastError
		st.LastErrAt = bs.LastErrAt
	}
	return st
}

func countOpen(rt runtime) int {
	n := 0
	for _, o := range rt.Open {
		if !oneTimeKind(o.Kind) && !o.Resolved {
			n++
		}
	}
	return n
}

func (s *Service) viewFromData(data map[string][]byte, info ClusterInfo) (View, error) {
	var v View
	var err error
	v.Cluster, v.DisplayName, v.Primary = info.ID, info.DisplayName, info.Primary
	if v.Settings, err = s.settingsFromData(data, info.ID); err != nil {
		return v, err
	}
	rt, err := decode[runtime](data, clusterKey(info.ID, keyRuntime))
	if err != nil {
		return v, err
	}
	v.DeploymentEnabled, _ = s.defaultEnabled(info.ID)
	if v.Enabled, v.EnabledSource, err = s.enabledFromData(data, info.ID); err != nil {
		return v, err
	}
	chs, err := s.channelsFromData(data, info.ID)
	if err != nil {
		return v, err
	}
	v.Channels = make([]ChannelView, 0, len(chs))
	var firstTG *ChannelView
	var firstTGTokenHash string // "" when the first Telegram channel is send-only
	var firstMM *ChannelView
	for i := range chs {
		cv := s.channelViewFromResolved(data, info.ID, v.Enabled, chs[i])
		v.Channels = append(v.Channels, cv)
		if cv.Type == ChannelTelegram && firstTG == nil {
			firstTG = &v.Channels[len(v.Channels)-1]
			if chs[i].tokErr == nil && chs[i].tok != "" && chs[i].receives() {
				firstTGTokenHash = tokenHash(chs[i].tok)
			}
		}
		if cv.Type == ChannelMattermost && firstMM == nil {
			firstMM = &v.Channels[len(v.Channels)-1]
		}
	}

	v.Status = rt.Status
	q, metricsErr := s.forecastMetrics(info.ID)
	v.ForecastMetricsConfigured = q != nil || metricsErr != nil
	v.DeploymentSendResolved = s.o.SendResolved
	if q == nil {
		if v.Status.RuleErrors == nil {
			v.Status.RuleErrors = make(map[string]string)
		}
		if metricsErr == nil {
			v.Status.RuleErrors[KindDiskFillForecast] = forecastNeedsMetrics
		} else {
			v.Status.RuleErrors[KindDiskFillForecast] = readError(metricsErr)
		}
	} else if v.Status.RuleErrors[KindDiskFillForecast] == forecastNeedsMetrics {
		delete(v.Status.RuleErrors, KindDiskFillForecast)
	}
	if info.Primary && s.o.BackupStatus == nil && v.Settings.Rules[KindBackupFailed].Enabled && v.Status.RuleErrors[KindBackupFailed] == "" {
		re := maps.Clone(v.Status.RuleErrors)
		if re == nil {
			re = map[string]string{}
		}
		re[KindBackupFailed] = backupsNotConfigured
		v.Status.RuleErrors = re
	}
	if firstTG != nil {
		v.TokenSet = firstTG.TokenSet
		v.TokenProblem = firstTG.TokenProblem
		v.TokenSource = firstTG.TokenSource
		v.TokenStorable = firstTG.Storable
		v.Linked = firstTG.Linked
		v.LinkSource = firstTG.LinkSource
		v.ChatID = firstTG.ChatID
		v.ChatTitle = firstTG.ChatTitle
		v.LinkedAt = firstTG.LinkedAt
		v.CodeExpires = firstTG.CodeExpires
		if firstTGTokenHash != "" {
			if bs, berr := decode[botState](data, botKey(firstTGTokenHash)); berr == nil {
				v.Status = mergeBotStatus(v.Status, bs)
			}
		}
	} else {
		v.TokenStorable = !s.tokenFromFile(info.ID) && len(s.o.TokenKey) > 0
		v.TokenProblem = errNoToken.Error()
		if l, linkSrc, lerr := s.tgEffectiveLink(data, info.ID); lerr == nil {
			v.LinkSource = linkSrc
			if l.CodeHash != "" && s.now().Before(l.CodeExpires) {
				v.CodeExpires = l.CodeExpires.UTC().Format(time.RFC3339)
			}
		}
	}

	if firstMM != nil {
		v.Mattermost = MMView{
			Configured:     firstMM.Configured,
			Source:         firstMM.Source,
			ConfigSource:   firstMM.ConfigSource,
			ChannelSource:  firstMM.ChannelSource,
			Storable:       firstMM.Storable && firstMM.ConfigSource != SourceFile,
			APIURL:         firstMM.APIURL,
			WSURL:          firstMM.WSURL,
			ChannelID:      firstMM.ChannelID,
			ChannelName:    firstMM.ChannelName,
			LinkedAt:       firstMM.LinkedAt,
			BotName:        firstMM.BotName,
			State:          firstMM.State,
			LastConnect:    firstMM.LastConnect,
			LastError:      firstMM.LastError,
			LastErrorAt:    firstMM.LastErrorAt,
			SuspendedUntil: firstMM.SuspendedUntil,
		}
	} else if s.channelsInitialized(data, info.ID) {
		v.Mattermost = MMView{
			Storable: !s.mmTokenFromFile(info.ID) && len(s.o.TokenKey) > 0,
			State:    MMStateOff,
		}
	} else {
		v.Mattermost = s.mmViewFromData(data, info.ID, v.Enabled)
	}

	v.Deliveries = make([]Delivery, 0, len(rt.Deliveries))
	for i := len(rt.Deliveries) - 1; i >= 0; i-- {
		d := rt.Deliveries[i]
		d.MuteKeys, d.TelegramChat, d.TelegramMessage = nil, "", ""
		v.Deliveries = append(v.Deliveries, d)
	}
	v.Open = countOpen(rt)
	now := s.now()
	silRaw, _ := s.readAM(context.Background(), clusterKey(info.ID, keySilences))
	muted := activeMutes(silRaw, rt, now)
	v.Muted = sortedMutes(muted)
	v.OpenObjects = openMuteTargets(rt, muted)
	v.Models = []string{}
	if s.aiOnFor(info.ID) {
		v.AI = true
		v.Models = append(v.Models, s.modelsFor(info.ID)...)
	}
	v.PublicURL = s.linkFor(info.ID)
	if v.PublicURL == "" {
		v.PublicURL = s.o.PublicURL
	}
	v.Limits.PerHour, v.Limits.PerMinute = s.o.QuestionsPerHour, s.o.QuestionsPerMinute
	return v, nil
}

func (s *Service) resolveViewFileTitles(ctx context.Context, cluster string, v *View) {
	if fc, ok := s.tgFileCluster(cluster); ok && fc.hasChatID && fc.valid {
		resolvedTitle := s.resolveTGChatTitle(ctx, cluster, fc.chatID)
		if v.LinkSource == SourceFile && v.Linked {
			v.ChatTitle = resolvedTitle
		}
		for i := range v.Channels {
			if v.Channels[i].ID == ChannelTelegram && v.Channels[i].LinkSource == SourceFile && v.Channels[i].Linked {
				v.Channels[i].ChatTitle = resolvedTitle
			}
		}
	}
}

// View reads one cluster's alert state.
func (s *Service) View(ctx context.Context, cluster string) (View, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return View{}, err
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return View{}, err
	}
	v, err := s.viewFromData(snap.Data, s.clusterInfo(cluster))
	if err != nil {
		return v, err
	}
	s.resolveViewFileTitles(ctx, cluster, &v)
	return v, nil
}

// List returns the overview rows for the given clusters (or all known clusters
// when list is nil), reading the store once.
func (s *Service) List(ctx context.Context, list []ClusterInfo) ([]Summary, error) {
	if list == nil {
		list = s.clusters()
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(list))
	for _, info := range list {
		v, err := s.viewFromData(snap.Data, info)
		if err != nil {
			return nil, err
		}
		s.resolveViewFileTitles(ctx, info.ID, &v)
		row := Summary{
			Cluster:           v.Cluster,
			DisplayName:       v.DisplayName,
			Primary:           v.Primary,
			Enabled:           v.Enabled,
			EnabledSource:     v.EnabledSource,
			DeploymentEnabled: v.DeploymentEnabled,
			TokenSet:          v.TokenSet,
			TokenSource:       v.TokenSource,
			TokenProblem:      v.TokenProblem,
			Linked:            v.Linked,
			ChatTitle:         v.ChatTitle,
			BotName:           v.Status.BotName,
			LastError:         v.Status.LastError,
			Open:              v.Open,
			Delivery:          v.Settings.Delivery,
			MMConfigured:      v.Mattermost.Configured,
			MMState:           v.Mattermost.State,
			MMBotName:         v.Mattermost.BotName,
		}
		for _, cv := range v.Channels {
			cs := ChannelSummary{
				ID:       cv.ID,
				Name:     cv.Name,
				Type:     cv.Type,
				Enabled:  cv.Enabled,
				TokenSet: cv.TokenSet,
				BotName:  cv.BotName,
			}
			if cv.Type == ChannelTelegram {
				cs.Ready = cv.TokenSet && cv.Linked
				cs.LastError = cv.LastError
				if !cv.Enabled {
					cs.State = "off"
				} else if cv.LastError != "" {
					cs.State = "error"
				} else if cs.Ready {
					cs.State = "ok"
				}
			} else {
				cs.Ready = cv.Configured && cv.ChannelID != ""
				cs.State = cv.State
				cs.LastError = cv.LastError
			}
			row.Channels = append(row.Channels, cs)
		}
		if !v.Status.LastPoll.IsZero() {
			row.LastPoll = v.Status.LastPoll.UTC().Format(time.RFC3339)
		}
		if !v.Status.LastErrAt.IsZero() {
			row.LastErrorAt = v.Status.LastErrAt.UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	return out, nil
}

// keepResolved keeps the stored choice of resolved messages while the
// deployment turns them on, so saving other settings does not freeze its value.
func (s *Service) keepResolved(next, stored Settings) Settings {
	if s.o.SendResolved {
		next.SendResolved = stored.SendResolved
	}
	return next
}

// DeploymentSendsResolved reports whether the deployment turns the resolved
// messages on for every cluster.
func (s *Service) DeploymentSendsResolved() bool { return s.o.SendResolved }

// PutSettings validates and stores cluster's settings (including an explicit
// Delivery value; empty Delivery resets to automatic / deployment default).
func (s *Service) PutSettings(ctx context.Context, cluster string, in Settings) (Settings, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return in, err
	}
	in, err = in.Validate()
	if err != nil {
		return in, err
	}
	err = mutate(ctx, s.o.Backend, clusterKey(cluster, keySettings), func(st *Settings) error {
		*st = s.keepResolved(in.forStorage(), *st)
		return nil
	})
	if err != nil {
		return in, err
	}
	if in.Delivery == "" {
		return s.Settings(ctx, cluster)
	}
	return in, nil
}

// PutSettingsKeepDelivery validates and stores cluster's settings while
// preserving the stored Delivery field verbatim (so rule-only updates do not
// freeze a deployment-provided delivery default).
func (s *Service) PutSettingsKeepDelivery(ctx context.Context, cluster string, in Settings) (Settings, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return in, err
	}
	in, err = in.Validate()
	if err != nil {
		return in, err
	}
	err = mutate(ctx, s.o.Backend, clusterKey(cluster, keySettings), func(st *Settings) error {
		toSave := s.keepResolved(in.forStorage(), *st)
		toSave.Delivery = st.Delivery
		*st = toSave
		return nil
	})
	if err != nil {
		return in, err
	}
	return s.Settings(ctx, cluster)
}

// codeTTL is how long a link code is good for.
const codeTTL = 10 * time.Minute

const maxCodeTries = 10

func hashCode(code string) string {
	h := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(h[:])
}

// LinkCode makes a new one-time code for cluster; the one before stops working.
// The same pending code may be claimed in Telegram (/link CODE) or in a
// Mattermost-compatible channel (@bot link CODE).
func (s *Service) LinkCode(ctx context.Context, cluster string) (code string, expires time.Time, err error) {
	return s.LinkCodeFor(ctx, cluster, "")
}

// LinkCodeFor makes a one-time link code for cluster, optionally checking
// whether the named channel ("telegram" or "mattermost") is locked by ConfigFile.
func (s *Service) LinkCodeFor(ctx context.Context, cluster, channel string) (code string, expires time.Time, err error) {
	cluster, err = normCluster(cluster)
	if err != nil {
		return "", time.Time{}, err
	}
	switch channel {
	case ChannelTelegram:
		if s.tgLinkFromFile(cluster) {
			return "", time.Time{}, ErrConfigFromFile
		}
	case ChannelMattermost:
		if s.mmChannelFromFile(cluster) {
			return "", time.Time{}, ErrConfigFromFile
		}
	case "":
		if s.tgLinkFromFile(cluster) {
			if s.mmChannelFromFile(cluster) {
				return "", time.Time{}, ErrConfigFromFile
			}
			if snap, serr := s.loadSnap(ctx); serr == nil && !s.mmReadyFromData(snap.Data, cluster) {
				return "", time.Time{}, ErrConfigFromFile
			}
		}
	default:
		return "", time.Time{}, invalidf("channel must be telegram or mattermost")
	}
	code = strings.ToUpper(randomText(5))
	expires = s.now().Add(codeTTL).UTC()
	h := hashCode(code)
	var chErr error
	_, err = s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			switch channel {
			case ChannelMattermost:
				sawFile := false
				for i := range cur {
					if cur[i].Type != ChannelMattermost {
						continue
					}
					if cur[i].ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
						sawFile = true
						continue
					}
					cur[i].CodeHash, cur[i].CodeExpires, cur[i].Tries = h, expires, 0
					return cur, nil
				}
				if sawFile {
					chErr = ErrConfigFromFile
				} else {
					chErr = invalidf("no Mattermost-compatible channel configured")
				}
				return nil, chErr
			case ChannelTelegram:
				sawFile, sawSendOnly := false, false
				for i := range cur {
					if cur[i].Type != ChannelTelegram {
						continue
					}
					if cur[i].ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
						sawFile = true
						continue
					}
					if s.recSendOnly(cluster, cur[i]) {
						sawSendOnly = true
						continue
					}
					if cur[i].Link == nil {
						cur[i].Link = &Link{}
					}
					cur[i].Link.CodeHash, cur[i].Link.CodeExpires, cur[i].Link.Tries = h, expires, 0
					return cur, nil
				}
				if sawFile {
					chErr = ErrConfigFromFile
				} else if sawSendOnly {
					chErr = errSendOnlyLinkCode
				} else {
					chErr = invalidf("no Telegram channel configured")
				}
				return nil, chErr
			default:
				// Unscoped LinkCode (""): may be claimed once by either the first non-file
				// Telegram channel or the first non-file Mattermost-compatible channel;
				// claiming clears matching CodeHash across all channels.
				setAny := false
				for i := range cur {
					if cur[i].Type != ChannelTelegram {
						continue
					}
					if cur[i].ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
						continue
					}
					if s.recSendOnly(cluster, cur[i]) {
						continue
					}
					if cur[i].Link == nil {
						cur[i].Link = &Link{}
					}
					cur[i].Link.CodeHash, cur[i].Link.CodeExpires, cur[i].Link.Tries = h, expires, 0
					setAny = true
					break
				}
				for i := range cur {
					if cur[i].Type != ChannelMattermost {
						continue
					}
					if cur[i].ID == ChannelMattermost && s.mmChannelFromFile(cluster) {
						continue
					}
					cur[i].CodeHash, cur[i].CodeExpires, cur[i].Tries = h, expires, 0
					setAny = true
					break
				}
				if setAny {
					return cur, nil
				}
				if s.tgLinkFromFile(cluster) || s.mmChannelFromFile(cluster) {
					chErr = ErrConfigFromFile
				} else {
					chErr = invalidf("no linkable channel configured")
				}
				return nil, chErr
			}
		},
		func(data map[string][]byte) error {
			l, derr := decode[Link](data, clusterKey(cluster, keyLink))
			if derr != nil {
				return derr
			}
			l.CodeHash, l.CodeExpires, l.Tries = h, expires, 0
			return setStoredJSON(data, clusterKey(cluster, keyLink), l)
		},
	)
	if err != nil {
		if chErr != nil {
			return "", time.Time{}, chErr
		}
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// useCode links chat to cluster when code is cluster's pending one.
// If countWrong is true and code does not match an active code, Tries is
// incremented (expiring after maxCodeTries).
func (s *Service) useCode(ctx context.Context, cluster, code string, chat tgChat, by string, countWrong bool) (bool, error) {
	cluster, err := normCluster(cluster)
	if err != nil {
		return false, err
	}
	now := s.now()
	h := hashCode(code)
	ok := false
	_, err = s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			ok = false
			changed := false
			for i := range cur {
				ch := &cur[i]
				if ch.Type != ChannelTelegram || ch.Link == nil {
					continue
				}
				if ch.ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
					continue
				}
				if s.recSendOnly(cluster, *ch) {
					continue
				}
				if ch.Link.CodeHash == "" || !now.Before(ch.Link.CodeExpires) {
					continue
				}
				if subtle.ConstantTimeCompare([]byte(h), []byte(ch.Link.CodeHash)) == 1 {
					ch.Link = &Link{ChatID: chat.ID, Title: clipRunes(chat.Title, 128), LinkedAt: now.UTC(), LinkedBy: by}
					clearCodeHashEverywhere(cur, h)
					ok = true
					changed = true
					break
				}
				if countWrong {
					if ch.Link.Tries++; ch.Link.Tries >= maxCodeTries {
						locked := ch.Link.CodeHash
						ch.Link.CodeHash = ""
						clearCodeHashEverywhere(cur, locked)
					}
					changed = true
				}
			}
			if !changed {
				return nil, errKeep
			}
			return cur, nil
		},
		func(data map[string][]byte) error {
			ok = false
			l, derr := decode[Link](data, clusterKey(cluster, keyLink))
			if derr != nil {
				return derr
			}
			if l.CodeHash == "" || !now.Before(l.CodeExpires) {
				return errKeep
			}
			if subtle.ConstantTimeCompare([]byte(h), []byte(l.CodeHash)) != 1 {
				if !countWrong {
					return errKeep
				}
				if l.Tries++; l.Tries >= maxCodeTries {
					l.CodeHash = ""
				}
				return setStoredJSON(data, clusterKey(cluster, keyLink), l)
			}
			ok = true
			return setStoredJSON(data, clusterKey(cluster, keyLink), Link{ChatID: chat.ID, Title: clipRunes(chat.Title, 128), LinkedAt: now.UTC(), LinkedBy: by})
		},
	)
	return ok && err == nil, err
}

// forget drops what belonged to the group that was linked to cluster.
func (s *Service) forget(ctx context.Context, cluster string) {
	if err := s.migrateMutes(ctx, cluster); err != nil {
		s.log.Warn("alerts: cannot move the mutes into silences", "cluster", cluster, "err", err)
	}
	mutes := s.mutesAt(ctx, cluster, DefaultSettings())
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		maps.DeleteFunc(rt.Open, func(key string, o *Open) bool {
			if muted, _ := mutes.of(o); muted {
				o.Sent, o.Channels = time.Time{}, nil
				return false
			}
			return true
		})
		rt.Threads, rt.Sent, rt.Inbox = nil, nil, nil
		rt.Pending = nil
		rt.ActiveConv, rt.ActiveAt, rt.ActiveChannels = "", time.Time{}, nil
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot clear the state of the unlinked group", "cluster", cluster, "err", err)
	}
	// What the channels were told goes with them.
	s.dropChannelLog(ctx, cluster, nil)
	if s.o.AI != nil {
		if err := s.o.AI.Forget(ctx, cluster); err != nil {
			s.log.Warn("alerts: cannot delete the conversations of the unlinked group", "cluster", cluster, "err", err)
		}
	}
}

func (s *Service) forgetChannel(ctx context.Context, cluster, chType, channelID string, otherSameType, otherAny bool) {
	if !otherAny && chType == ChannelTelegram {
		s.forget(ctx, cluster)
		return
	}
	if channelID != "" {
		s.dropChannelLog(ctx, cluster, func(id string) bool { return id == channelID })
	}
	_ = mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		changed := false
		if channelID != "" {
			for _, o := range rt.Open {
				if o != nil && o.Channels != nil {
					if _, ok := o.Channels[channelID]; ok {
						delete(o.Channels, channelID)
						changed = true
					}
				}
			}
			if _, ok := rt.ActiveChannels[channelID]; ok {
				delete(rt.ActiveChannels, channelID)
				changed = true
			}
		}
		switch chType {
		case ChannelTelegram:
			if !otherSameType {
				if len(rt.Threads) > 0 || rt.ActiveConv != "" || !rt.ActiveAt.IsZero() {
					rt.Threads = nil
					rt.ActiveConv, rt.ActiveAt = "", time.Time{}
					changed = true
				}
			} else if channelID != "" {
				before := len(rt.Threads)
				rt.Threads = slices.DeleteFunc(rt.Threads, func(th thread) bool {
					return th.ChannelID == channelID
				})
				if len(rt.Threads) != before {
					changed = true
				}
			}
		case ChannelMattermost:
			if !otherSameType {
				if len(rt.MMThreads) > 0 || rt.MMActiveConv != "" || !rt.MMActiveAt.IsZero() || len(rt.MMAlerts) > 0 {
					rt.MMThreads, rt.MMAlerts = nil, nil
					rt.MMActiveConv, rt.MMActiveAt = "", time.Time{}
					changed = true
				}
			} else if channelID != "" {
				b1, b2 := len(rt.MMThreads), len(rt.MMAlerts)
				rt.MMThreads = slices.DeleteFunc(rt.MMThreads, func(th mmThread) bool {
					return th.ChannelID == channelID
				})
				rt.MMAlerts = slices.DeleteFunc(rt.MMAlerts, func(a mmAlertPost) bool {
					return a.ChannelID == channelID
				})
				if len(rt.MMThreads) != b1 || len(rt.MMAlerts) != b2 {
					changed = true
				}
			}
		}
		if !changed {
			return errKeep
		}
		return nil
	})
}

// Unlink forgets cluster's linked Telegram group and its conversations.
func (s *Service) Unlink(ctx context.Context, cluster string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if s.tgLinkFromFile(cluster) {
		return ErrConfigFromFile
	}
	var unlinkedID string
	var otherSameType, otherAny bool
	unlinked := false
	if _, err := s.mutateLegacyOrChannels(ctx, cluster,
		func(_ map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			for i := range cur {
				if cur[i].Type == ChannelTelegram && cur[i].Link != nil {
					if cur[i].ID == ChannelTelegram && s.tgLinkFromFile(cluster) {
						continue
					}
					unlinkedID = cur[i].ID
					cur[i].Link = nil
					unlinked = true
					otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, cur, ChannelTelegram, cur[i].ID)
					return cur, nil
				}
			}
			return nil, errKeep
		},
		func(data map[string][]byte) error {
			if err := setStoredJSON(data, clusterKey(cluster, keyLink), Link{}); err != nil {
				return err
			}
			unlinkedID = ChannelTelegram
			unlinked = true
			if recs, _, lerr := s.loadChannelRecords(data, cluster); lerr == nil {
				otherSameType, otherAny = s.linkedSiblingsInRecords(cluster, recs, ChannelTelegram, ChannelTelegram)
			}
			return nil
		},
	); err != nil {
		return err
	}
	if unlinked {
		s.forgetChannel(ctx, cluster, ChannelTelegram, unlinkedID, otherSameType, otherAny)
	}
	return nil
}

// ErrNotLinked: there is no group to send to.
var ErrNotLinked = errors.New("alerts: no Telegram group is linked")

// SendTest sends one test message to every enabled configured channel of cluster.
func (s *Service) SendTest(ctx context.Context, cluster string) error {
	return s.SendTestChannel(ctx, cluster, "")
}

// SendTestChannel sends one test message to channelID (or all enabled configured channels when empty).
func (s *Service) SendTestChannel(ctx context.Context, cluster, channelID string) error {
	cluster, err := normCluster(cluster)
	if err != nil {
		return err
	}
	channelID = strings.TrimSpace(channelID)
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return err
	}
	st, err := s.settingsFromData(snap.Data, cluster)
	if err != nil {
		return err
	}
	chs, err := s.channelsFromData(snap.Data, cluster)
	if err != nil {
		return err
	}

	type target struct {
		id     string
		name   string
		m      messenger
		chatID string
	}
	var targets []target
	var clientErr error
	for _, ch := range chs {
		if channelID != "" {
			if ch.rec.ID != channelID {
				continue
			}
		} else if !ch.isEnabledForDelivery(st) {
			continue
		}
		switch ch.rec.Type {
		case ChannelTelegram:
			if ch.link.ChatID == 0 {
				continue
			}
			if ch.tokErr != nil {
				if clientErr == nil {
					clientErr = ch.tokErr
				}
				continue
			}
			c, cerr := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient)
			if cerr != nil {
				if clientErr == nil {
					clientErr = cerr
				}
				continue
			}
			targets = append(targets, target{id: ch.rec.ID, name: ch.displayName(), m: s.tgMessenger(c), chatID: formatTGID(ch.link.ChatID)})
		case ChannelMattermost:
			if !ch.mmAlertReady() {
				continue
			}
			mc, _, botID, merr := s.mmClientForChannel(snap.Data, ch)
			if merr != nil {
				if clientErr == nil {
					clientErr = merr
				}
				continue
			}
			targets = append(targets, target{
				id:     ch.rec.ID,
				name:   ch.displayName(),
				m:      &mmMessenger{c: mc, botUserID: botID, editInterval: s.mmEditInterval()},
				chatID: ch.mmCfg.ChannelID,
			})
		}
	}
	if len(targets) == 0 {
		if clientErr != nil {
			return clientErr
		}
		return ErrNotLinked
	}

	var buttons []button
	if u := s.linkFor(cluster); u != "" {
		buttons = []button{{Text: "Open in k9w", URL: u}}
	}
	info := s.clusterInfo(cluster)
	text := formatTestMessage(cluster, info.DisplayName, s.o.PublicURL)
	type testOutcome struct {
		tgt target
		err error
	}
	outcomes := make([]testOutcome, len(targets))
	timeout := s.sendTimeout()
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, t target) {
			defer wg.Done()
			sctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			_, serr := t.m.Send(sctx, t.chatID, t.m.FromHTML(text), "", buttons)
			outcomes[idx] = testOutcome{tgt: t, err: serr}
		}(i, tgt)
	}
	wg.Wait()

	var firstErr error
	deliveries := make([]Delivery, 0, len(outcomes))
	for _, out := range outcomes {
		d := Delivery{
			ChannelID:   out.tgt.id,
			ChannelName: out.tgt.name,
			ChannelType: out.tgt.m.Kind(),
			Kind:        "test",
			State:       "test",
			Count:       1,
			Result:      "sent",
		}
		if out.err != nil {
			d.Result, d.Error = "failed", out.err.Error()
			if firstErr == nil {
				firstErr = out.err
			}
			s.log.Warn("alerts: cannot send test alert", "cluster", cluster, "channelId", out.tgt.id, "channel", out.tgt.name, "type", out.tgt.m.Kind(), "err", out.err)
		}
		deliveries = append(deliveries, d)
	}
	if werr := mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		for _, d := range deliveries {
			s.logDelivery(rt, d)
		}
		return nil
	}); werr != nil {
		s.log.Warn("alerts: cannot write the delivery log", "cluster", cluster, "err", werr)
	}
	if firstErr != nil {
		return fmt.Errorf("alerts: %w", firstErr)
	}
	return nil
}

// logDelivery appends one entry to the delivery log and returns its id.
func (s *Service) logDelivery(rt *runtime, d Delivery) string {
	if d.ID == "" {
		d.ID = randomText(8)
	}
	d.At = s.now().UTC()
	rt.Deliveries = append(rt.Deliveries, d)
	if n := len(rt.Deliveries) - maxDeliveries; n > 0 {
		rt.Deliveries = rt.Deliveries[n:]
	}
	if len(d.MuteKeys) > 0 {
		// Keep complete groups for recent mute actions within a fixed reference budget.
		budget := 2 * maxOpen
		for i := len(rt.Deliveries) - 1; i >= 0; i-- {
			budget -= len(rt.Deliveries[i].MuteKeys)
			if budget < 0 {
				rt.Deliveries[i].MuteKeys = nil
				rt.Deliveries[i].TelegramChat, rt.Deliveries[i].TelegramMessage = "", ""
			}
		}
	}
	return d.ID
}
