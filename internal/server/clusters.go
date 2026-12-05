package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
)

// ClusterHeader names the cluster of a request; the query parameter
// "cluster" does the same (a WebSocket cannot set headers). Neither: the
// primary cluster, "default".
const ClusterHeader = "X-K9w-Cluster"

type scopeKey struct{}

// scope is the cluster a request is for.
type scope struct {
	factory *kube.Factory
	info    clusters.Info
	id      kube.Identity
	// grant is what the account may do on the cluster (the access table).
	grant clusters.Grant
}

// errNoClusterAccess is the answer for the primary cluster when its access
// table gives the account nothing. Everyone knows the primary cluster exists,
// so the page can say why it is refused.
var errNoClusterAccess = &AuthError{Status: http.StatusForbidden, Code: "cluster_forbidden", Message: "you have no access to this cluster"}
var errUnknownCluster = &AuthError{Status: http.StatusNotFound, Code: "unknown_cluster", Message: "unknown cluster"}

// errClusterChecking answers, for an account the table grants, a stored cluster
// whose credentials are still being checked (its mode, impersonation or shared
// identity, is not known yet: just after a start, or when it did not answer).
// Nothing is sent to it meanwhile (fail closed); the client tries again.
var errClusterChecking = &AuthError{Status: http.StatusServiceUnavailable, Code: "cluster_checking", Message: "checking this cluster's credentials, try again in a moment"}

// resolve turns the account of id into its identity on the cluster id names:
// the groups that are impersonated come from the access table of that cluster
// alone (see clusters.Registry.Resolve), so every client, watch and cache keyed
// by the identity follows the table. A stored cluster the account may not use
// answers as one that does not exist: its id is not revealed to whoever guesses it.
func (s *Server) resolve(id kube.Identity) (clusters.Resolved, error) {
	res, err := s.clusters.Resolve(id)
	switch {
	case errors.Is(err, clusters.ErrNoAccess) && id.Cluster == "":
		return res, errNoClusterAccess
	case errors.Is(err, clusters.ErrChecking):
		return res, errClusterChecking
	case err != nil:
		return res, errUnknownCluster
	}
	return res, nil
}

// errConflictingCluster answers a request that names its cluster more than once
// (two ?cluster= values, two headers, or a value and a header that differ): the
// handlers, the audit and any proxy in front could each read a different one.
var errConflictingCluster = &AuthError{Status: http.StatusBadRequest, Code: "bad_request", Message: "the cluster is named twice, differently"}

// clusterSelector reads the cluster a request names.
func clusterSelector(r *http.Request) (string, error) {
	qs, hs := r.URL.Query()["cluster"], r.Header.Values(ClusterHeader)
	if len(qs) > 1 || len(hs) > 1 {
		return "", errConflictingCluster
	}
	q, h := r.URL.Query().Get("cluster"), r.Header.Get(ClusterHeader)
	if q != "" && h != "" && q != h {
		return "", errConflictingCluster
	}
	if q != "" {
		return q, nil
	}
	return h, nil
}

// scoped resolves the cluster of r for id, once, in one place: it sets
// id.Cluster, which keys every client and watch, and puts the factory in the
// request context. A cluster that does not exist and one the user's groups may
// not see answer the same 404 (the primary cluster, which everyone knows,
// answers 403 cluster_forbidden). It writes the error itself.
func (s *Server) scoped(w http.ResponseWriter, r *http.Request, id kube.Identity) (*http.Request, kube.Identity, bool) {
	return s.scopedFor(w, r, id, false)
}

// scopedFor is scoped. With lenient, a primary cluster the account has no
// access to is not an error: the request comes back without a scope (see meAPI).
func (s *Server) scopedFor(w http.ResponseWriter, r *http.Request, id kube.Identity, lenient bool) (*http.Request, kube.Identity, bool) {
	sel, err := clusterSelector(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return r, id, false
	}
	if sel == clusters.DefaultID {
		sel = ""
	}
	id.Cluster = sel
	res, err := s.resolve(id)
	if err == errNoClusterAccess && lenient {
		return r, id, true
	}
	if err != nil {
		if err == errClusterChecking {
			w.Header().Set("Retry-After", "5")
		}
		writeAuthError(w, err)
		return r, id, false
	}
	id = res.Identity
	return r.WithContext(context.WithValue(r.Context(), scopeKey{}, scope{factory: res.Factory, info: res.Info, id: id, grant: res.Grant})), id, true
}

// requestScope is the scope scoped stored in r.
func requestScope(r *http.Request) scope {
	sc, _ := r.Context().Value(scopeKey{}).(scope)
	return sc
}

// handleClusters lists the clusters the user may see.
func (s *Server) handleClusters(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	_ = r
	writeJSON(w, http.StatusOK, map[string]any{"clusters": s.clusters.Visible(id)})
}

// identifyScoped is Identify for the WebSocket: the identity carries the
// cluster the upgrade request names.
func (s *Server) identifyScoped(r *http.Request) (kube.Identity, error) {
	id, err := s.auth.Identify(r)
	if err != nil {
		return id, err
	}
	sel, err := clusterSelector(r)
	if err != nil {
		return kube.Identity{}, err
	}
	if sel == clusters.DefaultID {
		sel = ""
	}
	id.Cluster = sel
	res, err := s.resolve(id)
	if err != nil {
		return kube.Identity{}, err
	}
	return res.Identity, nil
}

// CloseCluster ends every watch, log stream, shell and port forward open on a
// cluster that was removed (or whose credentials changed), telling each client with an
// unknown_cluster err frame. The cluster registry calls it.
func (s *Server) CloseCluster(id string) {
	if id == clusters.DefaultID {
		id = ""
	}
	s.ws.CloseCluster(id)
	if s.pf != nil {
		s.pf.StopCluster(id, portforward.ReasonCluster)
	}
}

// RecheckCluster re-checks the open sockets and port forwards on a cluster
// whose allowed groups changed and closes those of users that lost access. The registry calls it.
func (s *Server) RecheckCluster(id string) {
	if id == clusters.DefaultID {
		id = ""
	}
	s.ws.RecheckCluster(id)
	if s.pf != nil {
		ctx, cancel := context.WithTimeout(context.Background(), portForwardRecheck)
		defer cancel()
		s.pf.RecheckCluster(ctx, id)
	}
}

// clusterDetail adds the cluster to the audit note of an action on a cluster,
// the primary one ("default") included: the audit log of a k9w cluster admin
// keeps the events that name its clusters. Ids are DNS labels, valid in a note.
func clusterDetail(detail, cluster string) string {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if detail == "" {
		return "cluster=" + cluster
	}
	return detail + " cluster=" + cluster
}
