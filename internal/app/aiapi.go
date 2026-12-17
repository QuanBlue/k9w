package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/store"
)

// aiAdminAPI serves /api/admin/ai: the assistant configuration, the shared
// API keys and the connectivity check (docs/api.md, AI section of the admin
// console). Keys go in and never come out: no answer, audit line or log line
// carries one.
type aiAdminAPI struct {
	admin *ai.Admin
	// assistant is the running assistant, nil when it is off: the stored
	// conversations are counted and deleted through it, never read.
	assistant *ai.Service
	svc       *auth.Service
	audit     audit.Auditor
	now       func() time.Time
	log       *slog.Logger
	// limit bounds the probes (models, check-draft, check) per administrator:
	// each makes k9w connect to an address the admin typed. Nil: no limit.
	limit *netLimiter
}

// aiProbeLimitPerMinute is how many probes one admin may start in a minute.
const aiProbeLimitPerMinute = 20

// mount adds the routes to the admin mux. Changes need the admin group,
// Origin, CSRF and a two-factor step-up. The probes (models, check-draft) need all of
// it but the step-up while the key is typed in the request; a probe that would
// use a stored key (check, or a typed-less providerId) needs the step-up too.
// Every probe is rate limited and audited as ai_probe.
func (s *aiAdminAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/ai", s.svc.AdminOnly(false, s.get))
	adm.Handle("PUT /api/admin/ai/config", s.svc.AdminOnlyBody(ai.MaxDocBytes, s.putConfig))
	adm.Handle("DELETE /api/admin/ai/config", s.svc.AdminOnly(true, s.resetConfig))
	adm.Handle("PUT /api/admin/ai/providers/{id}/key", s.svc.AdminOnly(true, s.setKey))
	adm.Handle("DELETE /api/admin/ai/providers/{id}/key", s.svc.AdminOnly(true, s.deleteKey))
	adm.Handle("POST /api/admin/ai/providers/{id}/check", s.svc.AdminOnly(true, s.check))
	adm.Handle("POST /api/admin/ai/models", s.svc.AdminAction(s.models))
	adm.Handle("POST /api/admin/ai/check-draft", s.svc.AdminAction(s.checkDraft))
	adm.Handle("PUT /api/admin/ai/metrics/secret", s.svc.AdminOnly(true, s.setMetricsSecret))
	adm.Handle("DELETE /api/admin/ai/metrics/secret", s.svc.AdminOnly(true, s.deleteMetricsSecret))
	adm.Handle("POST /api/admin/ai/metrics/check", s.svc.AdminActionBody(ai.MaxDocBytes, s.checkMetrics))
	adm.Handle("GET /api/admin/ai/conversations", s.svc.AdminOnly(false, s.conversations))
	adm.Handle("DELETE /api/admin/ai/conversations/{user}", s.svc.AdminOnly(true, s.deleteConversations))
}

// aiError maps the errors of internal/ai to the API's error codes. Messages
// come from internal/ai and never contain a key; anything else is logged
// and answered without detail.
func aiError(log *slog.Logger, err error) *auth.Error {
	e := func(status int, code string) *auth.Error {
		return &auth.Error{Status: status, Code: code, Message: err.Error()}
	}
	switch {
	case errors.Is(err, ai.ErrDisabled):
		return e(http.StatusConflict, "ai_disabled")
	case errors.Is(err, ai.ErrUnavailable):
		return e(http.StatusNotImplemented, "ai_unavailable")
	case errors.Is(err, ai.ErrInvalidConfig):
		return e(http.StatusBadRequest, "invalid_config")
	case errors.Is(err, ai.ErrUnknownProvider):
		return e(http.StatusNotFound, "unknown_provider")
	case errors.Is(err, ai.ErrInvalidKey):
		return e(http.StatusBadRequest, "invalid_key")
	case errors.Is(err, ai.ErrUserKeysDisabled):
		return e(http.StatusForbidden, "user_keys_disabled")
	case errors.Is(err, ai.ErrStoreConflict):
		return e(http.StatusConflict, "store_conflict")
	case errors.Is(err, ai.ErrFileField):
		return e(http.StatusConflict, "helm_managed")
	}
	log.Error("assistant settings store", "err", err)
	return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "cannot read or write the assistant settings"}
}

func (s *aiAdminAPI) record(r *http.Request, sess auth.Session, action audit.Action, name, detail string) {
	s.audit.Record(audit.Event{
		Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: action,
		Resource: "ai", Name: name, Outcome: audit.Success, Detail: detail,
	})
}

// recordCleared audits the keys deleted because the endpoint of their provider
// changed: one ai_key_delete per provider and scope, never a key.
func (s *aiAdminAPI) recordCleared(r *http.Request, sess auth.Session, clears []ai.KeyClear) {
	for _, c := range clears {
		if c.Metrics {
			s.record(r, sess, audit.AIKeyDelete, "prometheus", "scope=metrics reason=endpoint_changed")
			continue
		}
		if c.Shared {
			s.record(r, sess, audit.AIKeyDelete, c.Provider, "scope=shared reason=endpoint_changed")
		}
		if c.Users > 0 {
			s.record(r, sess, audit.AIKeyDelete, c.Provider, "scope=user keys="+strconv.Itoa(c.Users)+" reason=endpoint_changed")
		}
	}
}

// probe applies the rate limit and the step-up rule to a request that makes k9w
// connect to a provider, and returns the function that audits it.
// storedKey says the request uses a key that is stored; then the step-up is
// required, as for any use of a stored secret.
func (s *aiAdminAPI) probe(r *http.Request, sess auth.Session, kind string, storedKey bool, host, port string) (done func(failed bool), err error) {
	if storedKey {
		if err := s.svc.CheckAdminStepUp(sess); err != nil {
			return nil, err
		}
	}
	if s.limit != nil {
		if wait, ok := s.limit.allow(sess.Username, s.now()); !ok {
			secs := int((wait + time.Second - 1) / time.Second)
			return nil, &auth.Error{
				Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
				Message: "too many connection attempts to model providers (" + strconv.Itoa(aiProbeLimitPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(secs) + " s",
			}
		}
	}
	detail := "kind=" + kind
	if port != "" {
		detail += " port=" + port
	}
	return func(failed bool) {
		o := audit.Success
		if failed {
			o = audit.Failure
		}
		s.audit.Record(audit.Event{
			Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.AIProbe,
			Resource: "ai", Name: host, Outcome: o, Detail: detail,
		})
	}, nil
}

func (s *aiAdminAPI) view(w http.ResponseWriter, r *http.Request) {
	writeSettingsJSON(w, http.StatusOK, s.admin.View(r.Context()))
}

func (s *aiAdminAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	s.view(w, r)
	return nil
}

func (s *aiAdminAPI) putConfig(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return &auth.Error{Status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: fmt.Sprintf("the configuration must be at most %d bytes", ai.MaxDocBytes)}
		}
		return settingsErr(http.StatusBadRequest, "bad_request", "cannot read the request body")
	}
	d, err := ai.DecodeDoc(b)
	if err != nil {
		return aiError(s.log, err)
	}
	c, clears, err := s.admin.PutConfig(r.Context(), d)
	if err != nil {
		return aiError(s.log, err)
	}
	s.record(r, sess, audit.AIConfigChange, "", ai.ConfigSummary(c))
	s.recordCleared(r, sess, clears)
	s.view(w, r)
	return nil
}

func (s *aiAdminAPI) resetConfig(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	resetKeys := r.URL.Query().Get("resetKeys") == "true"
	clears, err := s.admin.ResetConfigWithKeys(r.Context(), resetKeys)
	if err != nil {
		return aiError(s.log, err)
	}
	detail := ""
	if resetKeys {
		detail = "resetKeys=true"
	}
	s.record(r, sess, audit.AIConfigReset, "", detail)
	s.recordCleared(r, sess, clears)
	s.view(w, r)
	return nil
}

// keyRequest is the body of a key PUT.
type keyRequest struct {
	Key string `json:"key"`
}

// decodeKey reads {"key":"..."}. Its errors never quote the body.
func decodeKey(r io.Reader) (string, error) {
	var req keyRequest
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return "", ai.ErrInvalidKey
	}
	return req.Key, nil
}

func (s *aiAdminAPI) setKey(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	key, err := decodeKey(r.Body)
	if err == nil {
		err = s.admin.SetSharedKey(r.Context(), r.PathValue("id"), key)
	}
	if err != nil {
		return aiError(s.log, err)
	}
	s.record(r, sess, audit.AIKeySet, r.PathValue("id"), "scope=shared")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *aiAdminAPI) deleteKey(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := s.admin.DeleteSharedKey(r.Context(), r.PathValue("id")); err != nil {
		return aiError(s.log, err)
	}
	s.record(r, sess, audit.AIKeyDelete, r.PathValue("id"), "scope=shared")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *aiAdminAPI) setMetricsSecret(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var req struct {
		Secret string `json:"secret"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return aiError(s.log, ai.ErrInvalidKey)
	}
	if err := s.admin.SetMetricsSecret(r.Context(), req.Secret); err != nil {
		return aiError(s.log, err)
	}
	s.record(r, sess, audit.AIKeySet, "prometheus", "scope=metrics")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *aiAdminAPI) deleteMetricsSecret(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := s.admin.DeleteMetricsSecret(r.Context()); err != nil {
		return aiError(s.log, err)
	}
	s.record(r, sess, audit.AIKeyDelete, "prometheus", "scope=metrics")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// checkMetrics tests a Prometheus that may not be saved yet: build info, or a
// trivial query. Same rules as the model probes: CSRF, rate limit, audit; the
// step-up when the stored secret would be sent; a typed secret is never echoed.
func (s *aiAdminAPI) checkMetrics(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var req struct {
		URL                   string `json:"url"`
		AuthType              string `json:"authType"`
		Username              string `json:"username"`
		CAPEM                 string `json:"caPEM"`
		InsecureSkipTLSVerify bool   `json:"insecureSkipTLSVerify"`
		Timeout               string `json:"timeout"`
		Secret                string `json:"secret"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return settingsErr(http.StatusBadRequest, "bad_request", `body must be {"url","authType","username","caPEM","insecureSkipTLSVerify","timeout","secret"?}`)
	}
	q := ai.MetricsCheck{
		URL: req.URL, AuthType: req.AuthType, Username: req.Username, CAPEM: req.CAPEM,
		InsecureSkipTLSVerify: req.InsecureSkipTLSVerify, Timeout: req.Timeout, Secret: req.Secret,
	}
	host, port := ai.ProbeTarget("", req.URL)
	done, err := s.probe(r, sess, "metrics", s.admin.MetricsUsesStored(q), host, port)
	if err != nil {
		return err
	}
	res, err := s.admin.CheckMetrics(r.Context(), q)
	done(err != nil || !res.OK)
	if err != nil {
		var me *ai.ModelsError
		errors.As(err, &me)
		return settingsErr(http.StatusBadRequest, "bad_request", me.Message)
	}
	if res.OK {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": true, "ms": res.Took.Milliseconds(), "version": res.Version})
	} else {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": false, "error": res.Error})
	}
	return nil
}

func (s *aiAdminAPI) check(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var req struct {
		Model string `json:"model"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() || req.Model == "" {
		return settingsErr(http.StatusBadRequest, "bad_request", `body must be {"model":"<model id>"}`)
	}
	host, port := s.admin.ProviderTarget(r.PathValue("id"))
	// The check uses the stored key; the route already required the step-up.
	done, err := s.probe(r, sess, "check", false, host, port)
	if err != nil {
		return err
	}
	res, err := s.admin.Check(r.Context(), r.PathValue("id"), req.Model)
	if err != nil {
		done(true)
		return aiError(s.log, err)
	}
	done(!res.OK)
	if res.OK {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": true, "ms": res.Took.Milliseconds()})
	} else {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": false, "error": res.Error})
	}
	return nil
}

// models lists the models of a provider that may not be saved yet. It changes
// nothing stored, so like check it needs the CSRF token but no step-up (the
// console calls it while the person types the base URL). The key comes from
// the body or from the provider's stored shared key and is never echoed.
func (s *aiAdminAPI) models(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var req struct {
		Type          string `json:"type"`
		BaseURL       string `json:"baseURL"`
		AllowInsecure bool   `json:"allowInsecure"`
		APIKey        string `json:"apiKey"`
		ProviderID    string `json:"providerId"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return settingsErr(http.StatusBadRequest, "bad_request", `body must be {"type","baseURL","allowInsecure","apiKey"?,"providerId"?}`)
	}
	host, port := ai.ProbeTarget(req.Type, req.BaseURL)
	done, err := s.probe(r, sess, "models", req.APIKey == "" && req.ProviderID != "", host, port)
	if err != nil {
		return err
	}
	list, err := s.admin.ListModels(r.Context(), ai.ModelsQuery{
		Type: req.Type, BaseURL: req.BaseURL, AllowInsecure: req.AllowInsecure, APIKey: req.APIKey, ProviderID: req.ProviderID,
	})
	done(err != nil)
	if err != nil {
		var me *ai.ModelsError
		errors.As(err, &me)
		if me.Invalid {
			return settingsErr(http.StatusBadRequest, "bad_request", me.Message)
		}
		return settingsErr(http.StatusBadGateway, "models_failed", me.Message)
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"models": list})
	return nil
}

// checkDraft runs the connectivity check on one model of a provider that may
// not be saved yet (the console's "check & add"). Same guard and key rules as
// models; the key comes from the body or from the stored shared key of the
// provider, and is never echoed or logged.
func (s *aiAdminAPI) checkDraft(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var req struct {
		Type          string `json:"type"`
		BaseURL       string `json:"baseURL"`
		AllowInsecure bool   `json:"allowInsecure"`
		APIKey        string `json:"apiKey"`
		ProviderID    string `json:"providerId"`
		Model         string `json:"model"`
		Effort        string `json:"effort"`
		MaxTokens     int    `json:"maxTokens"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		return settingsErr(http.StatusBadRequest, "bad_request", `body must be {"type","baseURL","allowInsecure","apiKey"?,"providerId"?,"model","effort"?,"maxTokens"?}`)
	}
	host, port := ai.ProbeTarget(req.Type, req.BaseURL)
	done, err := s.probe(r, sess, "check_draft", req.APIKey == "" && req.ProviderID != "", host, port)
	if err != nil {
		return err
	}
	res, err := s.admin.CheckDraft(r.Context(), ai.DraftCheck{
		ModelsQuery: ai.ModelsQuery{Type: req.Type, BaseURL: req.BaseURL, AllowInsecure: req.AllowInsecure, APIKey: req.APIKey, ProviderID: req.ProviderID},
		Model:       req.Model, Effort: req.Effort, MaxTokens: req.MaxTokens,
	})
	done(err != nil || !res.OK)
	if err != nil {
		var me *ai.ModelsError
		errors.As(err, &me)
		return settingsErr(http.StatusBadRequest, "bad_request", me.Message)
	}
	if res.OK {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": true, "latencyMs": res.Took.Milliseconds()})
	} else {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": false, "error": res.Error})
	}
	return nil
}

// aiUsers is the user store as the authentication service sees it: deleting
// an account also deletes its personal API keys, and a new account starts
// without any (keys left behind under its name by an account deleted with
// the CLI are removed).
type aiUsers struct {
	store.Users
	admin func() *ai.Admin
	// ended deletes the stored conversations of an account.
	ended func(ctx context.Context, name string)
	// clusters drops the rows of a deleted account from the access tables; nil: none.
	clusters *clusters.Registry
	// prefs holds the UI preferences of the accounts; nil: none.
	prefs *prefs.Store
	// unpair removes any Telegram pairing of a deleted/recreated account; nil: none.
	unpair func(ctx context.Context, name string)
	log    *slog.Logger
}

func (u aiUsers) dropKeys(ctx context.Context, name string) {
	a := u.admin()
	if a == nil {
		return
	}
	if err := a.DeleteUser(ctx, name); err != nil {
		u.log.Error("assistant: cannot delete the API keys of an account", "user", name, "err", err)
	}
}

// Create implements store.Users.
func (u aiUsers) Create(ctx context.Context, user store.User) error {
	if err := u.Users.Create(ctx, user); err != nil {
		return err
	}
	u.dropKeys(ctx, user.Username)
	// A new account does not inherit the preferences or Telegram pairing of a deleted one.
	dropPrefs(ctx, u.prefs, user.Username, u.log)
	if u.unpair != nil {
		u.unpair(ctx, user.Username)
	}
	return nil
}

// Delete implements store.Users.
func (u aiUsers) Delete(ctx context.Context, name string) error {
	if err := u.Users.Delete(ctx, name); err != nil {
		return err
	}
	// The account is gone: what follows ends even if the admin's request
	// is cancelled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	u.dropKeys(ctx, name)
	dropPrefs(ctx, u.prefs, name, u.log)
	if u.ended != nil {
		u.ended(ctx, name)
	}
	if u.unpair != nil {
		u.unpair(ctx, name)
	}
	// An account created later under the same name must not inherit the rows of
	// the access tables that named this one.
	if u.clusters != nil {
		if err := u.clusters.DropUser(ctx, name); err != nil {
			u.log.Error("clusters: cannot remove an account from the access tables", "user", name, "err", err)
		}
	}
	return nil
}

// newAIAdmin builds the assistant settings for a mode with accounts: the
// store (ai.json next to the users file, or Secret k9w-ai) and what it holds.
// A store that is missing or unreadable does not stop the start: the
// assistant then runs from its file configuration and the admin console
// says why it cannot save.
func (a *App) newAIAdmin(ctx context.Context, cfg *config.Config, d Deps, groups func() []string, file *ai.Config, log *slog.Logger, now func() time.Time, anp *netguard.Policy) (*ai.Admin, error) {
	o := ai.AdminOptions{Service: a.ai, File: file, FilePath: cfg.AIConfig, Groups: groups, Logger: log, Now: now, Net: anp}
	b, problem := aiBackend(cfg, d)
	b = d.guard.wrap(b)
	if b != nil {
		lctx, cancel := context.WithTimeout(ctx, startupTimeout)
		_, err := b.Load(lctx)
		cancel()
		switch {
		case errors.Is(err, store.ErrNotFound):
			b, problem = nil, "Secret "+store.AISecretName+" does not exist; the Helm chart creates it"
		case err != nil && cfg.Shared():
			// No replica serves other assistant settings than the rest.
			return nil, fmt.Errorf("reading the assistant store: %w", err)
		case err != nil:
			b, problem = nil, "the assistant store cannot be read: "+err.Error()
		}
	}
	if b != nil {
		st, err := ai.NewStore(b, a.keys.AI, log)
		if err != nil {
			problem = err.Error()
		} else {
			o.Store = st
		}
	}
	if o.Store == nil {
		o.StoreProblem = problem
		log.Warn("assistant settings cannot be saved on the web", "reason", problem)
	}
	adm := ai.NewAdmin(ctx, o)
	// Keys of accounts that no longer exist (deleted with the CLI).
	if users, err := a.users.List(ctx); err == nil {
		exists := map[string]bool{}
		for _, u := range users {
			exists[u.Username] = true
		}
		for _, name := range adm.KeyOwners() {
			if !exists[name] {
				if err := adm.DeleteUser(ctx, name); err != nil {
					log.Warn("assistant: cannot delete the API keys of a deleted account", "user", name, "err", err)
				}
			}
		}
	}
	return adm, nil
}

// aiBackend is the assistant store of the mode, or why there is none.
// aiUsageBackend is where the assistant counts its usage: the central Secret in
// a cluster, ai-usage.json in local mode, else nil, which counts in memory.
func aiUsageBackend(cfg *config.Config, d Deps, central store.Backend) (store.Backend, string) {
	switch {
	case central != nil:
		return central, ai.UsageSecret
	case d.AIUsageBackend != nil:
		return d.AIUsageBackend, ai.UsageSecret
	case d.UsersBackend == nil && cfg.Mode == config.ModeLocal:
		if p := store.DefaultAIUsageFile(cfg.UsersFile); p != cfg.UsersFile && isDir(filepath.Dir(p)) {
			return store.NewFileBackend(p), ai.UsageFile
		}
	}
	return nil, ai.UsageMemory
}

func aiBackend(cfg *config.Config, d Deps) (store.Backend, string) {
	switch {
	case d.AIBackend != nil:
		return d.AIBackend, ""
	case d.UsersBackend != nil:
		// Tests that give their own user store get an in-memory one.
		return store.NewMemoryBackend(), ""
	case cfg.Mode == config.ModeLocal:
		p := store.DefaultAIFile(cfg.UsersFile)
		if p == cfg.UsersFile {
			return nil, "the users file is named ai.json; rename it to keep the assistant settings apart"
		}
		return store.NewFileBackend(p), ""
	case cfg.Mode == config.ModeInCluster:
		b, err := inClusterAIBackend("")
		if err != nil {
			return nil, "the in-cluster store is not available: " + err.Error()
		}
		return b, ""
	}
	return nil, "dev mode has no assistant settings store"
}

// storeConversations gives the assistant the store of its conversations: the
// Secrets k9w-conv-* in a cluster, the conversations directory next to the
// users file in local mode (ADR 0014). It needs the keys, so it runs after
// the authentication is built.
func (a *App) storeConversations(cfg *config.Config, d Deps, central []store.Backend, log *slog.Logger, now func() time.Time) error {
	shards, kind := central, ai.ConvSecret
	switch {
	case shards != nil:
	case d.ConvBackends != nil:
		shards = d.ConvBackends
	case d.UsersBackend != nil:
		// Tests that give their own user store get in-memory ones.
		shards = make([]store.Backend, store.ConvShards)
		for i := range shards {
			shards[i] = store.NewMemoryBackend()
		}
	case cfg.Mode == config.ModeLocal && cfg.UsersFile != "":
		b, err := store.ConvFileBackends(store.DefaultConvDir(cfg.UsersFile))
		if err != nil {
			return fmt.Errorf("assistant conversations: %w", err)
		}
		shards, kind = b, ai.ConvFile
	default:
		return nil
	}
	cs, err := ai.NewConvStore(d.guard.wrapAll(shards), a.keys.Conv, kind, log, now)
	if err != nil {
		return fmt.Errorf("assistant conversations: %w", err)
	}
	a.ai.SetConversations(cs)
	return nil
}

// deleteConversations is what the authentication calls when an account is
// deleted, disabled, has its second factors reset or signs out everywhere. It
// deletes through the assistant when it is on; when it is off, or that fails,
// from the shards alone (no key is needed to delete), like `k9w user`. It
// runs to the end even if the request that caused it is cancelled. A deletion
// that fails is tried again in the background, with a growing wait, until it
// succeeds or the 7 days of the retention have passed (convretry.go).
func (a *App) deleteConversations(log *slog.Logger, now func() time.Time) func(context.Context, string) {
	// at is when the account ended: a retry deletes only what was there then,
	// never what the person, or a new account of that name, started since.
	try := func(ctx context.Context, name string, at time.Time) error {
		if a.ai != nil {
			err := a.ai.DeleteUserBefore(ctx, name, at)
			if err == nil {
				return nil
			}
			log.Warn("assistant: cannot delete the conversations of an account; trying without the assistant", "user", name, "err", err)
		}
		if a.convShards == nil {
			return nil
		}
		shards, err := a.convShards()
		if err == nil && shards != nil {
			_, err = ai.DeleteStoredOwnerBefore(ctx, shards, name, at)
		}
		if a.ai == nil && errors.Is(err, store.ErrNotFound) {
			// The assistant is off and the Secrets were never created.
			return nil
		}
		return err
	}
	return func(ctx context.Context, name string) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		at := now()
		// The first try deletes all of them (a zero time); its retries what
		// was there at that time.
		if err := try(ctx, name, time.Time{}); err != nil {
			log.Error("assistant: cannot delete the conversations of an account; trying again later", "user", name, "err", err)
			a.convRetry.start(name, at, log, func(ctx context.Context, at time.Time) error { return try(ctx, name, at) })
		}
	}
}

// conversationShards finds the shards of the stored conversations for a
// deletion: the ones in use, else the conversation Secrets (in a cluster) or
// the conversations directory (local mode, when it exists); nil when there
// are none.
func conversationShards(cfg *config.Config, d Deps, central []store.Backend) ([]store.Backend, error) {
	switch {
	case central != nil:
		return central, nil
	case d.ConvBackends != nil:
		return d.ConvBackends, nil
	case d.UsersBackend != nil:
		return nil, nil // tests with their own user store
	case cfg.Mode == config.ModeLocal:
		if cfg.UsersFile == "" {
			return nil, nil
		}
		dir := store.DefaultConvDir(cfg.UsersFile)
		if _, err := os.Stat(dir); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		return store.ConvFileBackends(dir)
	case cfg.Mode == config.ModeInCluster:
		return inClusterConvBackends("")
	}
	return nil, nil
}

// conversations answers how many conversations each account has stored and
// their size. An administrator never gets what a conversation says (ADR 0014).
func (s *aiAdminAPI) conversations(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	out := map[string]any{"store": "off", "users": []ai.ConvUsage{}}
	if s.assistant != nil {
		out["store"] = s.assistant.ConversationStore()
		rows, err := s.assistant.ConversationUsage(r.Context())
		if err != nil {
			s.log.Error("assistant conversations", "err", err)
			return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the stored conversations cannot be read"}
		}
		if rows != nil {
			out["users"] = rows
		}
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

// deleteConversations deletes every stored conversation of an account.
func (s *aiAdminAPI) deleteConversations(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	user := r.PathValue("user")
	if store.ValidateUsername(user) != nil {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "invalid username"}
	}
	if s.assistant == nil {
		return &auth.Error{Status: http.StatusConflict, Code: "ai_disabled", Message: "the assistant is off"}
	}
	if err := s.assistant.DeleteUser(r.Context(), user); err != nil {
		s.log.Error("assistant conversations", "err", err)
		return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the stored conversations cannot be deleted"}
	}
	s.audit.Record(audit.Event{
		Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.AIConvDelete,
		Resource: "ai", Name: user, Outcome: audit.Success,
	})
	w.WriteHeader(http.StatusNoContent)
	return nil
}
