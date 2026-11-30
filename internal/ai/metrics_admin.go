package ai

import (
	"context"
	"strings"
	"time"
)

// SetMetricsSecret stores the bearer token or basic password of the configured
// Prometheus, bound to the server it is entered for: a later change of the URL
// or of the authentication type deletes it (Store.putDoc).
func (a *Admin) SetMetricsSecret(ctx context.Context, secret string) error {
	secret, err := CleanKey(secret)
	if err != nil {
		return err
	}
	return a.write(ctx, func(st *state) error {
		pc := st.cfg.Prom()
		if pc == nil || pc.Auth.Type == PromAuthNone {
			return withDetail(ErrInvalidConfig, "no Prometheus with bearer or basic authentication is configured; save that first")
		}
		return storeErr(a.store.setPromSecret(ctx, secret, promFP(pc)))
	})
}

// DeleteMetricsSecret deletes the stored secret; one from the file applies
// again.
func (a *Admin) DeleteMetricsSecret(ctx context.Context) error {
	return a.write(ctx, func(*state) error {
		return storeErr(a.store.deleteEntry(ctx, entryPromSecret))
	})
}

// MetricsCheck is the Prometheus as the console shows it now, saved or not.
type MetricsCheck struct {
	URL                   string
	AuthType              string
	Username              string
	CAPEM                 string
	InsecureSkipTLSVerify bool
	Timeout               string
	// Secret is typed in the console and not saved yet; it wins over the
	// stored one.
	Secret string
}

// MetricsCheckResult is the answer of a Prometheus test.
type MetricsCheckResult struct {
	OK      bool
	Took    time.Duration
	Version string
	Error   string
}

func (q MetricsCheck) doc() *PrometheusDoc {
	return &PrometheusDoc{
		URL: q.URL, AuthType: q.AuthType, Username: q.Username, CAPEM: q.CAPEM,
		InsecureSkipTLSVerify: q.InsecureSkipTLSVerify, Timeout: q.Timeout,
	}
}

// MetricsUsesStored reports whether a check of q would send the stored secret:
// no secret typed, authentication needed, and the same server and type as the
// saved configuration. The caller then requires the step-up, as for any use of
// a stored secret.
func (a *Admin) MetricsUsesStored(q MetricsCheck) bool {
	if strings.TrimSpace(q.Secret) != "" || (q.AuthType != PromAuthBearer && q.AuthType != PromAuthBasic) {
		return false
	}
	a.mu.Lock()
	st := a.st
	a.mu.Unlock()
	pc := st.cfg.Prom()
	return pc != nil && st.promSecret.key != "" && promFP(pc) == promDocFP(q.doc())
}

// CheckMetrics asks the Prometheus of q for its build information (or a trivial
// query). The stored secret is only ever sent to the server it was entered
// for. A request that is wrong in itself is a *ModelsError with Invalid set; a
// server that answers badly is a result with the error text (never the secret).
func (a *Admin) CheckMetrics(ctx context.Context, q MetricsCheck) (MetricsCheckResult, error) {
	pc, err := q.doc().config()
	if err != nil {
		return MetricsCheckResult{}, &ModelsError{Invalid: true, Message: strings.TrimPrefix(err.Error(), "ai config: metrics.prometheus: ")}
	}
	secret := strings.TrimSpace(q.Secret)
	switch {
	case secret != "":
		if _, err := CleanKey(secret); err != nil {
			return MetricsCheckResult{}, &ModelsError{Invalid: true, Message: ErrInvalidKey.Error()}
		}
	case pc.Auth.Type != PromAuthNone:
		a.mu.Lock()
		st := a.st
		a.mu.Unlock()
		if cur := st.cfg.Prom(); cur != nil && promFP(cur) == promFP(pc) {
			secret = st.promSecret.key
		}
		if secret == "" {
			return MetricsCheckResult{Error: "no secret: type one, or set it first"}, nil
		}
	}
	cl, err := newPromClient(a.net, pc, secret, a.promHC)
	if err != nil {
		return MetricsCheckResult{}, &ModelsError{Invalid: true, Message: err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	start := time.Now()
	version, perr := cl.BuildInfo(ctx)
	if perr != nil {
		a.log.Info("ai metrics check failed", "kind", perr.Kind)
		return MetricsCheckResult{Error: perr.Msg}, nil
	}
	return MetricsCheckResult{OK: true, Took: time.Since(start), Version: version}, nil
}
