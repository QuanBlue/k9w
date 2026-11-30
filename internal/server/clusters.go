package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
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
}

var errConflictingCluster = errors.New("the cluster is named twice, differently")

// clusterSelector reads the cluster a request names.
func clusterSelector(r *http.Request) (string, error) {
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
// not see answer the same 404. It writes the error itself.
func (s *Server) scoped(w http.ResponseWriter, r *http.Request, id kube.Identity) (*http.Request, kube.Identity, bool) {
	sel, err := clusterSelector(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return r, id, false
	}
	if sel == clusters.DefaultID {
		sel = ""
	}
	id.Cluster = sel
	f, info, err := s.clusters.Cluster(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "unknown_cluster", "unknown cluster")
		return r, id, false
	}
	return r.WithContext(context.WithValue(r.Context(), scopeKey{}, scope{factory: f, info: info, id: id})), id, true
}

// requestScope is the scope scoped stored in r.
func requestScope(r *http.Request) scope {
	sc, _ := r.Context().Value(scopeKey{}).(scope)
	return sc
}

// handleClusters lists the clusters the user may see.
func (s *Server) handleClusters(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	_ = r
	writeJSON(w, http.StatusOK, map[string]any{"clusters": s.clusters.Visible(id.Groups)})
}

// identifyScoped is Identify for the WebSocket: the identity carries the
// cluster the upgrade request names.
func (s *Server) identifyScoped(r *http.Request) (kube.Identity, error) {
	id, err := s.auth.Identify(r)
	if err != nil {
		return id, err
	}
	sel, _ := clusterSelector(r)
	if sel == clusters.DefaultID {
		sel = ""
	}
	id.Cluster = sel
	return id, nil
}

// CloseCluster ends every watch, log stream and shell open on a cluster that
// was removed (or whose credentials changed), telling each client with an
// unknown_cluster err frame. The cluster registry calls it.
func (s *Server) CloseCluster(id string) {
	if id == clusters.DefaultID {
		id = ""
	}
	s.ws.CloseCluster(id)
}

// RecheckCluster re-checks the open sockets on a cluster whose allowed groups
// changed and closes those of users that lost access. The registry calls it.
func (s *Server) RecheckCluster(id string) {
	if id == clusters.DefaultID {
		id = ""
	}
	s.ws.RecheckCluster(id)
}

// clusterDetail adds the cluster to the audit note of an action on a
// cluster other than the primary one. Ids are DNS labels, valid in a note.
func clusterDetail(detail, cluster string) string {
	if cluster == "" {
		return detail
	}
	if detail == "" {
		return "cluster=" + cluster
	}
	return detail + " cluster=" + cluster
}
