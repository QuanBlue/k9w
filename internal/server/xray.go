package server

// GET /api/xray/{group}/{version}/{resource}/{ns}[/{name}]: the tree of one
// object, or of every object of a resource in a namespace ("_all": in all of
// them). A protected namespace in the path is refused by s.api (denyPath); an
// all-namespaces tree leaves the protected ones out; for an account limited to
// namespaces it is the tree of those namespaces, each read on its own.

import (
	"net/http"

	"github.com/QuanBlue/k9w/internal/kube"
)

const xrayAllNS = "_all"

func (s *Server) handleXRay(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	gvr, err := kube.ParseGVR(r.PathValue("group") + "/" + r.PathValue("version") + "/" + r.PathValue("resource"))
	if err != nil || !kube.XRayable(gvr) {
		writeError(w, http.StatusBadRequest, "bad_request", "xray is not available for this resource")
		return
	}
	ns, name := r.PathValue("ns"), r.PathValue("name")
	switch {
	case ns == xrayAllNS && name == "":
		ns = ""
	case !kube.ValidNamespace(ns):
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	if name != "" && !kube.ValidName(name) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid name")
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	hide := s.protect.HiddenNamespace(id)
	var tree *kube.XRayTree
	if ns == "" && name == "" {
		// An account limited to namespaces may not list across all of them: the
		// tree reads each of its namespaces, as the lists do (D5 of the
		// authorization test). nss is nil for an account on every namespace.
		if nss := s.overviewNamespaces(r, id); nss != nil {
			tree, err = c.XRayIn(r.Context(), gvr, nss, hide)
		} else {
			tree, err = c.XRay(r.Context(), gvr, "", "", hide)
		}
	} else {
		tree, err = c.XRay(r.Context(), gvr, ns, name, hide)
	}
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tree)
}
