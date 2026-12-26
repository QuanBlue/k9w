package clusters

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// AccessCheckStatus values for one namespace-scoped (namespace, role) pair.
const (
	AccessCheckOK                      = "ok"
	AccessCheckImpersonationNotAllowed = "impersonation_not_allowed"
	AccessCheckNoBinding               = "no_binding"
	AccessCheckUnknown                 = "unknown"
)

// Bounds and cache TTL for CheckAccess (vars so tests can shorten them).
var (
	AccessCheckItemTimeout  = 5 * time.Second
	AccessCheckTotalTimeout = 15 * time.Second
	AccessCheckConcurrency  = 8
	AccessCheckCacheTTL     = 2 * time.Minute
)

// AccessCheckItem is the live impersonation + RBAC check result for one
// (namespace, role) pair in a cluster's access table.
type AccessCheckItem struct {
	Namespace string `json:"namespace"`
	Role      string `json:"role"`
	Group     string `json:"group"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
}

// AccessCheckResult is the response of GET /api/admin/clusters/{id}/access/check.
type AccessCheckResult struct {
	Cluster   string            `json:"cluster"`
	Mode      string            `json:"mode,omitempty"`
	CheckedAt time.Time         `json:"checkedAt"`
	Cached    bool              `json:"cached,omitempty"`
	Items     []AccessCheckItem `json:"items"`
}

type accessCheckCache struct {
	pairsKey string
	at       time.Time
	res      AccessCheckResult
}

func (e *entry) invalidateAccessCheck() {
	if e == nil {
		return
	}
	e.acCheckMu.Lock()
	e.acCheck = nil
	e.acCheckMu.Unlock()
}

type nsRolePair struct {
	ns   string
	role string
}

func nsRolePairs(table []AccessEntry) ([]nsRolePair, string) {
	seen := map[nsRolePair]bool{}
	var pairs []nsRolePair
	for _, row := range Effective(table) {
		if row.None || len(row.Namespaces) == 0 {
			continue
		}
		if row.Role != RoleViewer && row.Role != RoleEditor && row.Role != RoleAdmin {
			continue
		}
		for _, ns := range row.Namespaces {
			ns = strings.TrimSpace(ns)
			if ns == "" || !kube.ValidNamespace(ns) {
				continue
			}
			p := nsRolePair{ns: ns, role: row.Role}
			if !seen[p] {
				seen[p] = true
				pairs = append(pairs, p)
			}
		}
	}
	slices.SortFunc(pairs, func(a, b nsRolePair) int {
		if a.ns != b.ns {
			return strings.Compare(a.ns, b.ns)
		}
		return strings.Compare(a.role, b.role)
	})
	var key strings.Builder
	for i, p := range pairs {
		if i > 0 {
			key.WriteByte(',')
		}
		key.WriteString(p.ns)
		key.WriteByte(':')
		key.WriteString(p.role)
	}
	return pairs, key.String()
}

// baselineChecks returns the ordered SelfSubjectAccessReview probes required
// for a namespace-scoped role group k9w:ns:<ns>:<role>.
func baselineChecks(ns, role string) []struct {
	access kube.Access
	label  string
} {
	checks := []struct {
		access kube.Access
		label  string
	}{
		{
			access: kube.Access{Verb: "list", Group: "", Resource: "pods", Namespace: ns},
			label:  "list pods",
		},
	}
	if role == RoleEditor || role == RoleAdmin {
		checks = append(checks, struct {
			access kube.Access
			label  string
		}{
			access: kube.Access{Verb: "patch", Group: "apps", Resource: "deployments", Namespace: ns},
			label:  "patch deployments",
		})
	}
	if role == RoleAdmin {
		checks = append(checks, struct {
			access kube.Access
			label  string
		}{
			access: kube.Access{Verb: "create", Group: "rbac.authorization.k8s.io", Resource: "rolebindings", Namespace: ns},
			label:  "create rolebindings",
		})
	}
	return checks
}

// CheckAccess verifies, for every unique namespace-scoped (namespace, role)
// entry in cluster id's access table, whether k9w can impersonate
// k9w:ns:<ns>:<role> and whether Kubernetes RBAC grants that role's baseline
// action(s) in <ns> via SelfSubjectAccessReview.
//
// Results are cached per cluster for AccessCheckCacheTTL unless refresh is
// true. Calls are bounded by AccessCheckConcurrency, AccessCheckItemTimeout,
// and AccessCheckTotalTimeout. No lock is held across network I/O.
func (r *Registry) CheckAccess(ctx context.Context, id, actorUser string, refresh bool) (AccessCheckResult, error) {
	e := r.lookup(id)
	if e == nil || e.home.Load() {
		return AccessCheckResult{}, ErrUnknown
	}
	now := r.opt.Now().UTC()
	factory := e.factory
	if factory == nil || factory.Dev() {
		return AccessCheckResult{
			Cluster:   e.id,
			CheckedAt: now,
			Items:     []AccessCheckItem{},
		}, nil
	}
	if r.sharedOf(e).shared() || factory.Shared() {
		return AccessCheckResult{
			Cluster:   e.id,
			Mode:      ModeShared,
			CheckedAt: now,
			Items:     []AccessCheckItem{},
		}, nil
	}
	pairs, pairsKey := nsRolePairs(r.accessOf(e).entries)
	if len(pairs) == 0 {
		return AccessCheckResult{
			Cluster:   e.id,
			Mode:      ModeImpersonation,
			CheckedAt: now,
			Items:     []AccessCheckItem{},
		}, nil
	}

	if !refresh {
		e.acCheckMu.Lock()
		cached := e.acCheck
		e.acCheckMu.Unlock()
		if cached != nil && cached.pairsKey == pairsKey && now.Sub(cached.at) < AccessCheckCacheTTL {
			out := cached.res
			out.Cached = true
			out.Items = slices.Clone(cached.res.Items)
			return out, nil
		}
	}

	if kube.CheckUsername(actorUser) != nil {
		actorUser = "k9w-check"
	}

	totalTimeout := AccessCheckTotalTimeout
	if totalTimeout <= 0 {
		totalTimeout = 15 * time.Second
	}
	itemTimeout := AccessCheckItemTimeout
	if itemTimeout <= 0 {
		itemTimeout = 5 * time.Second
	}
	conc := AccessCheckConcurrency
	if conc <= 0 {
		conc = 1
	}

	totalCtx, cancelTotal := context.WithTimeout(ctx, totalTimeout)
	defer cancelTotal()

	items := make([]AccessCheckItem, len(pairs))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup

	for i, p := range pairs {
		wg.Add(1)
		go func(idx int, pair nsRolePair) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-totalCtx.Done():
				items[idx] = AccessCheckItem{
					Namespace: pair.ns,
					Role:      pair.role,
					Group:     kube.NSGroup(pair.ns, pair.role),
					Status:    AccessCheckUnknown,
					Message:   accessCheckErrorMessage(totalCtx.Err()),
				}
				return
			}
			defer func() { <-sem }()

			if err := totalCtx.Err(); err != nil {
				items[idx] = AccessCheckItem{
					Namespace: pair.ns,
					Role:      pair.role,
					Group:     kube.NSGroup(pair.ns, pair.role),
					Status:    AccessCheckUnknown,
					Message:   accessCheckErrorMessage(err),
				}
				return
			}

			itemCtx, cancelItem := context.WithTimeout(totalCtx, itemTimeout)
			defer cancelItem()
			items[idx] = checkOneAccessPair(itemCtx, factory, actorUser, pair.ns, pair.role)
		}(i, p)
	}
	wg.Wait()

	checkedAt := r.opt.Now().UTC()
	res := AccessCheckResult{
		Cluster:   e.id,
		Mode:      ModeImpersonation,
		CheckedAt: checkedAt,
		Items:     items,
	}

	// Cache completed results unless the caller aborted the request.
	if ctx.Err() == nil {
		stored := res
		stored.Items = slices.Clone(items)
		e.acCheckMu.Lock()
		e.acCheck = &accessCheckCache{
			pairsKey: pairsKey,
			at:       checkedAt,
			res:      stored,
		}
		e.acCheckMu.Unlock()
	}
	return res, nil
}

func checkOneAccessPair(ctx context.Context, f *kube.Factory, actorUser, ns, role string) AccessCheckItem {
	group := kube.NSGroup(ns, role)
	item := AccessCheckItem{
		Namespace: ns,
		Role:      role,
		Group:     group,
	}
	cli, err := f.ImpersonatedClient(kube.Identity{
		Username: actorUser,
		Groups:   []string{group},
		Member:   []string{},
	})
	if err != nil {
		item.Status = AccessCheckUnknown
		item.Message = accessCheckErrorMessage(err)
		return item
	}
	for _, probe := range baselineChecks(ns, role) {
		allowed, err := cli.Can(ctx, probe.access)
		if err != nil {
			if _, ok := kube.AsImpersonationForbidden(err); ok {
				item.Status = AccessCheckImpersonationNotAllowed
				return item
			}
			item.Status = AccessCheckUnknown
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = ctx.Err() // a connection cut by the deadline can report something else
			}
			item.Message = accessCheckErrorMessage(err)
			return item
		}
		if !allowed {
			item.Status = AccessCheckNoBinding
			item.Message = fmt.Sprintf("cannot %s in %s", probe.label, ns)
			return item
		}
	}
	item.Status = AccessCheckOK
	return item
}

func accessCheckErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if kube.IsTimeout(err) {
		return "API server timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "request cancelled"
	}
	if se, ok := kube.AsStatus(err); ok {
		switch {
		case se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden:
			return fmt.Sprintf("API server refused the check (HTTP %d)", se.Code)
		case se.Code == http.StatusTooManyRequests:
			return "API server asked to slow down (HTTP 429)"
		case se.Code >= 500:
			return fmt.Sprintf("API server error (HTTP %d)", se.Code)
		default:
			return fmt.Sprintf("API server error (HTTP %d)", se.Code)
		}
	}
	return "API server unreachable"
}
