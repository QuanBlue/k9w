package server

// GET /api/pulses/history?ns=<namespace>&range=<20m|1h|6h|24h>: returns the
// server-recorded health count and cluster CPU/memory history for :pulses.
//
// Background sampling runs with k9w's own read-only cluster credential (like
// the cluster monitor's node/metrics checks). Before returning any series here,
// the server checks the caller's own RBAC (SelfSubjectAccessReview for list on
// each kind and on nodes + metrics.k8s.io/nodes), enforces the cluster access
// table's namespace scope, and strips protected namespaces (including PVs bound
// to claims in protected namespaces). Any kind the caller may not list—or that
// k9w could not sample—is omitted so the client falls back cleanly to its live
// per-user subscriptions.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/pulses"
)

const (
	pulsesAccessTTL  = 30 * time.Second
	maxPulsesScopeNS = 25
)

type pulsesAccess struct {
	kinds    [pulses.NumKinds]bool
	scopedNS *[pulses.NumKinds][]string
	usage    bool
}

func (s *Server) handlePulsesHistory(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	rg, ok := pulses.ParseRange(r.URL.Query().Get("range"))
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid range (use 20m, 1h, 6h or 24h)")
		return
	}
	ns := r.URL.Query().Get("ns")
	if ns == "_all" || ns == "_" {
		ns = ""
	}
	if ns != "" && !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	if ns != "" {
		if msg, denied := s.protect.Denied(id, ns); denied {
			s.auditProtected(id, s.clientIP(r), "read", "v1/pods", ns, "")
			writeError(w, http.StatusForbidden, "namespace_protected", msg)
			return
		}
	}
	sc := requestScope(r)
	var scopedNS []string
	if !id.Dev && !sc.grant.All {
		if ns != "" {
			if !slices.Contains(sc.grant.Namespaces, ns) {
				writeError(w, http.StatusForbidden, "forbidden", "you have no access to this namespace")
				return
			}
		} else {
			scopedNS = s.visibleNamespaces(id, append([]string{}, sc.grant.Namespaces...))
			if len(scopedNS) > maxPulsesScopeNS {
				scopedNS = scopedNS[:maxPulsesScopeNS]
			}
		}
	}
	if s.pulses == nil {
		writeJSON(w, http.StatusOK, pulses.History{
			Range:   rg.Name,
			StepSec: int(rg.Step / time.Second),
			Slots:   rg.Slots,
			Counts:  map[string][]*pulses.Pair{},
		})
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	key := id.Key() + "\x00" + ns + "\x00" + strings.Join(scopedNS, ",")
	acc, err := s.pulsesAccess.Get(r.Context(), key, func(ctx context.Context) *pulsesAccess {
		return checkPulsesAccess(ctx, c, ns, scopedNS)
	})
	if err != nil || acc == nil {
		writeError(w, http.StatusGatewayTimeout, "timeout", "pulses history is not ready; try again")
		return
	}
	hist := s.pulses.Query(id.Cluster, pulses.QueryOptions{
		Range:        rg,
		Namespace:    ns,
		ScopedNS:     acc.scopedNS,
		AllowedKinds: acc.kinds,
		AllowUsage:   acc.usage,
		Hide:         s.protect.HiddenIn(id),
	})
	writeJSON(w, http.StatusOK, hist)
}

const (
	pulsesAccessTimeout = 10 * time.Second
	pulsesAccessWorkers = 8
)

func checkPulsesAccess(ctx context.Context, c *kube.Client, ns string, scopedNS []string) *pulsesAccess {
	ctx, cancel := context.WithTimeout(ctx, pulsesAccessTimeout)
	defer cancel()

	acc := &pulsesAccess{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, pulsesAccessWorkers)
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			fn()
		}()
	}

	// Check each of the 8 Pulses resource kinds.
	if ns == "" && scopedNS != nil {
		var perKind [pulses.NumKinds][]string
		acc.scopedNS = &perKind
		for i := range pulses.Kinds {
			spec := pulses.Kinds[i]
			if !spec.Namespaced {
				run(func() {
					if ok, err := c.Can(ctx, kube.Access{Verb: "list", Group: spec.GVR.Group, Version: spec.GVR.Version, Resource: spec.GVR.Resource}); err == nil && ok {
						mu.Lock()
						acc.kinds[spec.Kind] = true
						mu.Unlock()
					}
				})
				continue
			}
			for _, targetNS := range scopedNS {
				targetNS := targetNS
				run(func() {
					if ok, err := c.Can(ctx, kube.Access{Verb: "list", Group: spec.GVR.Group, Version: spec.GVR.Version, Resource: spec.GVR.Resource, Namespace: targetNS}); err == nil && ok {
						mu.Lock()
						acc.kinds[spec.Kind] = true
						perKind[spec.Kind] = append(perKind[spec.Kind], targetNS)
						mu.Unlock()
					}
				})
			}
		}
	} else {
		for i := range pulses.Kinds {
			spec := pulses.Kinds[i]
			checkNS := ""
			if spec.Namespaced {
				checkNS = ns
			}
			run(func() {
				if ok, err := c.Can(ctx, kube.Access{Verb: "list", Group: spec.GVR.Group, Version: spec.GVR.Version, Resource: spec.GVR.Resource, Namespace: checkNS}); err == nil && ok {
					mu.Lock()
					acc.kinds[spec.Kind] = true
					mu.Unlock()
				}
			})
		}
	}

	// Check cluster usage access: requires listing both nodes and metrics.k8s.io/nodes.
	var canNodes, canMetrics bool
	run(func() {
		if ok, err := c.Can(ctx, kube.Access{Verb: "list", Version: "v1", Resource: "nodes"}); err == nil && ok {
			mu.Lock()
			canNodes = true
			mu.Unlock()
		}
	})
	run(func() {
		if ok, err := c.Can(ctx, kube.Access{Verb: "list", Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}); err == nil && ok {
			mu.Lock()
			canMetrics = true
			mu.Unlock()
		}
	})
	wg.Wait()
	acc.usage = canNodes && canMetrics
	return acc
}
