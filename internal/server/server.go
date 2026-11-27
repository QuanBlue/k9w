// Package server is the HTTP side of w9s: router, middleware, JSON API,
// static frontend.
package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/w9s/internal/config"
	"github.com/QuanBlue/w9s/internal/kube"
	"github.com/QuanBlue/w9s/internal/ws"
)

// Authenticator identifies the user behind a request.
type Authenticator interface {
	Identify(r *http.Request) (kube.Identity, error)
}

// DevAuth is the dev-mode authenticator: no login, every request is the
// kubeconfig user. Server refuses it outside dev mode.
type DevAuth struct{}

// Identify implements Authenticator.
func (DevAuth) Identify(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil }

// Options for New.
type Options struct {
	Config *config.Config
	Kube   *kube.Factory
	Auth   Authenticator
	Hub    *ws.Hub
	Static fs.FS
	Built  bool
	Logger *slog.Logger
}

// Server holds the HTTP handler and its dependencies.
type Server struct {
	cfg   *config.Config
	kube  *kube.Factory
	auth  Authenticator
	log   *slog.Logger
	csrf  string
	hosts map[string]bool
	csp   string

	readyMu   sync.Mutex
	readyAt   time.Time
	readyOK   bool
	readyTTL  time.Duration
	readyFunc func(context.Context) error

	handler http.Handler
}

// API request limits.
const (
	apiTimeout   = 30 * time.Second
	maxBodyBytes = 1 << 20
)

// New builds the server. It refuses configurations that would serve
// cluster data without dev mode or real authentication.
func New(o Options) (*Server, error) {
	if o.Config == nil || o.Kube == nil || o.Auth == nil || o.Hub == nil {
		return nil, errors.New("server: missing dependency")
	}
	if _, dev := o.Auth.(DevAuth); dev && !o.Config.Dev {
		return nil, errors.New("server: dev authenticator outside dev mode")
	}
	if !o.Config.Dev {
		return nil, config.ErrInClusterNeedsAuth
	}
	if o.Config.ExternalURL == nil {
		return nil, errors.New("server: external URL is required")
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		return nil, err
	}
	s := &Server{
		cfg: o.Config, kube: o.Kube, auth: o.Auth, log: o.Logger,
		csrf:     base64.RawURLEncoding.EncodeToString(tok),
		hosts:    allowedHosts(o.Config),
		csp:      contentSecurityPolicy(o.Config),
		readyTTL: 5 * time.Second,
	}
	s.readyFunc = func(ctx context.Context) error {
		c, err := s.kube.For(kube.DevIdentity())
		if err != nil {
			return err
		}
		return c.Ready(ctx)
	}

	wsh := &ws.Handler{
		Hub: o.Hub, Origin: o.Config.Origin(), MaxSubs: o.Config.MaxSubscriptions,
		Identify: o.Auth.Identify, Logger: o.Logger,
	}

	mux := http.NewServeMux()
	mux.Handle("/api/me", s.api(s.handleMe))
	mux.Handle("/api/namespaces", s.api(s.handleNamespaces))
	mux.Handle("/api/resources", s.api(s.handleResources))
	mux.Handle("/api/", http.HandlerFunc(apiNotFound))
	mux.Handle("/api", http.HandlerFunc(apiNotFound))
	mux.Handle("/healthz", getOnly(http.HandlerFunc(s.handleHealthz)))
	mux.Handle("/readyz", getOnly(http.HandlerFunc(s.handleReadyz)))
	mux.Handle("/ws", wsh)
	mux.Handle("/", getOnly(newStatic(o.Static, o.Built)))

	var h http.Handler = mux
	h = s.limitBody(h)
	h = s.checkHost(h)
	h = s.securityHeaders(h)
	h = s.logRequests(h)
	h = s.recoverPanics(h)
	s.handler = h
	return s, nil
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler { return s.handler }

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
	hosts := map[string]bool{strings.ToLower(c.Listen): true}
	u := c.ExternalURL
	hosts[strings.ToLower(u.Host)] = true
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

func contentSecurityPolicy(c *config.Config) string {
	origin := c.Origin()
	wsOrigin := "ws" + strings.TrimPrefix(origin, "http")
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		// xterm.js and CodeMirror inject <style> elements.
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data:",
		"font-src 'self'",
		"connect-src 'self' " + wsOrigin,
		"object-src 'none'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}
