package kube

// The k9s write actions beyond apply, delete, scale and restart: cordon,
// CronJob trigger and suspend, and set image (docs/api.md D.3, ADR 0009).

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	mergePatch     = "application/merge-patch+json"
	jsonPatch      = "application/json-patch+json"
	strategicPatch = "application/strategic-merge-patch+json"
)

var (
	// NodesGVR and PodsGVR are the core types the node actions use.
	NodesGVR = GVR{Version: "v1", Resource: "nodes"}
	PodsGVR  = GVR{Version: "v1", Resource: "pods"}
	jobsGVR  = GVR{Group: "batch", Version: "v1", Resource: "jobs"}
)

// IsNodes reports whether gvr is the core nodes resource.
func IsNodes(gvr GVR) bool { return gvr.Group == "" && gvr.Resource == "nodes" }

// IsCronJobs reports whether gvr is the batch cronjobs resource.
func IsCronJobs(gvr GVR) bool { return gvr.Group == "batch" && gvr.Resource == "cronjobs" }

// patch sends a patch of the given type to gvr/ns/name as field manager k9w.
func (c *Client) patch(ctx context.Context, gvr GVR, ns, name, contentType string, body []byte) error {
	q := url.Values{"fieldManager": {FieldManager}}
	resp, err := c.send(ctx, http.MethodPatch, append(gvr.path(ns), name), q, contentType, body)
	if err != nil {
		return err
	}
	// The 2xx status is the answer; trouble with the rest of the body is not.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return nil
}

// SetUnschedulable cordons (true) or uncordons (false) a node.
func (c *Client) SetUnschedulable(ctx context.Context, node string, on bool) error {
	return c.patch(ctx, NodesGVR, "", node, mergePatch, fmt.Appendf(nil, `{"spec":{"unschedulable":%t}}`, on))
}

// SetSuspend suspends or resumes a CronJob.
func (c *Client) SetSuspend(ctx context.Context, gvr GVR, ns, name string, on bool) error {
	return c.patch(ctx, gvr, ns, name, mergePatch, fmt.Appendf(nil, `{"spec":{"suspend":%t}}`, on))
}

// ---- CronJob trigger ----

// instantiate marks a Job made from a CronJob by hand, as kubectl does.
const instantiate = "cronjob.kubernetes.io/instantiate"

// suffixAlphabet is the one kubectl draws generated names from.
const suffixAlphabet = "bcdfghjklmnpqrstvwxz2456789"

// ManualJobName is "<cronjob>-manual-<5 random characters>", at most 63
// characters long: a long CronJob name is cut, never the suffix.
func ManualJobName(cronJob string) string {
	var b [5]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	for i := range b {
		b[i] = suffixAlphabet[int(b[i])%len(suffixAlphabet)]
	}
	const tail = len("-manual-") + len(b)
	if len(cronJob) > 63-tail {
		cronJob = strings.TrimRight(cronJob[:63-tail], "-.")
	}
	return cronJob + "-manual-" + string(b[:])
}

// ManualJob builds the Job of kubectl create job --from=cronjob/<name>.
func ManualJob(cronJob Object, name string) (Object, error) {
	meta, _ := cronJob["metadata"].(map[string]any)
	owner, _ := meta["name"].(string)
	uid, _ := meta["uid"].(string)
	ns, _ := meta["namespace"].(string)
	tmpl, _ := nested(cronJob, "spec", "jobTemplate")
	spec, ok := tmpl["spec"].(map[string]any)
	if !ok || owner == "" || uid == "" {
		return nil, errors.New("the CronJob has no job template")
	}
	tm, _ := tmpl["metadata"].(map[string]any)
	annotations := map[string]any{}
	if a, ok := tm["annotations"].(map[string]any); ok {
		for k, v := range a {
			annotations[k] = v
		}
	}
	annotations[instantiate] = "manual"
	jm := map[string]any{
		"name": name, "namespace": ns, "annotations": annotations,
		"ownerReferences": []any{map[string]any{
			"apiVersion": "batch/v1", "kind": "CronJob", "name": owner, "uid": uid, "controller": true,
		}},
	}
	if l, ok := tm["labels"].(map[string]any); ok {
		jm["labels"] = l
	}
	return Object{"apiVersion": "batch/v1", "kind": "Job", "metadata": jm, "spec": spec}, nil
}

// CreateJob creates job in ns.
func (c *Client) CreateJob(ctx context.Context, ns string, job Object) error {
	body, err := json.Marshal(job)
	if err != nil {
		return err
	}
	q := url.Values{"fieldManager": {FieldManager}}
	resp, err := c.send(ctx, http.MethodPost, jobsGVR.path(ns), q, "application/json", body)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return nil
}

// ---- set image ----

// ImageChange is the new image of one container.
type ImageChange struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// Init marks an init container.
	Init bool `json:"init"`
}

// maxImageBytes bounds an image reference: a repository (255) with a tag (128)
// or a digest fits well within it.
const maxImageBytes = 512

// ValidImage reports whether s can be an image reference: printable ASCII
// without spaces, of a sane length. The API server and the runtime judge the
// rest.
func ValidImage(s string) bool {
	if s == "" || len(s) > maxImageBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// PodSpecPath returns where the pod spec of an object of gvr is, for the types
// whose container images can be changed. Jobs are not among them: their
// template is immutable.
func PodSpecPath(gvr GVR) ([]string, bool) {
	switch {
	case gvr.Group == "" && gvr.Resource == "pods":
		return []string{"spec"}, true
	case gvr.Group == "apps":
		switch gvr.Resource {
		case "deployments", "statefulsets", "daemonsets", "replicasets":
			return []string{"spec", "template", "spec"}, true
		}
	case IsCronJobs(gvr):
		return []string{"spec", "jobTemplate", "spec", "template", "spec"}, true
	}
	return nil, false
}

// ErrUnknownContainer names a container the object does not have.
var ErrUnknownContainer = errors.New("no such container")

// ImagePatch is a JSON patch that sets the image of the named containers of
// obj. Each replace is guarded by a test of the container's name at that
// position, so a list that changed in between is refused by the API server
// instead of updating the wrong container.
func ImagePatch(obj Object, specPath []string, changes []ImageChange) ([]byte, error) {
	spec, ok := nested(obj, specPath...)
	if !ok {
		return nil, fmt.Errorf("%w: the object has no pod spec", ErrUnknownContainer)
	}
	var ops []map[string]any
	for _, ch := range changes {
		field := "containers"
		if ch.Init {
			field = "initContainers"
		}
		list, _ := spec[field].([]any)
		at := -1
		for i, e := range list {
			if m, _ := e.(map[string]any); m["name"] == ch.Name {
				at = i
				break
			}
		}
		if at < 0 {
			return nil, fmt.Errorf("%w: %s %q", ErrUnknownContainer, strings.TrimSuffix(field, "s"), ch.Name)
		}
		p := "/" + strings.Join(specPath, "/") + "/" + field + "/" + strconv.Itoa(at)
		ops = append(ops,
			map[string]any{"op": "test", "path": p + "/name", "value": ch.Name},
			map[string]any{"op": "replace", "path": p + "/image", "value": ch.Image})
	}
	return json.Marshal(ops)
}

// SetImages sends the patch ImagePatch made.
func (c *Client) SetImages(ctx context.Context, gvr GVR, ns, name string, patch []byte) error {
	return c.patch(ctx, gvr, ns, name, jsonPatch, patch)
}

// nested walks maps by key.
func nested(obj map[string]any, path ...string) (map[string]any, bool) {
	cur := obj
	for _, k := range path {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}
