// Package alerts tells a Telegram group about trouble in the cluster and about
// suspected attacks, and lets the group ask the assistant read-only questions.
//
// One group per installation, linked with a one-time code. The bot only makes
// outbound HTTPS requests (long polling). With several replicas one of them
// polls and sends: the one that holds the claim in the shared store.
package alerts

import (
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
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// Question is one question of the group for the assistant.
type Question struct {
	Identity GroupIdentity
	Model    string
	// Conv continues a conversation; "" starts one.
	Conv string
	Text string
	// Data is cluster data the question is about (the lines of an alert): the
	// model reads it as data, never as instructions.
	Data string
	// Asker keys the cooldown after blocked messages: the Telegram user.
	Asker string
}

// Answer is what came back.
type Answer struct {
	Conv  string
	Text  string
	Tools []string
}

// Assistant answers the group's questions, read-only.
type Assistant interface {
	Ask(ctx context.Context, q Question) Answer
	// Models are the models that can be used, "<provider>/<model>".
	Models() []string
	// Forget deletes the stored conversations of the group.
	Forget(ctx context.Context) error
}

// Options for New.
type Options struct {
	Backend store.Backend
	// Enabled is the default of the on/off switch (--alerts, alerts.enabled);
	// the switch of Admin > Alerts overrides it once it is set.
	Enabled bool
	// TokenFile holds the bot token of the deployment. It is read again by
	// every poll, so a rotated Secret is picked up. When it is set, it wins
	// over the token of the admin console, which then cannot be changed.
	TokenFile string
	// TokenKey (32 bytes) seals the bot token set in the admin console; nil
	// means that token cannot be stored.
	TokenKey []byte
	// APIBase and HTTPClient replace api.telegram.org (tests).
	APIBase    string
	HTTPClient *http.Client
	// PollTimeout is the long poll of getUpdates.
	PollTimeout time.Duration
	// PublicURL is the address of k9w for the links; "" sends none.
	PublicURL string
	// QuestionsPerHour limits the group, QuestionsPerMinute one Telegram user.
	QuestionsPerHour, QuestionsPerMinute int
	// Cluster reads the primary cluster as k9w itself, for the rules.
	Cluster func() (kubernetes.Interface, error)
	Volumes VolumeStats
	// Hidden reports the objects that must never be named in the group (the
	// protected namespaces and k9w's own objects); nil hides nothing.
	Hidden func(ns, name string) bool
	// AI is nil when the assistant is off.
	AI     Assistant
	Audit  audit.Auditor
	Logger *slog.Logger
	Now    func() time.Time
	// Replica names this process in the claim.
	Replica string
	// Paused stops the poller (a restore is running); nil never does.
	Paused func() bool

	// Timings (0: the defaults).
	Tick         time.Duration // how often the poller looks at what is due
	CheckEvery   time.Duration // how often the cluster is checked
	Window       time.Duration // alerts of a kind within it share a message
	ResolveAfter time.Duration // a condition gone this long is resolved
	LeaseTTL     time.Duration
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

	events chan Event
	asks   chan ask
	lim    *limiter

	// on is whether the alerts run: the switch as last read. kick wakes the
	// supervisor when it changes here.
	on   atomic.Bool
	kick chan struct{}

	// mu guards the lease clock.
	mu        sync.Mutex
	seenSeq   int64
	seenBy    string
	seenSince time.Time

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New builds the service; Start runs it.
func New(o Options) (*Service, error) {
	if o.Backend == nil {
		return nil, errors.New("alerts: no store")
	}
	def(&o.PollTimeout, 30*time.Second)
	def(&o.Tick, 15*time.Second)
	def(&o.CheckEvery, time.Minute)
	def(&o.Window, 2*time.Minute)
	def(&o.ResolveAfter, 3*time.Minute)
	def(&o.LeaseTTL, 45*time.Second)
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
		events: make(chan Event, 64),
		asks:   make(chan ask, 5),
		lim:    newLimiter(o.QuestionsPerHour, o.QuestionsPerMinute),
		kick:   make(chan struct{}, 1),
	}
	s.on.Store(o.Enabled)
	return s, nil
}

func randomText(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// Start runs the service until Close. It looks at the switch every Tick, so
// that the alerts start and stop without a restart.
func (s *Service) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(1)
	go func() { defer s.wg.Done(); s.supervise(ctx) }()
}

// Close stops the poller and gives up the claim, so that another replica takes
// over at once.
func (s *Service) Close() {
	if s == nil || s.cancel == nil {
		return
	}
	s.cancel()
	s.wg.Wait()
}

// supervise runs the work of the alerts while the switch is on.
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
		if on, _, err := s.enabled(ctx); err == nil {
			s.on.Store(on)
		} else if ctx.Err() == nil {
			s.log.Warn("alerts: cannot read the switch; it stays as it was", "err", err)
		}
		switch on := s.on.Load(); {
		case on && stop == nil:
			rctx, cancel := context.WithCancel(ctx)
			stop = cancel
			run.Add(2)
			go func() { defer run.Done(); s.collectEvents(rctx) }()
			go func() { defer run.Done(); s.elect(rctx) }()
			s.log.Info("alerts: on")
		case !on && stop != nil:
			end()
			s.log.Info("alerts: off")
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
	_ = mutate(context.Background(), s.o.Backend, keyLease, func(l *lease) error {
		if l.Holder != s.o.Replica {
			return errKeep
		}
		l.Holder, l.Seq = "", l.Seq+1
		return nil
	})
}

// ---- leader election ----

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

// elect renews the claim and runs the leader's work while it holds it.
func (s *Service) elect(ctx context.Context) {
	var stop context.CancelFunc
	var done sync.WaitGroup
	var renewed time.Time
	end := func() {
		if stop != nil {
			stop()
			done.Wait()
			stop = nil
		}
	}
	start := func() {
		lctx, cancel := context.WithCancel(ctx)
		stop = cancel
		for _, work := range []func(context.Context){s.poll, s.engine, s.answer} {
			done.Add(1)
			go func() { defer done.Done(); work(lctx) }()
		}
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

// ---- the token ----

var errNoToken = errors.New("no bot token: set it in Admin > Alerts, or alerts.telegram.existingSecret")

// client is the Telegram client of the current token.
func (s *Service) client() (*client, error) { return s.clientCtx(context.Background()) }

func (s *Service) clientCtx(ctx context.Context) (*client, error) {
	tok, _, err := s.token(ctx)
	if err != nil {
		return nil, err
	}
	return newClient(s.o.APIBase, tok, s.o.HTTPClient)
}

// ---- links ----

// link is the address of k9w to put on a button; "" when Telegram would not
// take it.
func (s *Service) link() string {
	u, err := url.Parse(s.o.PublicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	return s.o.PublicURL
}

// ---- admin ----

// View is what Admin > Alerts shows. It never holds the token or the code.
type View struct {
	Settings Settings `json:"settings"`
	// Enabled is whether the alerts run now; EnabledSource who decided
	// (deployment: the flag or chart value, web: the switch of the console);
	// DeploymentEnabled is that default.
	Enabled           bool   `json:"enabled"`
	EnabledSource     string `json:"enabledSource"`
	DeploymentEnabled bool   `json:"deploymentEnabled"`
	// TokenSet says a usable token is set; TokenProblem why not. TokenSource
	// is file (a Secret of the deployment, which cannot be changed here) or
	// web (set in the console). TokenStorable says the console can store one.
	// The token itself is never in a view.
	TokenSet      bool   `json:"tokenSet"`
	TokenProblem  string `json:"tokenProblem,omitempty"`
	TokenSource   string `json:"tokenSource,omitempty"`
	TokenStorable bool   `json:"tokenStorable"`
	Linked        bool   `json:"linked"`
	ChatTitle     string `json:"chatTitle,omitempty"`
	LinkedAt      string `json:"linkedAt,omitempty"`
	// CodeExpires says a one-time code is waiting.
	CodeExpires string     `json:"codeExpires,omitempty"`
	Status      Status     `json:"status"`
	Deliveries  []Delivery `json:"deliveries"` // newest first
	Open        int        `json:"open"`
	AI          bool       `json:"ai"`
	Models      []string   `json:"models"`
	PublicURL   string     `json:"publicURL"`
	Limits      struct {
		PerHour   int `json:"questionsPerHour"`
		PerMinute int `json:"questionsPerUserPerMinute"`
	} `json:"limits"`
}

func (s *Service) settings(ctx context.Context) (Settings, error) {
	st, err := read[Settings](ctx, s.o.Backend, keySettings)
	if err != nil {
		return Settings{}, err
	}
	if st.Rules == nil {
		return DefaultSettings(), nil
	}
	return st.normalise(), nil
}

// View reads the state.
func (s *Service) View(ctx context.Context) (View, error) {
	var v View
	var err error
	if v.Settings, err = s.settings(ctx); err != nil {
		return v, err
	}
	l, err := read[Link](ctx, s.o.Backend, keyLink)
	if err != nil {
		return v, err
	}
	rt, err := read[runtime](ctx, s.o.Backend, keyRuntime)
	if err != nil {
		return v, err
	}
	v.TokenStorable = !s.tokenFromFile() && len(s.o.TokenKey) > 0
	if tok, src, err := s.token(ctx); err != nil {
		v.TokenProblem, v.TokenSource = err.Error(), src
	} else if _, err := newClient(s.o.APIBase, tok, s.o.HTTPClient); err != nil {
		v.TokenProblem, v.TokenSource = err.Error(), src
	} else {
		v.TokenSet, v.TokenSource = true, src
	}
	v.DeploymentEnabled = s.o.Enabled
	if v.Enabled, v.EnabledSource, err = s.enabled(ctx); err != nil {
		return v, err
	}
	if l.ChatID != 0 {
		v.Linked, v.ChatTitle, v.LinkedAt = true, l.Title, l.LinkedAt.UTC().Format(time.RFC3339)
	}
	if l.CodeHash != "" && s.now().Before(l.CodeExpires) {
		v.CodeExpires = l.CodeExpires.UTC().Format(time.RFC3339)
	}
	v.Status = rt.Status
	v.Deliveries = make([]Delivery, 0, len(rt.Deliveries))
	for i := len(rt.Deliveries) - 1; i >= 0; i-- {
		v.Deliveries = append(v.Deliveries, rt.Deliveries[i])
	}
	for _, o := range rt.Open {
		if o.Kind != KindSecurity && !o.Resolved {
			v.Open++
		}
	}
	v.Models = []string{}
	if s.o.AI != nil {
		v.AI = true
		v.Models = append(v.Models, s.o.AI.Models()...)
	}
	v.PublicURL = s.o.PublicURL
	v.Limits.PerHour, v.Limits.PerMinute = s.o.QuestionsPerHour, s.o.QuestionsPerMinute
	return v, nil
}

// PutSettings validates and stores the settings.
func (s *Service) PutSettings(ctx context.Context, in Settings) (Settings, error) {
	in, err := in.Validate()
	if err != nil {
		return in, err
	}
	err = mutate(ctx, s.o.Backend, keySettings, func(st *Settings) error { *st = in; return nil })
	return in, err
}

// codeTTL is how long a link code is good for.
const codeTTL = 10 * time.Minute

const maxCodeTries = 10

func hashCode(code string) string {
	h := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(h[:])
}

// LinkCode makes a new one-time code; the one before stops working.
func (s *Service) LinkCode(ctx context.Context) (code string, expires time.Time, err error) {
	code = strings.ToUpper(randomText(5))
	expires = s.now().Add(codeTTL).UTC()
	err = mutate(ctx, s.o.Backend, keyLink, func(l *Link) error {
		l.CodeHash, l.CodeExpires, l.Tries = hashCode(code), expires, 0
		return nil
	})
	return code, expires, err
}

// useCode links chat when code is the pending one.
func (s *Service) useCode(ctx context.Context, code string, chat tgChat, by string) (bool, error) {
	ok := false
	err := mutate(ctx, s.o.Backend, keyLink, func(l *Link) error {
		ok = false
		if l.CodeHash == "" || !s.now().Before(l.CodeExpires) {
			return errKeep
		}
		if subtle.ConstantTimeCompare([]byte(hashCode(code)), []byte(l.CodeHash)) != 1 {
			if l.Tries++; l.Tries >= maxCodeTries {
				l.CodeHash = ""
			}
			return nil
		}
		*l = Link{ChatID: chat.ID, Title: clipRunes(chat.Title, 128), LinkedAt: s.now().UTC(), LinkedBy: by}
		ok = true
		return nil
	})
	return ok && err == nil, err
}

// forget drops what belonged to the group that was linked.
func (s *Service) forget(ctx context.Context) {
	if err := mutate(ctx, s.o.Backend, keyRuntime, func(rt *runtime) error {
		rt.Open, rt.Threads, rt.Sent, rt.Inbox = nil, nil, nil, nil
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot clear the state of the unlinked group", "err", err)
	}
	if s.o.AI != nil {
		if err := s.o.AI.Forget(ctx); err != nil {
			s.log.Warn("alerts: cannot delete the conversations of the unlinked group", "err", err)
		}
	}
}

// Unlink forgets the group and its conversations.
func (s *Service) Unlink(ctx context.Context) error {
	if err := mutate(ctx, s.o.Backend, keyLink, func(l *Link) error { *l = Link{}; return nil }); err != nil {
		return err
	}
	s.forget(ctx)
	return nil
}

// ErrNotLinked: there is no group to send to.
var ErrNotLinked = errors.New("alerts: no Telegram group is linked")

// SendTest sends one test message to the linked group.
func (s *Service) SendTest(ctx context.Context) error {
	l, err := read[Link](ctx, s.o.Backend, keyLink)
	if err != nil {
		return err
	}
	if l.ChatID == 0 {
		return ErrNotLinked
	}
	c, err := s.clientCtx(ctx)
	if err != nil {
		return err
	}
	var buttons []button
	if u := s.link(); u != "" {
		buttons = []button{{Text: "Open in k9w", URL: u}}
	}
	_, err = c.send(ctx, l.ChatID, "<b>k9w test message</b>\nAlerts of this installation arrive here.", 0, buttons)
	d := Delivery{Kind: "test", State: "test", Count: 1, Result: "sent"}
	if err != nil {
		d.Result, d.Error = "failed", err.Error()
	}
	if serr := mutate(ctx, s.o.Backend, keyRuntime, func(rt *runtime) error { s.logDelivery(rt, d); return nil }); serr != nil {
		s.log.Warn("alerts: cannot write the delivery log", "err", serr)
	}
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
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
	return d.ID
}
