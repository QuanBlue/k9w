package server

// Object change history (internal/history, docs/api.md appendix M): reading it
// needs the same GET of the object as reading the object itself, and restoring
// a version is a write that passes the gate of write.go like any edit.

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
)

var opRestore = writeOp{action: audit.ObjectRestore, verb: "restore", enabled: writeEnabled, run: (*Server).restoreVersion}

const (
	// maxHistoryNotes bounds the writes whose result is being read back.
	maxHistoryNotes = 32
	noteTimeout     = 10 * time.Second
)

func (s *Server) historyRoutes(mux *http.ServeMux) {
	mux.Handle("/api/history"+targetPattern, s.api(s.handleHistory))
	mux.Handle("/api/restore"+targetPattern, postOnly(s.write(opRestore)))
}

// homeCluster reports whether id is on the cluster k9w runs in, the only one
// whose history is recorded.
func homeCluster(cluster string) bool { return cluster == "" || cluster == "default" }

// noteWrite records what a successful write through k9w left, with the account
// that made it. It reads the object back as that account, after the request:
// recording never delays an answer.
func (s *Server) noteWrite(cluster string, c *kube.Client, ev audit.Event) {
	if s.history == nil || !homeCluster(cluster) || ev.Name == "" ||
		ev.Action == audit.ObjectDelete || ev.Action == audit.SecretReveal {
		return
	}
	gvr, err := kube.ParseGVR(ev.Resource)
	if err != nil {
		return
	}
	k, ok := history.Tracked(gvr)
	if !ok || k.IsSecret() && !s.history.RecordsSecrets() {
		return
	}
	select {
	case s.historyNotes <- struct{}{}:
	default:
		return // the watch still records the change, without the account
	}
	go func() {
		defer func() { <-s.historyNotes }()
		ctx, cancel := context.WithTimeout(s.stopping, noteTimeout)
		defer cancel()
		obj, err := c.GetObject(ctx, gvr, ev.Namespace, ev.Name)
		if err != nil {
			s.log.Debug("history: cannot read a written object back", "resource", ev.Resource, "err", err)
			return
		}
		s.history.Written(k, obj, ev.User, ev.Action.String())
	}()
}

type historyState struct {
	Hash string `json:"hash"`
	YAML string `json:"yaml"`
}

type historyVersion struct {
	ID   string `json:"id"`
	Time string `json:"time"`
	// User is the k9w account; empty: changed outside k9w.
	User     string   `json:"user"`
	Manager  string   `json:"manager,omitempty"`
	Via      string   `json:"via,omitempty"`
	Baseline bool     `json:"baseline,omitempty"`
	Changes  []string `json:"changes"`
	Hash     string   `json:"hash"`
	// YAML is empty when the object was too large to keep.
	YAML string `json:"yaml"`
}

type historyReply struct {
	// Recording is false when nothing is recorded for this object; Reason says
	// why ("disabled", "remote", "own", and for a Secret "secrets_off" or
	// "secrets_forbidden", which still list what was recorded before).
	Recording bool   `json:"recording"`
	Reason    string `json:"reason,omitempty"`
	// Watch says whether changes made outside k9w are seen: "ok", "starting",
	// "forbidden" (k9w may not watch the kind) or "unavailable".
	Watch      string           `json:"watch,omitempty"`
	Restorable bool             `json:"restorable"`
	Current    *historyState    `json:"current,omitempty"`
	Versions   []historyVersion `json:"versions"`
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	gvr, ns, name, ok := s.objectTarget(w, r, c)
	if !ok {
		return
	}
	k, tracked := history.Tracked(gvr)
	if !tracked {
		writeError(w, http.StatusBadRequest, "bad_request", "no history is recorded for "+gvr.Resource)
		return
	}
	// Whoever may not read the object learns nothing about its past.
	obj, err := c.GetObject(r.Context(), gvr, ns, name)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	if s.protect.HiddenObject(id, gvr, obj) {
		s.hiddenObject(w, id, r, gvr, name)
		return
	}
	out := historyReply{Versions: []historyVersion{}}
	switch {
	case s.history == nil:
		out.Reason = "disabled"
	case !homeCluster(id.Cluster):
		out.Reason = "remote"
	case s.history.Own(gvr, ns, name):
		out.Reason = "own"
	}
	if out.Reason != "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Recording, out.Watch, out.Restorable = true, s.history.Status(gvr), !k.IsSecret()
	if k.IsSecret() {
		switch s.history.SecretsStatus() {
		case history.WatchOff:
			out.Recording, out.Reason, out.Watch = false, "secrets_off", ""
		case history.WatchForbidden:
			out.Recording, out.Reason = false, "secrets_forbidden"
		}
	}
	vs, err := s.history.Versions(r.Context(), k, ns, name)
	if err != nil {
		s.log.Warn("history: cannot read", "err", err)
		writeError(w, http.StatusBadGateway, "upstream_error", "cannot read the stored history")
		return
	}
	cur, hash, err := s.history.State(k, obj)
	if err == nil {
		var y string
		if y, err = toYAML(cur); err == nil {
			out.Current = &historyState{Hash: hash, YAML: y}
		}
	}
	if err != nil {
		s.log.Error("history: cannot render the object", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot render YAML")
		return
	}
	var prev kube.Object
	for _, v := range vs {
		hv := historyVersion{
			ID: v.ID, Time: time.UnixMilli(v.T).UTC().Format(time.RFC3339), User: v.User, Manager: v.Manager,
			Via: v.Via, Baseline: v.Baseline, Changes: []string{}, Hash: v.Hash,
		}
		body := decodeBodyJSON(v.Body)
		if body != nil {
			hv.YAML, _ = toYAML(body)
			if prev != nil {
				hv.Changes = append(hv.Changes, history.Changes(prev, body, k.IsSecret())...)
			}
		}
		prev = body
		out.Versions = append(out.Versions, hv)
	}
	slices.Reverse(out.Versions) // newest first
	writeJSON(w, http.StatusOK, out)
}

// decodeBodyJSON reads a stored body; nil when there is none.
func decodeBodyJSON(body string) kube.Object {
	if body == "" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(body)))
	dec.UseNumber()
	var o kube.Object
	if dec.Decode(&o) != nil {
		return nil
	}
	return o
}

// restoreVersion puts a stored version on top of the live object, with an
// update as the account: Kubernetes RBAC decides, as for an edit.
func (s *Server) restoreVersion(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body struct {
		Version string `json:"version"`
		// Current is the hash of the state the confirmation showed.
		Current string `json:"current"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		return err
	}
	if body.Version == "" {
		return badRequest("bad_request", "version is required")
	}
	k, tracked := history.Tracked(t.gvr)
	switch {
	case !tracked:
		return badRequest("bad_request", "no history is recorded for "+t.gvr.Resource)
	case k.IsSecret():
		return badRequest("restore_unsupported", "a Secret cannot be restored: its values are not stored")
	case s.history == nil:
		return badRequest("bad_request", "object history is off on this server")
	case !homeCluster(requestScope(r).info.ID):
		return badRequest("bad_request", "history is recorded for k9w's own cluster only")
	}
	live, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		return err
	}
	vs, err := s.history.Versions(r.Context(), k, t.ns, t.name)
	if err != nil {
		s.log.Warn("history: cannot read", "err", err)
		return failed(http.StatusBadGateway, "upstream_error", "cannot read the stored history")
	}
	i := slices.IndexFunc(vs, func(v *history.Version) bool { return v.ID == body.Version })
	if i < 0 {
		return failed(http.StatusNotFound, "not_found", "this version is no longer stored")
	}
	old := decodeBodyJSON(vs[i].Body)
	if old == nil {
		return badRequest("restore_unsupported", "this version was too large to keep")
	}
	_, hash, err := s.history.State(k, live)
	if err != nil {
		return err
	}
	changed := failed(http.StatusConflict, "edit_conflict", objectName(t)+" changed since you looked; nothing was written, try again")
	if body.Current != "" && body.Current != hash {
		return changed
	}
	auditNote(r, "version="+time.UnixMilli(vs[i].T).UTC().Format(time.RFC3339))
	payload, err := json.Marshal(restored(live, old))
	if err != nil {
		return badRequest("bad_request", "cannot encode the object")
	}
	ctx, cancel := mutationContext(r)
	defer cancel()
	if _, err := c.Update(ctx, t.gvr, t.ns, t.name, payload); err != nil {
		if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusConflict {
			return changed
		}
		return explainWrite(err)
	}
	writeJSON(w, http.StatusOK, map[string]any{})
	return nil
}

// restored is live with the content of the stored version old: everything but
// the status and the metadata comes from old, and of the metadata the labels
// and annotations. The live resourceVersion stays, so a change in between is
// refused by the API server.
func restored(live, old kube.Object) kube.Object {
	out := kube.Object{}
	meta := map[string]any{}
	if m, ok := live["metadata"].(map[string]any); ok {
		maps.Copy(meta, m)
	}
	delete(meta, "managedFields")
	om, _ := old["metadata"].(map[string]any)
	// The annotations the history leaves out stay as they are.
	ann := map[string]any{}
	liveAnn, _ := meta["annotations"].(map[string]any)
	for a, v := range liveAnn {
		if history.Bookkeeping(a) {
			ann[a] = v
		}
	}
	oldAnn, _ := om["annotations"].(map[string]any)
	maps.Copy(ann, oldAnn)
	delete(meta, "annotations")
	if len(ann) > 0 {
		meta["annotations"] = ann
	}
	delete(meta, "labels")
	if l, ok := om["labels"]; ok {
		meta["labels"] = l
	}
	for f, v := range old {
		if f != "metadata" && f != "status" {
			out[f] = v
		}
	}
	out["metadata"] = meta
	keepAssigned(out, live)
	return out
}

// keepAssigned keeps the fields the cluster fills in once and then refuses to
// change: a version from before they were set does not have them.
func keepAssigned(out, live kube.Object) {
	spec, _ := out["spec"].(map[string]any)
	ls, _ := live["spec"].(map[string]any)
	if spec == nil || ls == nil {
		return
	}
	var fields []string
	switch out["kind"] {
	case "Service":
		fields = []string{"clusterIP", "clusterIPs"}
	case "PersistentVolumeClaim":
		fields = []string{"volumeName", "storageClassName"}
	}
	for _, f := range fields {
		if v, ok := ls[f]; ok {
			if _, has := spec[f]; !has {
				spec[f] = v
			}
		}
	}
}
