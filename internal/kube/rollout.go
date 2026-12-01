package kube

// Rollout history and undo for Deployments (their ReplicaSets) and for
// StatefulSets and DaemonSets (their ControllerRevisions), as kubectl rollout
// history and undo do (ADR 0009).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
)

const (
	revisionAnnotation    = "deployment.kubernetes.io/revision"
	changeCauseAnnotation = "kubernetes.io/change-cause"
	templateHashLabel     = "pod-template-hash"

	// maxRolloutRevisions bounds the objects read for one history.
	maxRolloutRevisions = 1000
)

// Deployment annotations that belong to the Deployment itself and stay when it
// is rolled back (kubectl's annotationsToSkip).
var keptAnnotations = []string{
	lastApplied,
	revisionAnnotation,
	"deployment.kubernetes.io/revision-history",
	"deployment.kubernetes.io/desired-replicas",
	"deployment.kubernetes.io/max-replicas",
	"deprecated.deployment.rollback.to",
}

// Why an undo is refused.
var (
	ErrPaused       = errors.New("the deployment is paused; resume it before rolling back")
	ErrNoRevision   = errors.New("no such revision")
	ErrNoPrevious   = errors.New("there is no previous revision to roll back to")
	ErrSameTemplate = errors.New("the current template already matches that revision; nothing to do")
)

// Rollable reports whether gvr keeps a rollout history.
func Rollable(gvr GVR) bool { return Restartable(gvr) }

// RevisionImage is one container of a revision.
type RevisionImage struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	Init  bool   `json:"init,omitempty"`
}

// Revision is one entry of a rollout history.
type Revision struct {
	Revision int64 `json:"revision"`
	// Name is the ReplicaSet or ControllerRevision that holds it.
	Name        string          `json:"name"`
	Created     string          `json:"created"`
	Images      []RevisionImage `json:"images"`
	ChangeCause string          `json:"changeCause"`
	Current     bool            `json:"current"`

	// template is spec.template of the revision; patch the strategic merge
	// patch of a ControllerRevision; annotations those of a ReplicaSet.
	template    map[string]any
	patch       map[string]any
	annotations map[string]any
}

// History is the rollout history of one workload, newest revision first.
type History struct {
	GVR       GVR
	Workload  Object
	Revisions []Revision
}

// RolloutHistory reads the workload and its revisions with this identity.
func (c *Client) RolloutHistory(ctx context.Context, gvr GVR, ns, name string) (*History, error) {
	obj, err := c.GetObject(ctx, gvr, ns, name)
	if err != nil {
		return nil, err
	}
	uid := str(obj, "metadata", "uid")
	sel := Selectors{}
	if s, ok := nested(obj, "spec", "selector"); ok {
		if sel.Label, err = selectorString(s); err != nil {
			return nil, fmt.Errorf("kube: the selector of %s: %w", name, err)
		}
	}
	deployment := gvr.Resource == "deployments"
	source := GVR{Group: "apps", Version: gvr.Version, Resource: "controllerrevisions"}
	if deployment {
		source.Resource = "replicasets"
	}
	h := &History{GVR: gvr, Workload: obj}
	err = c.EachObject(ctx, source, ns, sel, maxRolloutRevisions, func(o Object) {
		if uid == "" || controllerUID(o) != uid {
			return
		}
		if r, ok := revisionOf(o, deployment); ok {
			h.Revisions = append(h.Revisions, r)
		}
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(h.Revisions, func(a, b Revision) int { return int(b.Revision - a.Revision) })
	h.markCurrent(deployment)
	return h, nil
}

func revisionOf(o Object, deployment bool) (Revision, bool) {
	meta, _ := o["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	r := Revision{Name: str(o, "metadata", "name"), Created: str(o, "metadata", "creationTimestamp"), Images: []RevisionImage{}, annotations: ann}
	r.ChangeCause, _ = ann[changeCauseAnnotation].(string)
	if deployment {
		s, _ := ann[revisionAnnotation].(string)
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return r, false
		}
		r.Revision = n
		r.template, _ = nested(o, "spec", "template")
	} else {
		n, ok := o["revision"].(json.Number)
		if !ok {
			return r, false
		}
		v, err := n.Int64()
		if err != nil {
			return r, false
		}
		r.Revision = v
		r.patch, _ = o["data"].(map[string]any)
		r.template, _ = nested(r.patch, "spec", "template")
	}
	if r.template == nil {
		return r, false
	}
	spec, _ := r.template["spec"].(map[string]any)
	for _, f := range []string{"initContainers", "containers"} {
		list, _ := spec[f].([]any)
		for _, e := range list {
			m, _ := e.(map[string]any)
			n, _ := m["name"].(string)
			img, _ := m["image"].(string)
			r.Images = append(r.Images, RevisionImage{Name: n, Image: img, Init: f == "initContainers"})
		}
	}
	return r, true
}

// markCurrent flags the revision the workload runs now: the one its revision
// annotation (Deployment) or status.updateRevision (StatefulSet) names, else
// the newest.
func (h *History) markCurrent(deployment bool) {
	if len(h.Revisions) == 0 {
		return
	}
	at := -1
	if deployment {
		meta, _ := h.Workload["metadata"].(map[string]any)
		ann, _ := meta["annotations"].(map[string]any)
		s, _ := ann[revisionAnnotation].(string)
		at = slices.IndexFunc(h.Revisions, func(r Revision) bool { return strconv.FormatInt(r.Revision, 10) == s })
	} else if st, ok := nested(h.Workload, "status"); ok {
		if name, _ := st["updateRevision"].(string); name != "" {
			at = slices.IndexFunc(h.Revisions, func(r Revision) bool { return r.Name == name })
		}
	}
	h.Revisions[max(at, 0)].Current = true
}

// Undo returns the patch that restores revision rev (0: the newest one that is
// not current), as kubectl rollout undo builds it: the pod template, and for a
// Deployment the revision's annotations too.
func (h *History) Undo(rev int64) (to int64, contentType string, patch []byte, err error) {
	deployment := h.GVR.Resource == "deployments"
	if deployment {
		if spec, ok := nested(h.Workload, "spec"); ok && spec["paused"] == true {
			return 0, "", nil, ErrPaused
		}
	}
	var target *Revision
	for i := range h.Revisions {
		r := &h.Revisions[i]
		if (rev == 0 && !r.Current) || (rev != 0 && r.Revision == rev) {
			target = r
			break
		}
	}
	switch {
	case target == nil && rev == 0:
		return 0, "", nil, ErrNoPrevious
	case target == nil:
		return 0, "", nil, fmt.Errorf("%w: %d", ErrNoRevision, rev)
	}
	current, _ := nested(h.Workload, "spec", "template")
	if sameTemplate(current, target.template) {
		return 0, "", nil, ErrSameTemplate
	}
	if !deployment {
		patch, err = json.Marshal(target.patch)
		return target.Revision, strategicPatch, patch, err
	}
	meta, _ := h.Workload["metadata"].(map[string]any)
	old, _ := meta["annotations"].(map[string]any)
	ann := map[string]any{}
	for _, k := range keptAnnotations {
		if v, ok := old[k]; ok {
			ann[k] = v
		}
	}
	for k, v := range target.annotations {
		if !slices.Contains(keptAnnotations, k) {
			ann[k] = v
		}
	}
	patch, err = json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": str(h.Workload, "metadata", "uid")},
		{"op": "add", "path": "/spec/template", "value": withoutHash(target.template)},
		{"op": "add", "path": "/metadata/annotations", "value": ann},
	})
	return target.Revision, jsonPatch, patch, err
}

// PatchWorkload applies the patch Undo made.
func (c *Client) PatchWorkload(ctx context.Context, gvr GVR, ns, name, contentType string, patch []byte) error {
	return c.patch(ctx, gvr, ns, name, contentType, patch)
}

// withoutHash copies a pod template without the pod-template-hash label, which
// belongs to one ReplicaSet.
func withoutHash(t map[string]any) map[string]any {
	out := make(map[string]any, len(t))
	for k, v := range t {
		out[k] = v
	}
	if m, ok := t["metadata"].(map[string]any); ok {
		meta := make(map[string]any, len(m))
		for k, v := range m {
			meta[k] = v
		}
		if l, ok := m["labels"].(map[string]any); ok {
			labels := make(map[string]any, len(l))
			for k, v := range l {
				if k != templateHashLabel {
					labels[k] = v
				}
			}
			meta["labels"] = labels
		}
		if meta["creationTimestamp"] == nil {
			delete(meta, "creationTimestamp")
		}
		out["metadata"] = meta
	}
	delete(out, "$patch")
	return out
}

// sameTemplate compares two pod templates, ignoring the hash label and the
// patch directive of a ControllerRevision.
func sameTemplate(a, b map[string]any) bool {
	return a != nil && b != nil && reflect.DeepEqual(withoutHash(a), withoutHash(b))
}
