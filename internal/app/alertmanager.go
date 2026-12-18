package app

// The receiver for alerts from Prometheus and vmalert (internal/alerts/amingest,
// docs/decisions/0029-alertmanager.md): where its tokens and external alerts
// are kept, its own listener, and the admin routes of its tokens.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

// alertmanagerFile is the file of the tokens and alerts in the data directory.
const alertmanagerFile = "alertmanager.json"

// newIngest builds the receiver's service. It is built whether the listener
// is on or not, so that tokens can be made before it is; it reads nothing
// until used. In a cluster the state is in the Secret k9w-alertmanager, which
// every replica writes; else in the data directory, or in memory without one.
// A Secret that cannot be read does not stop k9w: the state then stays in memory.
func newIngest(ctx context.Context, cfg *config.Config, d Deps, dataDir string, now func() time.Time, log *slog.Logger) *amingest.Service {
	o := amingest.Options{Now: now, Logger: log, Listen: cfg.AlertsListen}
	var open func() store.Backend
	switch {
	case d.AlertmanagerBackend != nil:
		open = func() store.Backend { return d.guard.wrap(d.AlertmanagerBackend) }
	case cfg.Mode == config.ModeInCluster && d.UsersBackend == nil:
		open = func() store.Backend {
			b, err := inClusterSecretBackend("", store.AlertmanagerSecretName)
			if err == nil {
				lctx, cancel := context.WithTimeout(ctx, startupTimeout)
				_, err = b.Load(lctx)
				cancel()
			}
			if err != nil {
				log.Warn("alerts receiver: cannot read the Secret (the Helm chart creates it); tokens and alerts are kept in memory", "secret", store.AlertmanagerSecretName, "err", err)
				return store.NewMemoryBackend()
			}
			return d.guard.wrap(b)
		}
	case cfg.Mode != config.ModeInCluster && !cfg.Dev && dataDir != "":
		open = func() store.Backend {
			return d.guard.wrap(store.NewFileBackend(filepath.Join(dataDir, alertmanagerFile)))
		}
	}
	if open != nil {
		o.Backend = &lazyBackend{open: open}
	}
	return amingest.New(o)
}

// startIngest writes the receiver's state in the background and, with
// --alerts-listen, serves the receiver on its own listener. Without the flag
// nothing runs: no alert can arrive.
func (a *App) startIngest(ctx context.Context) {
	if a.ingest == nil || a.stopIngest != nil || a.ingestListen == "" {
		return
	}
	ictx, cancel := context.WithCancel(ctx)
	a.ingest.Start(ictx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.ingest.Serve(ictx, a.ingestListen)
	}()
	a.stopIngest = func() {
		cancel()
		<-done
		a.ingest.Close()
	}
}

// alertmanagerAPI serves the tokens and the status of the alerts receiver:
//
//	GET    /api/admin/clusters/{id}/alerts/receiver            status
//	GET    /api/admin/clusters/{id}/alerts/tokens              the tokens
//	POST   /api/admin/clusters/{id}/alerts/tokens              {"kind","name"} or {"rotate":"<tokenId>"}
//	DELETE /api/admin/clusters/{id}/alerts/tokens/{tokenId}    revoke
//
// All are super-admin only; the writes need the CSRF token and the two-factor
// step-up, like the metrics source. A secret is in the answer of the POST only.
type alertmanagerAPI struct {
	svc     *amingest.Service
	reg     *clusters.Registry
	auth    *auth.Service
	audit   audit.Auditor
	now     func() time.Time
	log     *slog.Logger
	enabled bool
}

func (s *alertmanagerAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/clusters/{id}/alerts/receiver", s.auth.AdminOnly(false, s.status))
	adm.Handle("GET /api/admin/clusters/{id}/alerts/tokens", s.auth.AdminOnly(false, s.list))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/tokens", s.auth.AdminOnly(true, s.create))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/tokens/{tokenId}", s.auth.AdminOnly(true, s.revoke))
}

var errTokensUnavailable = settingsErr(http.StatusServiceUnavailable, "unavailable", "cannot read or write the alerts receiver's tokens")

// target checks that {id} is the primary cluster or a known remote one.
func (s *alertmanagerAPI) target(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if _, err := s.reg.FactoryByID(id); err != nil {
		return id, &auth.Error{Status: http.StatusNotFound, Code: "unknown_cluster", Message: "unknown cluster"}
	}
	return id, nil
}

func (s *alertmanagerAPI) record(r *http.Request, sess auth.Session, cluster string, outcome audit.Outcome, detail string) {
	s.audit.Record(audit.Event{
		Time: s.now(), User: sess.Username, SourceIP: s.auth.ClientIP(r), Action: audit.AlertmanagerToken,
		Resource: "alerts", Name: auditName(cluster), Outcome: outcome, Detail: "cluster=" + cluster + " " + detail,
	})
}

func (s *alertmanagerAPI) status(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	st, err := s.svc.Status(r.Context(), id, s.enabled)
	if err != nil {
		s.log.Error("alerts receiver status", "err", err)
		return errTokensUnavailable
	}
	writeSettingsJSON(w, http.StatusOK, st)
	return nil
}

func (s *alertmanagerAPI) list(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	toks, err := s.svc.Tokens(r.Context(), id)
	if err != nil {
		s.log.Error("alerts receiver tokens", "err", err)
		return errTokensUnavailable
	}
	if toks == nil {
		toks = []amingest.TokenView{}
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"cluster": id, "tokens": toks, "max": amingest.MaxTokens})
	return nil
}

func (s *alertmanagerAPI) create(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	var in struct {
		Kind   string `json:"kind"`
		Name   string `json:"name"`
		Rotate string `json:"rotate"`
	}
	if !decodeAlertBody(r, &in) {
		return settingsErr(http.StatusBadRequest, "invalid_body", `the request must be {"kind": "ingest|read|silence", "name": "..."} or {"rotate": "<tokenId>"}`)
	}
	var tok amingest.TokenView
	var secret, op string
	if in.Rotate != "" {
		op = "rotate"
		tok, secret, err = s.svc.RotateToken(r.Context(), id, in.Rotate, sess.Username)
	} else {
		op = "create"
		tok, secret, err = s.svc.CreateToken(r.Context(), id, in.Kind, in.Name, sess.Username)
	}
	if err != nil {
		s.record(r, sess, id, audit.Failure, op+" reason="+tokenErrCode(err))
		return s.tokenError(err)
	}
	s.record(r, sess, id, audit.Success, op+" id="+tok.ID+" kind="+tok.Kind+" name="+tok.Name)
	writeSettingsJSON(w, http.StatusOK, map[string]any{"cluster": id, "token": tok, "secret": secret})
	return nil
}

func (s *alertmanagerAPI) revoke(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	tid := r.PathValue("tokenId")
	if err := s.svc.RevokeToken(r.Context(), id, tid); err != nil {
		s.record(r, sess, id, audit.Failure, "revoke id="+tid+" reason="+tokenErrCode(err))
		return s.tokenError(err)
	}
	s.record(r, sess, id, audit.Success, "revoke id="+tid)
	toks, _ := s.svc.Tokens(r.Context(), id)
	if toks == nil {
		toks = []amingest.TokenView{}
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"cluster": id, "tokens": toks, "max": amingest.MaxTokens})
	return nil
}

func tokenErrCode(err error) string {
	switch {
	case errors.Is(err, amingest.ErrTokenLimit):
		return "token_limit"
	case errors.Is(err, amingest.ErrTokenKind):
		return "invalid_kind"
	case errors.Is(err, amingest.ErrTokenName):
		return "invalid_name"
	case errors.Is(err, amingest.ErrTokenUnknown):
		return "unknown_token"
	}
	return "unavailable"
}

func (s *alertmanagerAPI) tokenError(err error) error {
	switch {
	case errors.Is(err, amingest.ErrTokenLimit):
		return settingsErr(http.StatusConflict, "token_limit", "a cluster has at most 10 tokens: revoke one first")
	case errors.Is(err, amingest.ErrTokenKind):
		return settingsErr(http.StatusBadRequest, "invalid_kind", "the kind must be ingest, read or silence")
	case errors.Is(err, amingest.ErrTokenName):
		return settingsErr(http.StatusBadRequest, "invalid_name", "the name must be 1 to 64 characters without control characters")
	case errors.Is(err, amingest.ErrTokenUnknown):
		return settingsErr(http.StatusNotFound, "unknown_token", "no such token")
	}
	s.log.Error("alerts receiver tokens", "err", err)
	return errTokensUnavailable
}

// amStateBackend is the store of the alerts engine state (silences, the
// notification log, the per-cluster configuration and the history): the
// receiver's store when it keeps its data. Without one, or when its Secret
// could not be read and it fell back to memory, it is nil and the state stays
// in the alerts store, so that nothing is moved into memory and lost.
func (a *App) amStateBackend() store.Backend {
	if a.ingest == nil {
		return nil
	}
	lb, ok := a.ingest.Backend().(*lazyBackend)
	if !ok {
		return nil
	}
	if _, mem := lb.backend().(*store.MemoryBackend); mem {
		return nil
	}
	return lb
}
