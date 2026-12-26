// Package server is the HTTP side of k9w: router, middleware, JSON API,
// static frontend.
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/overview"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/promcache"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/pulses"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/ws"
)

// Authenticator answers every authentication question the server asks.
// The dev-mode implementation is DevAuth; the auth package provides the
// real one.
type Authenticator interface {
	// Identify returns who is behind r. Errors that implement CodedError
	// (e.g. code "unauthenticated", "totp_required", "enroll_required") are
	// sent with their status and code; any other error is 401 unauthenticated.
	Identify(r *http.Request) (kube.Identity, error)
	// CSRFToken returns the CSRF token of r's session, for /api/me.
	CSRFToken(r *http.Request) string
	// CheckCSRF reports whether r carries a valid X-CSRF-Token header.
	CheckCSRF(r *http.Request) bool
	// StepUp reports whether r's session has a recent two-factor step-up and until
	// when it is valid. Exec over WebSocket calls it with the (older) upgrade
	// request, so it must reflect that the step-up has since expired or the
	// session ended. A step-up made after r was sent does not count.
	StepUp(r *http.Request) (validUntil time.Time, ok bool)
}

// CodedError is an error with an HTTP status and an API error code.
type CodedError interface {
	error
	HTTPStatus() int
	ErrorCode() string
}

// AuthError is a ready-made CodedError.
type AuthError struct {
	Status  int
	Code    string
	Message string
}

func (e *AuthError) Error() string     { return e.Code + ": " + e.Message }
func (e *AuthError) HTTPStatus() int   { return e.Status }
func (e *AuthError) ErrorCode() string { return e.Code }

// DevAuth is the dev-mode authenticator: no login, every request is the
// kubeconfig user, no step-up, one CSRF token per process. The server
// refuses it outside dev mode.
type DevAuth struct{ csrf string }

// randRead fills b with random bytes; a test replaces it to make it fail.
var randRead = rand.Read

// NewDevAuth creates a DevAuth with a random CSRF token.
func NewDevAuth() (*DevAuth, error) {
	tok := make([]byte, 32)
	if _, err := randRead(tok); err != nil {
		return nil, err
	}
	return &DevAuth{csrf: base64.RawURLEncoding.EncodeToString(tok)}, nil
}

// Identify implements Authenticator.
func (*DevAuth) Identify(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil }

// CSRFToken implements Authenticator.
func (a *DevAuth) CSRFToken(*http.Request) string { return a.csrf }

// CheckCSRF implements Authenticator.
func (a *DevAuth) CheckCSRF(r *http.Request) bool {
	got := r.Header.Get("X-CSRF-Token")
	return a.csrf != "" && subtle.ConstantTimeCompare([]byte(got), []byte(a.csrf)) == 1
}

// StepUp implements Authenticator. Dev mode has no step-up.
func (*DevAuth) StepUp(*http.Request) (time.Time, bool) { return time.Time{}, false }

// Options for New.
type Options struct {
	Config *config.Config
	// Kube is the primary cluster ("default").
	Kube *kube.Factory
	// Clusters resolves the cluster a request names. Nil: only the primary one.
	Clusters *clusters.Registry
	Auth     Authenticator
	Hub      *ws.Hub
	Static   fs.FS
	Built    bool
	Logger   *slog.Logger
	// Version is the k9w version reported by /api/me.
	Version string
	// PauseReason reports why requests other than /healthz must wait (ADR 0016).
	// Nil or an empty reason allows requests through.
	PauseReason func() PauseReason
	// AdminWarnings returns problems of k9w itself (a failed scheduled
	// backup) that the header diagnostic shows to members of k9w:super-admin, as
	// the section "k9w" of /api/diag. Nil: none.
	AdminWarnings func() []diag.Finding
	// AuthHandler serves /api/auth/. It does its own Origin and CSRF checks
	// (docs/api.md B.2); the CSRF middleware skips that prefix. Required
	// outside dev mode.
	AuthHandler http.Handler
	// AdminHandler serves /api/admin/ (account administration). It checks the
	// session, the admin group, CSRF and step-up itself. Nil in dev mode.
	AdminHandler http.Handler
	// Alertmanager serves /alertmanager/ (API v2 of Alertmanager for tools, and
	// with --alerts-ingest-on-main the alert-ingest routes). It authenticates
	// itself: a session, or a token of the cluster in its path. Nil: not served.
	Alertmanager http.Handler
	// AuthMiddleware wraps the router, inside the host check and body limit
	// and outside the CSRF check, so every handler sees the session it
	// resolved (and it can slide the idle timeout). Required outside dev mode.
	AuthMiddleware func(http.Handler) http.Handler
	// Auditor records exec start and end. Nil logs them with Logger.
	Auditor ws.Auditor
	// Audit records write actions and Secret reveals. Required when either
	// is enabled.
	Audit audit.Auditor
	// WSRecheck validates a WebSocket's session every WSRecheckInterval
	// (default 60 s). Nil outside dev mode re-runs Auth.Identify on the
	// upgrade request and requires the same identity.
	WSRecheck         func(*http.Request) error
	WSRecheckInterval time.Duration
	// WSRecheckOpen, when set, is the check of what is already open on a
	// socket (shells, log follows, watches); WSRecheck then guards only what
	// is new. Nil: WSRecheck guards both.
	WSRecheckOpen func(*http.Request) error
	// WSRecheckFresh is how long a passed check also covers new
	// subscriptions and log streams (default 5 s).
	WSRecheckFresh time.Duration
	// AI is the assistant; nil turns it off. Required when Config.Features.AI
	// is set, and it needs Audit.
	AI *ai.Service
	// AIKeys stores personal API keys for the assistant; nil makes their
	// routes answer 501 (dev mode, no store).
	AIKeys AIKeys
	// Prefs stores the UI preferences of each account; nil (dev mode) keeps
	// them in the browser only.
	Prefs Prefs
	// Security, when set, is told of the security events that have no audit
	// line (security.go): the kind, the user and the client address, each
	// empty when unknown. It must not block.
	Security func(kind, user, ip string)
	// SecurityCluster, when set, receives the same events with the cluster id
	// (empty for installation-wide requests); it takes precedence over Security.
	SecurityCluster func(kind, user, ip, cluster string)
	// SecurityAt, when set, also receives the object the request named (the zero
	// Target when none); it takes precedence over both.
	SecurityAt func(kind, user, ip, cluster string, t stats.Target)
	// Reads records the reads of cluster data in the audit log; nil records none.
	Reads *audit.Reads
	// Events takes the same refusals with the object they were about, for the
	// event log; nil keeps nothing.
	Events events.Sink
	// RightSizing answers the usage behind the right-sizing view; nil (or the
	// feature off) makes its routes answer feature_disabled.
	RightSizing *rightsizing.Engine
	// RightSizingOn says whether right-sizing is on now (the switch of the admin
	// console over the deployment's default); nil: Config.Features.RightSizing.
	RightSizingOn func() bool
	// RightSizingClusterOn overrides RightSizingOn per cluster when set.
	RightSizingClusterOn func(cluster string) bool
	// TrafficOn says whether the service traffic map is on for cluster; nil: off.
	TrafficOn func(cluster string) bool
	// TrafficSource returns the configured traffic map source ("auto", "otel"
	// or "obi") for cluster; nil or empty defaults to "auto".
	TrafficSource   func(cluster string) string
	SecurityCheck   SecurityCheck
	SecurityCheckOn func(ctx context.Context, cluster string, fresh bool) bool
	// FeaturesFn, when set, supplies Config.Features dynamically at runtime.
	FeaturesFn func() config.Features
	// DebugFn, when set, supplies Config.Debug dynamically at runtime.
	DebugFn func() config.Debug
	// ClusterDebugFn, when set, supplies per-cluster debug settings for a
	// cluster id. Nil reads them from Clusters.DebugOf(cluster).
	ClusterDebugFn func(cluster string) ws.ClusterDebug
	// ExecIdleFn, when set, overrides Config.ExecIdleTimeout dynamically.
	ExecIdleFn func() time.Duration
	// TerminalMaxSessionsFn and TerminalFileMaxBytesFn, when set, override
	// Config.TerminalMaxSessions and Config.TerminalFileMaxBytes at runtime.
	TerminalMaxSessionsFn  func() int
	TerminalFileMaxBytesFn func() int64
	// TimezoneFn, when set, supplies Config.Timezone dynamically at runtime.
	TimezoneFn func() string
	// Sizing gives the sizing report the metrics source of each cluster and the
	// admin's defaults; nil: no cluster has a source, the defaults are built in.
	Sizing SizingSources
	// Accounts reads a stored account, for can-i about another account
	// (ErrNoAccount when there is none). Nil: only one's own rights.
	Accounts func(ctx context.Context, name string) (Account, error)
	// PortForwards, when set, keeps the port forwards where every replica reads
	// them, so that any of them serves them. Auth must then be a SessionSharer.
	PortForwards *portforward.Records
	// History records and serves how objects changed; nil turns it off.
	History *history.Recorder
	// Pulses holds the in-memory health count and cluster usage history for :pulses.
	Pulses *pulses.Store
	// APITimeout bounds each API handler request to the Kubernetes API server.
	// Zero uses DefaultAPITimeout (20 s).
	APITimeout time.Duration
}

// Server holds the HTTP handler and its dependencies.
type Server struct {
	cfg  *config.Config
	kube *kube.Factory
	// clusters picks the factory of the cluster a request names; kube is its
	// primary one, used for readiness.
	clusters *clusters.Registry
	auth     Authenticator
	audit    audit.Auditor
	log      *slog.Logger
	version  string
	// ai is nil when the assistant is off; proposals is the same service for
	// the write handlers (an interface, so that tests can replace it).
	ai        *ai.Service
	proposals proposals
	aiKeys    AIKeys
	prefs     Prefs
	// connectExec overrides kube.Client.Exec for POST /api/connect in tests.
	connectExec func(ctx context.Context, ns, pod string, o kube.ExecOptions) (int, error)
	// rightSizing is nil when the feature is off.
	rightSizing          *rightsizing.Engine
	rightSizingOn        func() bool
	rightSizingClusterOn func(cluster string) bool
	trafficOn            func(cluster string) bool
	trafficSource        func(cluster string) string
	securityCheck        SecurityCheck
	securityCheckOn      func(context.Context, string, bool) bool
	trafficMu            sync.Mutex
	trafficMemo          map[string]trafficCacheEntry
	featuresFn           func() config.Features
	debugFn              func() config.Debug
	clusterDebugFn       func(cluster string) ws.ClusterDebug
	timezoneFn           func() string
	sizing               SizingSources
	collector            *promcache.Collector
	sizingMu             sync.Mutex
	sizingMemo           map[string]sizingCacheEntry
	security             func(kind, user, ip string)
	securityCluster      func(kind, user, ip, cluster string)
	securityAt           func(kind, user, ip, cluster string, t stats.Target)
	reads                *audit.Reads
	events               events.Sink
	protect              *protect.Policy
	accounts             func(ctx context.Context, name string) (Account, error)
	diag                 *diag.Cache
	overview             *diag.Shared[*overview.Report]
	pulses               *pulses.Store
	pulsesAccess         *diag.Shared[*pulsesAccess]
	// adminWarnings are problems of k9w itself the diagnostic shows to
	// administrators (Options.AdminWarnings).
	adminWarnings func() []diag.Finding
	hosts         map[string]bool
	csp           string
	// pf holds the live port forwards; nil when the feature is off. pfHosts
	// are the Host values of their separate origin, if one is configured.
	pf      *portforward.Manager
	pfHosts map[string]bool
	// pfShared: pf shares its forwards with other replicas.
	pfShared bool
	// history is nil when off; historyNotes bounds the writes being read back.
	history      *history.Recorder
	historyNotes chan struct{}

	readyMu   sync.Mutex
	readyAt   time.Time
	readyOK   bool
	readyTTL  time.Duration
	readyFunc func(context.Context) error
	readyCall *readyCall

	apiTimeoutDur time.Duration

	ws      *ws.Handler
	handler http.Handler

	// recheck validates the session behind a long request, as for a socket.
	recheck func(*http.Request) error
	// drains holds "cluster/node" of the drains running in this replica.
	drains sync.Map
	// stopping ends when Shutdown starts, so a long request ends and is audited.
	stopping context.Context
	stop     context.CancelFunc
	// drainPoll and drainRetry pace a drain; zero means the defaults of
	// kube.DrainOptions. Tests shorten them.
	drainPoll, drainRetry time.Duration
	staticFS              fs.FS
	staticBuilt           bool
}

// API request limits.
const (
	// DefaultAPITimeout bounds a single API request to the Kubernetes API server.
	DefaultAPITimeout = 20 * time.Second
	apiTimeout        = DefaultAPITimeout
	maxBodyBytes      = 1 << 20
	// ShutdownTimeout is how long a shutdown waits: long enough for a write
	// already sent to the API server to be answered and audited.
	ShutdownTimeout = apiTimeout + 5*time.Second
)

func (s *Server) apiTimeout() time.Duration {
	if s.apiTimeoutDur > 0 {
		return s.apiTimeoutDur
	}
	return DefaultAPITimeout
}

// New builds the server. It refuses configurations that would serve
// cluster data without dev mode or real authentication.
func New(o Options) (*Server, error) {
	if o.Config == nil || o.Kube == nil || o.Auth == nil || o.Hub == nil {
		return nil, errors.New("server: missing dependency")
	}
	_, devAuth := o.Auth.(*DevAuth)
	if devAuth && !o.Config.Dev {
		return nil, errors.New("server: dev authenticator outside dev mode")
	}
	if o.Kube.Dev() != o.Config.Dev {
		return nil, errors.New("server: kube factory mode does not match the configured mode")
	}
	if o.Config.ExternalURL == nil {
		return nil, errors.New("server: external URL is required")
	}
	if !o.Config.Dev && (o.AuthHandler == nil || o.AuthMiddleware == nil) {
		return nil, errors.New("server: login handler and session middleware are required outside dev mode")
	}
	if o.Audit == nil && (!o.Config.Features.ReadOnly || o.Config.Features.SecretReveal || o.FeaturesFn != nil) {
		return nil, errors.New("server: write actions and Secret reveal need an audit log")
	}
	if o.Config.Features.AI && o.AI == nil {
		return nil, errors.New("server: the assistant feature is on but there is no assistant")
	}
	if o.AI != nil && o.Audit == nil {
		return nil, errors.New("server: the assistant needs an audit log")
	}
	if o.Config.Features.PortForward {
		if o.Audit == nil {
			return nil, errors.New("server: port forwarding needs an audit log")
		}
		// Outside dev mode a forward must end with the login that made it.
		if _, ok := o.Auth.(SessionBinder); !ok && !o.Config.Dev {
			return nil, errors.New("server: port forwarding needs an authenticator that binds sessions")
		}
		if _, ok := o.Auth.(SessionSharer); !ok && o.PortForwards != nil {
			return nil, errors.New("server: shared port forwards need an authenticator that shares sessions")
		}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Clusters == nil {
		o.Clusters = clusters.New(o.Kube, nil, clusters.Options{})
		o.Clusters.SetDebugDefaults(o.Config.Debug, o.Config.Dev)
	}
	s := &Server{
		cfg: o.Config, kube: o.Kube, clusters: o.Clusters, auth: o.Auth, audit: o.Audit, log: o.Logger, version: o.Version,
		ai:                   o.AI,
		aiKeys:               o.AIKeys,
		prefs:                o.Prefs,
		rightSizing:          o.RightSizing,
		rightSizingOn:        o.RightSizingOn,
		rightSizingClusterOn: o.RightSizingClusterOn,
		securityCheck:        o.SecurityCheck,
		securityCheckOn:      o.SecurityCheckOn,
		trafficOn:            o.TrafficOn,
		trafficSource:        o.TrafficSource,
		featuresFn:           o.FeaturesFn,
		debugFn:              o.DebugFn,
		clusterDebugFn:       o.ClusterDebugFn,
		timezoneFn:           o.TimezoneFn,
		sizing:               o.Sizing,
		collector:            &promcache.Collector{},
		accounts:             o.Accounts,
		protect:              protect.ForConfig(o.Config).WithMaybeHome(o.Clusters.MaybeHome),
		diag:                 diag.NewCache(diagTTL, 8, 512),
		overview:             diag.NewShared[*overview.Report](overviewTTL, 8, 512),
		pulses:               o.Pulses,
		pulsesAccess:         diag.NewShared[*pulsesAccess](pulsesAccessTTL, 16, 512),
		adminWarnings:        o.AdminWarnings,
		security:             o.Security,
		securityCluster:      o.SecurityCluster,
		securityAt:           o.SecurityAt,
		reads:                o.Reads,
		events:               o.Events,
		hosts:                allowedHosts(o.Config),
		csp:                  contentSecurityPolicy(o.Config),
		readyTTL:             5 * time.Second,
		apiTimeoutDur:        o.APITimeout,
		history:              o.History,
		historyNotes:         make(chan struct{}, maxHistoryNotes),
		staticFS:             o.Static,
		staticBuilt:          o.Built,
	}
	s.readyFunc = s.kube.Ready
	s.stopping, s.stop = context.WithCancel(context.Background())
	s.pfHosts = portForwardHostsFor(o.Config, o.Config.Features.PortForward || o.FeaturesFn != nil)
	// A nil *ai.Service must stay a nil interface.
	var assistant ws.Assistant
	if o.AI != nil {
		s.proposals = o.AI
		assistant = securityAssistant{s: s, ai: o.AI}
	}

	// Every check of a socket, whatever WSRecheck adds, requires the identity
	// of the upgrade: a change of the cluster's access table (a lowered role,
	// fewer namespaces) changes the key, and the socket must not keep acting
	// with the groups it had. A cluster that was removed, or that
	// the user's groups may no longer see, also ends the socket at the next check.
	checkSocket := func(base func(*http.Request) error) func(*http.Request) error {
		return func(r *http.Request) error {
			if base != nil {
				if err := base(r); err != nil {
					return err
				}
			}
			id, err := s.identifyScoped(r)
			if err != nil {
				return err
			}
			if want, _ := r.Context().Value(identityKey{}).(string); want != id.Key() {
				return errors.New("identity changed")
			}
			if _, err := s.clusters.FactoryFor(id); err != nil {
				return errors.New("cluster no longer available")
			}
			return nil
		}
	}
	recheck := checkSocket(o.WSRecheck)
	s.recheck = recheck
	wsh := &ws.Handler{
		Hub: o.Hub, Origin: o.Config.Origin(), MaxSubs: o.Config.MaxSubscriptions, LogHeadroom: ws.DefaultLogHeadroom,
		Identify: s.identifyScoped, Logger: o.Logger,
		Streams:        ws.ClusterStreams(s.clusters.FactoryFor),
		ExecEnabled:    o.Config.Features.Exec,
		DebugEnabled:   o.Config.Features.Debug,
		DebugConfig:    o.Config.Debug,
		ClusterDebugFn: s.clusterDebugFor,
		Dev:            o.Config.Dev,
		StepUp: func(r *http.Request) error {
			if _, ok := o.Auth.StepUp(r); !ok {
				return errors.New("step-up required")
			}
			return nil
		},
		Recheck:           recheck,
		RecheckInterval:   o.WSRecheckInterval,
		RecheckFresh:      o.WSRecheckFresh,
		MaxExec:           o.Config.MaxExecSessions,
		ExecIdleTimeout:   o.Config.ExecIdleTimeout,
		ExecIdleFn:        o.ExecIdleFn,
		ExecMaxLifetime:   o.Config.ExecMaxLifetime,
		MaxExecPerUser:    o.Config.TerminalSessions(),
		MaxExecPerUserFn:  o.TerminalMaxSessionsFn,
		TerminalFileMax:   o.Config.TerminalFileMax(),
		TerminalFileMaxFn: o.TerminalFileMaxBytesFn,
		AccessInterval:    o.Config.StreamRecheckInterval,
		Auditor:           o.Auditor,
		ClientIP:          s.clientIP,
		AI:                assistant,
		Refused: func(r *http.Request, upgrade bool, user string, what ws.AuditEvent) {
			if upgrade {
				s.noteSecurityReq(r, stats.SecWebSocket, "", user, s.clientIP(r))
				return
			}
			verb, _, _ := strings.Cut(what.Action, ".")
			s.noteSecurityTarget(r, stats.SecForbidden, strings.TrimPrefix(what.Outcome, "denied: "), user, s.clientIP(r),
				wanted{verb: verb, resource: what.Resource, ns: what.Namespace, name: what.Name, inCluster: true})
		},
	}

	if o.FeaturesFn != nil {
		wsh.ExecEnabledFn = func() bool { return s.features().Exec }
		wsh.DebugEnabledFn = func() bool { return s.features().Debug }
		wsh.AIEnabledFn = func() bool { return s.features().AI }
	}
	if o.DebugFn != nil {
		wsh.DebugConfigFn = o.DebugFn
	}

	if o.WSRecheckOpen != nil {
		wsh.RecheckOpen = checkSocket(o.WSRecheckOpen)
	}

	// Always: a k9w cluster admin is kept out of kube-system whether namespaces
	// are protected or not (protect.ScopedAdmin).
	wsh.Protect = s.wsProtect
	o.Hub.SetHidden(s.protect.Hidden)
	s.ws = wsh
	wsh.TermResolve = s.termResolve

	mux := http.NewServeMux()
	mux.Handle("/api/me", s.meAPI())
	mux.Handle("/api/manifest.webmanifest", getOnly(noStore(s.authed(s.handleManifest))))
	mux.Handle("/api/session", s.sessionAPI())
	mux.Handle("/api/clusters", getOnly(s.authed(s.handleClusters)))
	mux.Handle("/api/namespaces", s.api(s.handleNamespaces))
	mux.Handle("/api/diag", s.api(s.handleDiag))
	mux.Handle("/api/overview", s.api(s.handleOverview))
	mux.Handle("/api/pulses/history", s.api(s.handlePulsesHistory))
	mux.Handle("/api/cani", s.api(s.handleCanI))
	mux.Handle("/api/rightsizing", s.api(s.handleRightSizing))
	mux.Handle("/api/rightsizing/report", s.apiTimed(sizingTimeout, s.handleSizingReport))
	mux.Handle("/api/rightsizing/projection", s.apiPost(s.handleProjection))
	s.securityCheckRoutes(mux)
	mux.Handle("/api/traffic", s.apiTimed(trafficTimeout, s.handleTraffic))
	mux.Handle("/api/traffic/focus", s.apiTimed(trafficTimeout, s.handleTrafficFocus))
	mux.Handle("/api/traffic/edge", s.apiTimed(trafficTimeout, s.handleTrafficEdge))
	mux.Handle("/api/traffic/callers", s.apiTimed(trafficTimeout, s.handleTrafficCallers))
	mux.Handle("/api/resources", s.api(s.handleResources))
	mux.Handle("/api/object/{group}/{version}/{resource}/{ns}/{name}", s.objectRoutes())
	mux.Handle("/api/scale/{group}/{version}/{resource}/{ns}/{name}", postOnly(s.write(opScale)))
	mux.Handle("/api/restart/{group}/{version}/{resource}/{ns}/{name}", postOnly(s.write(opRestart)))
	s.actionRoutes(mux)
	s.historyRoutes(mux)
	s.helmRoutes(mux)
	s.portForwardRoutes(mux)
	mux.Handle("/api/terminal/{session}/{op}", http.HandlerFunc(s.handleTerminalFile))
	mux.Handle("/api/connect/{ns}/{pod}", postOnly(s.handleConnect()))
	mux.Handle("/api/describe/{group}/{version}/{resource}/{ns}/{name}", s.api(s.handleDescribe))
	mux.Handle("/api/xray/{group}/{version}/{resource}/{ns}", s.api(s.handleXRay))
	mux.Handle("/api/xray/{group}/{version}/{resource}/{ns}/{name}", s.api(s.handleXRay))
	s.aiRoutes(mux)
	s.aiKeyRoutes(mux)
	s.prefsRoutes(mux)
	if o.AuthHandler != nil {
		mux.Handle("/api/auth/", noStore(s.recheckOwnSockets(s.dropOnLogout(o.AuthHandler))))
	}
	if o.AdminHandler != nil {
		mux.Handle("/api/admin/", noStore(s.recheckAllSockets(o.AdminHandler)))
	}
	if o.Alertmanager != nil {
		mux.Handle("/alertmanager/", noStore(o.Alertmanager))
	}
	mux.Handle("/api/", http.HandlerFunc(apiNotFound))
	mux.Handle("/api", http.HandlerFunc(apiNotFound))
	mux.Handle("/healthz", getOnly(http.HandlerFunc(s.handleHealthz)))
	mux.Handle("/readyz", getOnly(http.HandlerFunc(s.handleReadyz)))
	mux.Handle("/ws", s.rememberIdentity(wsh))
	mux.Handle("/", getOnly(newStatic(o.Static, o.Built, o.Config.BasePath, s.primaryLabel)))

	var h http.Handler = mux
	h = s.checkCSRF(h)
	// Between the two: it sees the CSRF refusals and knows the session.
	h = s.watchRefusals(h)
	if o.AuthMiddleware != nil {
		h = o.AuthMiddleware(h)
	}
	// Outside the session middleware: a refused request is not user activity.
	h = s.checkSameOrigin(h)
	h = s.limitBody(h)
	// Proxied requests of a port forward stop here.
	h = s.routePortForward(h)
	// A restore pauses everything, port forwards included.
	h = pauseForRestore(o.PauseReason, h)
	h = s.checkHost(h)
	// Everything inside sees root-relative paths.
	h = mountBase(o.Config.BasePath, h)
	h = s.securityHeaders(h)
	h = s.logRequests(h)
	h = s.recoverPanics(h)
	s.handler = h
	// Last, so that a failed New leaves no goroutine behind.
	_, binderOK := o.Auth.(SessionBinder)
	_, sharerOK := o.Auth.(SessionSharer)
	if o.Config.Features.PortForward || (o.FeaturesFn != nil && o.Audit != nil && (o.Config.Dev || (binderOK && (o.PortForwards == nil || sharerOK)))) {
		s.pfShared = o.PortForwards != nil
		s.pf = portforward.New(portforward.Options{
			Base: o.Config.BasePath, Logger: o.Logger, OnStop: s.portForwardStopped,
			Shared: o.PortForwards, Resume: s.resumeForward,
		})
	}
	return s, nil
}

type identityKey struct{}

// rememberIdentity stores the upgrade's identity key in the request
// context, so every re-check of the socket can require the same identity later.
func (s *Server) rememberIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := s.identifyScoped(r)
		if errors.Is(err, errNoClusterAccess) || errors.Is(err, errUnknownCluster) || errors.Is(err, errConflictingCluster) || errors.Is(err, errClusterChecking) {
			if errors.Is(err, errNoClusterAccess) {
				s.noteSecurityReq(r, stats.SecWebSocket, "", s.securityUser(r), s.clientIP(r))
			}
			writeAuthError(w, err)
			return
		}
		if err == nil {
			r = r.WithContext(context.WithValue(r.Context(), identityKey{}, id.Key()))
		}
		next.ServeHTTP(w, r)
	})
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler { return s.handler }

// PauseForRestore ends the WebSocket streams and the port forwards running
// here: a restore took the lock (ADR 0016). The server keeps running and
// answers 503 meanwhile (Options.PauseReason).
func (s *Server) PauseForRestore() {
	s.ws.CloseAll()
	if s.pf != nil {
		s.pf.CutAll(portforward.ReasonRestore)
	}
}

// FeaturesChanged ends what is still open of the features that were switched
// off at runtime (Options.FeaturesFn): shells and port forwards. A restart used
// to do it. New ones are refused already.
func (s *Server) FeaturesChanged(old, now config.Features) {
	if old.Exec && !now.Exec {
		s.ws.CloseShells()
	}
	if old.Debug && !now.Debug {
		s.ws.CloseDebug(false)
	}
	if old.PortForward && !now.PortForward && s.pf != nil {
		s.pf.StopAll(portforward.ReasonDisabled)
	}
}

// DebugChanged closes open node debug sessions when node debug is switched off
// globally (kept for compatibility; per-cluster changes call ClusterDebugChanged).
func (s *Server) DebugChanged(old, now config.Debug) {
	if old.NodeEnabled && !now.NodeEnabled {
		s.ws.CloseDebug(true)
	}
}

// ClusterDebugChanged closes active debug sessions on cluster when its debug or
// node-debug switch is turned off at runtime.
func (s *Server) ClusterDebugChanged(cluster string, old, now clusters.DebugConfig) {
	if old.Enabled && !now.Enabled {
		s.ws.CloseClusterDebug(cluster, false)
		return
	}
	if old.NodeEnabled && !now.NodeEnabled {
		s.ws.CloseClusterDebug(cluster, true)
	}
}

// Close ends the port forwards, writing their audit lines.
func (s *Server) Close() {
	if s.pf != nil {
		s.pf.Close()
	}
}

// Shutdown stops hs, the WebSocket connections and the port forwards, and waits
// (until ctx ends) for running requests and shells, so that their audit lines
// are written.
func (s *Server) Shutdown(ctx context.Context, hs *http.Server) error {
	// First: a proxied download or WebSocket would hold hs.Shutdown open.
	s.Close()
	s.stop()
	wsErr := make(chan error, 1)
	go func() { wsErr <- s.ws.Shutdown(ctx) }()
	err := hs.Shutdown(ctx)
	return errors.Join(err, <-wsErr)
}

// HTTPServer returns an http.Server with timeouts on every connection.
// WebSocket handlers clear the read/write deadlines after the upgrade.
func (s *Server) HTTPServer(base context.Context) *http.Server {
	return &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
		BaseContext:       func(net.Listener) context.Context { return base },
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
}

// allowedHosts lists the Host header values the server answers to (besides
// /healthz and /readyz). This blocks DNS-rebinding pages from reading the
// API, which in dev mode carries the local kubeconfig credentials.
func allowedHosts(c *config.Config) map[string]bool {
	hosts := hostNames(c.ExternalURL)
	hosts[strings.ToLower(c.Listen)] = true
	return hosts
}

// hostNames lists the Host header values of u, with and without its default port.
func hostNames(u *url.URL) map[string]bool {
	hosts := map[string]bool{strings.ToLower(u.Host): true}
	h := strings.ToLower(u.Hostname())
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	switch {
	case u.Port() == "":
		def := "80"
		if u.Scheme == "https" {
			def = "443"
		}
		hosts[h+":"+def] = true
	case (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443"):
		hosts[h] = true
	}
	return hosts
}

func (s *Server) primaryLabel() string {
	if s.clusters == nil {
		return ""
	}
	l, err := s.clusters.LookOf(clusters.DefaultID)
	if err != nil {
		return ""
	}
	return l.Label
}

// handleManifest serves a per-cluster Web App Manifest for signed-in users so
// installing k9w as a PWA while viewing any authorized cluster names the app
// "k9w - <label>". Unauthenticated requests are refused and unknown or
// unauthorized remote clusters answer 404.
func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if !s.staticBuilt || s.staticFS == nil {
		writeError(w, http.StatusNotFound, "not_found", "manifest unavailable")
		return
	}
	r, _, ok := s.scopedFor(w, r, id, true)
	if !ok {
		return
	}
	label := s.primaryLabel()
	if sc := requestScope(r); sc.info.ID != "" && s.clusters != nil {
		if l, err := s.clusters.LookOf(sc.info.ID); err == nil && strings.TrimSpace(l.Label) != "" {
			label = l.Label
		}
	}
	raw, err := fs.ReadFile(s.staticFS, "site.webmanifest")
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "manifest unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	_, _ = w.Write(renderManifest(raw, s.cfg.BasePath, label, true))
}

func contentSecurityPolicy(c *config.Config) string {
	origin := c.Origin()
	wsOrigin := "ws" + strings.TrimPrefix(origin, "http")
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		"worker-src 'self'",
		"manifest-src 'self'",
		// xterm.js and CodeMirror inject <style> elements.
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data:",
		"font-src 'self'",
		"connect-src 'self' " + wsOrigin,
		"object-src 'none'",
		// index.html carries <base href="<base>/">; nothing else may be set.
		"base-uri " + origin + c.BasePath + "/",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

// PauseReason is the error code returned while the server cannot serve state.
type PauseReason string

const (
	RestoreInProgress PauseReason = "restore_in_progress"
	StateUnreadable   PauseReason = "state_unreadable"
)

// The liveness probe still answers so the pod is not restarted meanwhile.
func pauseForRestore(reason func() PauseReason, next http.Handler) http.Handler {
	if reason == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := reason(); code != "" && r.URL.Path != "/healthz" {
			w.Header().Set("Retry-After", "5")
			w.Header().Set("Cache-Control", "no-store")
			message := "a restore of k9w's state is in progress; try again in a minute"
			if code == StateUnreadable {
				message = "k9w cannot read its state right now. Try again shortly."
			}
			writeError(w, http.StatusServiceUnavailable, string(code), message)
			return
		}
		next.ServeHTTP(w, r)
	})
}
