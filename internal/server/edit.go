package server

// The editor's write: a replace (PUT) of the whole object with the
// resourceVersion it was read with, as kubectl edit and k9s do it. A line the
// user removed is removed, and a change somebody else made meanwhile is a
// refusal, never overwritten. The gates and the audit line are those of
// applyObject (write.go).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

func failed(status int, code, msg string) error {
	return &refusal{status: status, code: code, msg: msg, outcome: audit.Failure}
}

// editObject replaces the object of t with obj, which matchTarget accepted.
func (s *Server) editObject(w http.ResponseWriter, r *http.Request, c *kube.Client, t target, format string, obj kube.Object) error {
	meta := obj["metadata"].(map[string]any)
	// What kubectl edit never sends: the API server owns these.
	delete(meta, "managedFields")
	if t.res.HasStatus {
		delete(obj, "status")
	}
	rv, ok := meta["resourceVersion"].(string)
	if !ok && meta["resourceVersion"] != nil {
		return badRequest("bad_request", "metadata.resourceVersion is not a string")
	}
	if rv == "" || t.isSecret() {
		live, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
		if err != nil {
			if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusNotFound {
				return objectGone(t)
			}
			return err
		}
		lm, _ := live["metadata"].(map[string]any)
		// Without it the API server takes the update whatever changed meanwhile.
		if lrv, _ := lm["resourceVersion"].(string); rv == "" && lrv != "" {
			return badRequest("missing_resource_version", "the YAML has no metadata.resourceVersion, which detects changes made by others; keep the line (reload the editor to get it back)")
		}
		if t.isSecret() {
			kube.KeepLastApplied(obj, live)
		}
	}
	payload, err := json.Marshal(obj)
	if err != nil {
		return badRequest("bad_request", "cannot encode the object")
	}
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	res, err := c.Update(ctx, t.gvr, t.ns, t.name, payload)
	if err != nil {
		return explainEdit(r, c, t, meta, err)
	}
	masked := kube.Sanitize(t.gvr, res)
	return s.writeObject(w, format, res, masked)
}

func objectName(t target) string {
	if t.ns == "" {
		return t.res.Kind + " " + t.name
	}
	return t.res.Kind + " " + t.ns + "/" + t.name
}

func objectGone(t target) error {
	return failed(http.StatusNotFound, "object_deleted", objectName(t)+" was deleted; nothing was written")
}

// explainEdit turns the API server's refusal of an update into what happened.
// sent is the metadata of the refused object.
func explainEdit(r *http.Request, c *kube.Client, t target, sent map[string]any, err error) error {
	se, ok := kube.AsStatus(err)
	if !ok || (se.Code != http.StatusConflict && se.Code != http.StatusNotFound) {
		return explainWrite(err)
	}
	// A conflict can be a stale version, a deleted object or a webhook's own
	// refusal: the live object tells them apart.
	live, gerr := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if gerr != nil {
		if g, ok := kube.AsStatus(gerr); ok && g.Code == http.StatusNotFound {
			return objectGone(t)
		}
		return err
	}
	lm, _ := live["metadata"].(map[string]any)
	uid, _ := sent["uid"].(string)
	if luid, _ := lm["uid"].(string); uid != "" && luid != "" && uid != luid {
		return failed(http.StatusConflict, "object_deleted", objectName(t)+" was deleted and created again; nothing was written")
	}
	if lrv, _ := lm["resourceVersion"].(string); se.Code == http.StatusConflict && lrv != sent["resourceVersion"] {
		return failed(http.StatusConflict, "edit_conflict", objectName(t)+" changed since you opened it; nothing was written")
	}
	return err
}

var (
	// "...: json: cannot unmarshal number into Go struct field ConfigMap.data of type string"
	reUnmarshal = regexp.MustCompile(`cannot unmarshal (\w+) into Go (?:struct field ([\w.\[\]]+)|value) of type ([\w.\[\]*]+)`)
	// "failed to create typed patch object (ns/name; /v1, Kind=ConfigMap): .data.a: expected string, got &value.valueUnstructured{Value:1}"
	reTypedPatch = regexp.MustCompile(`failed to create typed patch object \(.*?\): (.*)`)
)

const (
	maxCauses   = 5
	maxCauseLen = 300
)

// explainWrite rewrites the API server's schema and validation errors, which
// can hold Go type names and whole struct dumps, into one readable line with a
// 4xx status. Any other error passes unchanged.
func explainWrite(err error) error {
	se, ok := kube.AsStatus(err)
	if !ok {
		return err
	}
	switch {
	case reTypedPatch.MatchString(se.Message):
		d := reTypedPatch.FindStringSubmatch(se.Message)[1]
		d, _, _ = strings.Cut(d, ", got ")
		return failed(http.StatusUnprocessableEntity, "invalid", "invalid value: "+d)
	case se.Code == http.StatusBadRequest && reUnmarshal.MatchString(se.Message):
		m := reUnmarshal.FindStringSubmatch(se.Message)
		field := m[2]
		if field == "" {
			field = "a value"
		}
		return failed(http.StatusBadRequest, "invalid", fmt.Sprintf("invalid value: %s must be of type %s, not a %s", field, m[3], m[1]))
	case se.Code == http.StatusBadRequest && strings.Contains(se.Message, "strict decoding error: "):
		_, d, _ := strings.Cut(se.Message, "strict decoding error: ")
		return failed(http.StatusBadRequest, "invalid", "invalid YAML for this kind: "+d)
	case se.Code == http.StatusUnprocessableEntity && len(se.Causes) > 0:
		var out []string
		seen := map[string]bool{}
		for _, c := range se.Causes {
			line := causeLine(c)
			if !seen[line] {
				seen[line] = true
				out = append(out, line)
			}
		}
		if n := len(out) - maxCauses; n > 0 {
			out = append(out[:maxCauses], fmt.Sprintf("and %d more", n))
		}
		return failed(http.StatusUnprocessableEntity, "invalid", "the API server rejected the change: "+strings.Join(out, "; "))
	}
	return err
}

// causeLine is "field: message" without the dumps a validation message can
// carry: the diff after the first line, and the value of "Invalid value:".
func causeLine(c kube.StatusCause) string {
	msg, _, _ := strings.Cut(c.Message, "\n")
	if len(msg) > maxCauseLen && strings.HasPrefix(msg, "Invalid value: ") {
		if i := strings.LastIndex(msg, ": "); i > len("Invalid value") {
			msg = "Invalid value: " + msg[i+2:]
		}
	}
	if len(msg) > maxCauseLen {
		msg = strings.ToValidUTF8(msg[:maxCauseLen], "") + "..."
	}
	if c.Field == "" {
		return msg
	}
	return c.Field + ": " + msg
}
