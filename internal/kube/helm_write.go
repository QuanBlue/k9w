package kube

// Helm releases, write side: rollback and uninstall, done natively (ADR 0007).
// The Helm SDK is not linked in: it would double the binary and the idle
// memory. What this does, in the order Helm does it:
//
//   - rollback: writes revision N+1 as a copy of the target revision (status
//     pending-rollback), updates every resource of the target manifest (JSON
//     merge patch, created when missing), deletes resources the current
//     manifest has and the target lacks, then marks N+1 deployed and the
//     previously deployed revisions superseded.
//   - uninstall: marks the latest revision uninstalling, deletes the
//     resources of its manifest in Helm's uninstall order (except those with
//     the annotation helm.sh/resource-policy: keep), then deletes every
//     revision Secret.
//
// Not done: hooks, waiting for readiness, strategic or 3-way merge, CRD
// handling beyond ordinary resources, history pruning (--history-max).
// Every request carries the user's identity, so Kubernetes RBAC decides.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// installOrder is Helm's resource ordering (pkg/releaseutil/kind_sorter.go).
var installOrder = []string{
	"Namespace", "NetworkPolicy", "ResourceQuota", "LimitRange", "PodSecurityPolicy", "PodDisruptionBudget",
	"ServiceAccount", "Secret", "SecretList", "ConfigMap", "StorageClass", "PersistentVolume", "PersistentVolumeClaim",
	"CustomResourceDefinition", "ClusterRole", "ClusterRoleList", "ClusterRoleBinding", "ClusterRoleBindingList",
	"Role", "RoleList", "RoleBinding", "RoleBindingList", "Service", "DaemonSet", "Pod", "ReplicationController",
	"ReplicaSet", "Deployment", "HorizontalPodAutoscaler", "StatefulSet", "Job", "CronJob", "IngressClass", "Ingress", "APIService",
}

func kindRank(kind string) int {
	if i := slices.Index(installOrder, kind); i >= 0 {
		return i
	}
	return len(installOrder) // unknown kinds come last on install, first on uninstall
}

const keepPolicy = "helm.sh/resource-policy"

// manifestObj is one resource of a release manifest, resolved against discovery.
type manifestObj struct {
	obj        Object
	kind       string
	name, ns   string
	gvr        GVR
	namespaced bool
	known      bool // discovery knows the kind
}

func (m manifestObj) key() string {
	return m.gvr.Group + "|" + m.kind + "|" + m.ns + "|" + m.name
}

func (m manifestObj) keep() bool {
	meta, _ := m.obj["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	v, _ := ann[keepPolicy].(string)
	return strings.EqualFold(strings.TrimSpace(v), "keep")
}

func opError(code int, reason, format string, a ...any) error {
	return &StatusError{Code: code, Reason: reason, Message: fmt.Sprintf(format, a...)}
}

// ObjectGuard decides on one object a Helm operation is about to write or
// delete. It returns the refusal message, or "" when the object is allowed.
type ObjectGuard func(gvr GVR, ns, name string) string

// GuardError is returned when the guard refuses an object of a manifest; no
// write was made.
type GuardError struct{ Message string }

func (e *GuardError) Error() string { return e.Message }

// checkManifests runs guard over every object of the manifests, before any
// write: a release revision is data the user could have written, so what it
// names is not trusted just because the release is allowed.
func (c *Client) checkManifests(ctx context.Context, relNS string, guard ObjectGuard, manifests ...string) error {
	if guard == nil {
		return nil
	}
	for _, mf := range manifests {
		objs, err := c.parseManifest(ctx, mf, relNS)
		if err != nil {
			return err
		}
		if err := checkObjects(objs, guard); err != nil {
			return err
		}
	}
	return nil
}

func checkObjects(objs []manifestObj, guard ObjectGuard) error {
	if guard == nil {
		return nil
	}
	for _, o := range objs {
		if msg := guard(o.gvr, o.ns, o.name); msg != "" {
			return &GuardError{Message: msg}
		}
	}
	return nil
}

// parseManifest splits and resolves a release manifest. relNS is the default
// namespace of namespaced resources.
func (c *Client) parseManifest(ctx context.Context, manifest, relNS string) ([]manifestObj, error) {
	res, err := c.Resources(ctx)
	if err != nil {
		return nil, err
	}
	var out []manifestObj
	var add func(o Object) error
	add = func(o Object) error {
		kind, _ := o["kind"].(string)
		av, _ := o["apiVersion"].(string)
		if kind == "" || av == "" {
			return opError(http.StatusUnprocessableEntity, "Invalid", "a manifest document has no kind or apiVersion")
		}
		if items, ok := o["items"].([]any); ok && kind == "List" {
			for _, it := range items {
				m, ok := it.(map[string]any)
				if !ok {
					return opError(http.StatusUnprocessableEntity, "Invalid", "a List in the manifest has an item that is not an object")
				}
				if err := add(m); err != nil {
					return err
				}
			}
			return nil
		}
		meta, _ := o["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		ns, _ := meta["namespace"].(string)
		group, version := "", av
		if g, v, ok := strings.Cut(av, "/"); ok {
			group, version = g, v
		}
		if !ValidName(name) || (ns != "" && !ValidNamespace(ns)) {
			return opError(http.StatusUnprocessableEntity, "Invalid", "the manifest has a %s with an invalid name or namespace", kind)
		}
		if (group != "" && !reGroup.MatchString(group)) || !reName.MatchString(version) {
			return opError(http.StatusUnprocessableEntity, "Invalid", "the manifest has a %s with an invalid apiVersion", kind)
		}
		m := manifestObj{obj: o, kind: kind, name: name, ns: ns}
		for _, r := range res {
			if r.Group == group && r.Kind == kind {
				m.gvr = GVR{Group: group, Version: version, Resource: r.Resource}
				m.namespaced, m.known = r.Namespaced, true
				break
			}
		}
		if m.known {
			if !m.namespaced {
				m.ns = ""
			} else if m.ns == "" {
				m.ns = relNS
			}
		} else if m.ns == "" {
			m.ns = relNS
		}
		out = append(out, m)
		return nil
	}
	for _, doc := range reManifestSep.Split(manifest, -1) {
		if strings.TrimSpace(stripComments(doc)) == "" {
			continue
		}
		j, err := yaml.YAMLToJSON([]byte(doc))
		if err != nil {
			return nil, opError(http.StatusUnprocessableEntity, "Invalid", "the release manifest is not valid YAML")
		}
		var o Object
		dec := json.NewDecoder(bytes.NewReader(j))
		dec.UseNumber()
		if err := dec.Decode(&o); err != nil || o == nil {
			continue // an empty document
		}
		if err := add(o); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func stripComments(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			b.WriteString(t + "\n")
		}
	}
	return b.String()
}

// withDeletes is the JSON merge patch that turns old into new: every field of
// new, and null for each field only old has. Lists are replaced whole.
func withDeletes(old, cur any) any {
	om, ok1 := old.(map[string]any)
	nm, ok2 := cur.(map[string]any)
	if !ok1 || !ok2 {
		return cur
	}
	out := make(map[string]any, len(nm)+len(om))
	for k, v := range nm {
		out[k] = withDeletes(om[k], v)
	}
	for k := range om {
		if _, ok := nm[k]; !ok {
			out[k] = nil
		}
	}
	return out
}

func (c *Client) sendJSON(ctx context.Context, method string, path []string, q url.Values, contentType string, body any) (Object, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.sendObject(ctx, method, path, q, contentType, b)
}

func isStatus(err error, code int) bool {
	se, ok := AsStatus(err)
	return ok && se.Code == code
}

func (m manifestObj) describe() string {
	if m.ns != "" {
		return m.kind + " " + m.ns + "/" + m.name
	}
	return m.kind + " " + m.name
}

// updateResource brings one live resource to new, as a merge patch against the
// old manifest's version of it, creating it when it is missing.
func (c *Client) updateResource(ctx context.Context, cur manifestObj, old *manifestObj) error {
	if !cur.known {
		return opError(http.StatusUnprocessableEntity, "Invalid", "the cluster has no resource for %s (apiVersion %v)", cur.kind, cur.obj["apiVersion"])
	}
	path := append(cur.gvr.path(cur.ns), cur.name)
	if old != nil {
		_, err := c.sendJSON(ctx, http.MethodPatch, path, url.Values{"fieldManager": {FieldManager}}, "application/merge-patch+json", withDeletes(old.obj, cur.obj))
		if err == nil || !isStatus(err, http.StatusNotFound) {
			return wrapOp("updating "+cur.describe(), err)
		}
	}
	_, err := c.sendJSON(ctx, http.MethodPost, cur.gvr.path(cur.ns), url.Values{"fieldManager": {FieldManager}}, "application/json", cur.obj)
	return wrapOp("creating "+cur.describe(), err)
}

// wrapOp prefixes the message of a Kubernetes error with what was being done,
// keeping its status.
func wrapOp(what string, err error) error {
	if err == nil {
		return nil
	}
	// A write whose outcome is unknown stays so (a gateway status included).
	if errors.Is(err, ErrOutcomeUnknown) {
		return fmt.Errorf("%s: %w", what, err)
	}
	if se, ok := AsStatus(err); ok {
		c := *se
		c.Message = what + ": " + se.Message
		return &c
	}
	return fmt.Errorf("%s: %w", what, err)
}

func (c *Client) deleteResource(ctx context.Context, m manifestObj) error {
	if !m.known {
		return nil // the kind is gone from the cluster, so are its objects
	}
	err := c.Delete(ctx, m.gvr, m.ns, m.name, nil, "")
	if isStatus(err, http.StatusNotFound) {
		return nil
	}
	return wrapOp("deleting "+m.describe(), err)
}

// ---- revision Secrets ----

// helmRev is a revision loaded for rewriting: the Secret as generic JSON and
// the release JSON with every field kept as it was.
type helmRev struct {
	secret Object
	raw    map[string]json.RawMessage
	doc    releaseDoc
}

func strAt(o Object, path ...string) string {
	var cur any = o
	for _, p := range path {
		m, _ := cur.(map[string]any)
		cur = m[p]
	}
	s, _ := cur.(string)
	return s
}

func (c *Client) loadRev(ctx context.Context, ns, name string, version int) (*helmRev, error) {
	obj, err := c.GetObject(ctx, secretsGVR, ns, releaseSecretName(name, version))
	if err != nil {
		if isStatus(err, http.StatusNotFound) {
			return nil, opError(http.StatusNotFound, "NotFound", "revision %d of release %q not found in namespace %q", version, name, ns)
		}
		return nil, forbiddenHint(err)
	}
	j, err := decodeReleaseJSON(strAt(obj, "data", "release"))
	if err != nil {
		return nil, opError(http.StatusUnprocessableEntity, "Invalid", "cannot decode revision %d: %v", version, err)
	}
	r := &helmRev{secret: obj}
	if err := json.Unmarshal(j, &r.raw); err != nil {
		return nil, opError(http.StatusUnprocessableEntity, "Invalid", "cannot decode revision %d: invalid JSON", version)
	}
	if err := json.Unmarshal(j, &r.doc); err != nil {
		return nil, opError(http.StatusUnprocessableEntity, "Invalid", "cannot decode revision %d: invalid JSON", version)
	}
	return r, nil
}

// setInfo rewrites fields of the release's info object.
func (r *helmRev) setInfo(fields map[string]any) error {
	info := map[string]json.RawMessage{}
	if b, ok := r.raw["info"]; ok {
		if err := json.Unmarshal(b, &info); err != nil {
			return err
		}
	}
	for k, v := range fields {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		info[k] = b
	}
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	r.raw["info"] = b
	return nil
}

func (r *helmRev) payload() (string, error) {
	j, err := json.Marshal(r.raw)
	if err != nil {
		return "", err
	}
	// data values are base64 of Helm's own base64 string.
	return base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON(j))), nil
}

func helmTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// helmLabels are the Secret labels Helm's driver writes.
func helmLabels(name, status string, version int, created time.Time) map[string]any {
	return map[string]any{
		"name": name, "owner": "helm", "status": status, "version": strconv.Itoa(version),
		"createdAt": strconv.FormatInt(created.Unix(), 10),
	}
}

// setStatus stores a new status (and description) on a revision: label and
// payload, written with an update, as Helm does.
func (c *Client) setStatus(ctx context.Context, ns, name string, version int, status, description string, deleted bool) error {
	r, err := c.loadRev(ctx, ns, name, version)
	if err != nil {
		return err
	}
	fields := map[string]any{"status": status}
	if description != "" {
		fields["description"] = description
	}
	if deleted {
		fields["deleted"] = helmTime(time.Now())
	}
	if err := r.setInfo(fields); err != nil {
		return err
	}
	data, err := r.payload()
	if err != nil {
		return err
	}
	meta, _ := r.secret["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
		meta["labels"] = labels
	}
	labels["status"] = status
	labels["modifiedAt"] = strconv.FormatInt(time.Now().Unix(), 10)
	r.secret["data"] = map[string]any{"release": data}
	_, err = c.sendJSON(ctx, http.MethodPut, append(secretsGVR.path(ns), releaseSecretName(name, version)), nil, "application/json", r.secret)
	return forbiddenHint(err)
}

func busy(status string) bool {
	return strings.HasPrefix(status, "pending-") || status == "uninstalling"
}

// HelmRollback makes a new revision from revision target and applies it. It
// returns the new revision number.
func (c *Client) HelmRollback(ctx context.Context, ns, name string, target int, guard ObjectGuard) (int, error) {
	metas, _, err := c.listRevisionMeta(ctx, ns, name)
	if err != nil {
		return 0, err
	}
	if len(metas) == 0 {
		return 0, releaseNotFound(ns, name)
	}
	last := latestRevisions(metas)[0]
	if busy(last.status) {
		return 0, opError(http.StatusConflict, "ReleaseBusy", "another operation (%s) is in progress for release %q", last.status, name)
	}
	if target < 1 {
		return 0, &StatusError{Code: http.StatusBadRequest, Reason: "BadRequest", Message: "revision must be 1 or more"}
	}
	tgt, err := c.loadRev(ctx, ns, name, target)
	if err != nil {
		return 0, err
	}
	cur, err := c.loadRev(ctx, ns, name, last.version)
	if err != nil {
		return 0, err
	}
	// Nothing is written before every object of both manifests is allowed.
	if err := c.checkManifests(ctx, ns, guard, cur.doc.Manifest, tgt.doc.Manifest); err != nil {
		return 0, err
	}
	newVer := last.version + 1
	now := time.Now()
	desc := fmt.Sprintf("Rollback to %d", target)

	nr := &helmRev{raw: cloneRaw(tgt.raw)}
	nr.raw["version"] = json.RawMessage(strconv.Itoa(newVer))
	first := firstDeployed(cur)
	if err := nr.setInfo(map[string]any{"status": "pending-rollback", "description": desc, "last_deployed": helmTime(now), "first_deployed": first}); err != nil {
		return 0, err
	}
	data, err := nr.payload()
	if err != nil {
		return 0, err
	}
	body := Object{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": releaseSecretName(name, newVer), "namespace": ns, "labels": helmLabels(name, "pending-rollback", newVer, now)},
		"type":     helmSecretType,
		"data":     map[string]any{"release": data},
	}
	if _, err := c.sendJSON(ctx, http.MethodPost, secretsGVR.path(ns), nil, "application/json", body); err != nil {
		if isStatus(err, http.StatusConflict) {
			return 0, opError(http.StatusConflict, "ReleaseBusy", "revision %d of release %q already exists: another operation is running", newVer, name)
		}
		return 0, forbiddenHint(err)
	}

	applyErr := c.applyRelease(ctx, ns, cur.doc.Manifest, tgt.doc.Manifest)
	// The context may be the reason for the failure; the bookkeeping must still run.
	bk, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if applyErr != nil {
		msg := fmt.Sprintf("Rollback %q failed: %s", name, applyErr)
		if len(msg) > 512 {
			msg = msg[:512]
		}
		_ = c.setStatus(bk, ns, name, newVer, "failed", msg, false)
		return newVer, applyErr
	}
	for _, m := range metas {
		if m.status == "deployed" || m.version == last.version {
			if m.status != "superseded" {
				if err := c.setStatus(bk, ns, name, m.version, "superseded", "", false); err != nil {
					return newVer, err
				}
			}
		}
	}
	if err := c.setStatus(bk, ns, name, newVer, "deployed", desc, false); err != nil {
		return newVer, err
	}
	return newVer, nil
}

func cloneRaw(m map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// firstDeployed returns the first_deployed value of cur, or now.
func firstDeployed(cur *helmRev) string {
	var info struct {
		First string `json:"first_deployed"`
	}
	if b, ok := cur.raw["info"]; ok {
		_ = json.Unmarshal(b, &info)
	}
	if info.First != "" {
		return info.First
	}
	return helmTime(time.Now())
}

// RollbackAccess lists what HelmRollback asks of the API server for the objects
// of a release (the revision Secrets aside), going from the manifest cur to the
// manifest tgt, the same way applyRelease does: patch for an object both have
// (create when it is gone from the cluster), create for one only tgt has, delete
// for one only cur has and does not keep. It writes nothing. relNS is the
// release's namespace.
func (c *Client) RollbackAccess(ctx context.Context, relNS, cur, tgt string) ([]Access, error) {
	olds, err := c.parseManifest(ctx, cur, relNS)
	if err != nil {
		return nil, err
	}
	news, err := c.parseManifest(ctx, tgt, relNS)
	if err != nil {
		return nil, err
	}
	old := map[string]bool{}
	for _, o := range olds {
		old[o.key()] = true
	}
	of := func(verb string, m manifestObj) Access {
		return Access{Verb: verb, Group: m.gvr.Group, Version: m.gvr.Version, Resource: m.gvr.Resource, Namespace: m.ns, Name: m.name}
	}
	var out []Access
	kept := map[string]bool{}
	for _, n := range news {
		kept[n.key()] = true
		if !n.known {
			return nil, opError(http.StatusUnprocessableEntity, "Invalid", "the cluster has no resource for %s", n.kind)
		}
		missing := !old[n.key()]
		if !missing {
			// A read that is refused or fails leaves it at patch.
			_, err := c.GetObject(ctx, n.gvr, n.ns, n.name)
			missing = isStatus(err, http.StatusNotFound)
			if !missing {
				out = append(out, of("patch", n))
				continue
			}
		}
		a := of("create", n)
		a.Name = "" // a create is not limited by resourceNames
		out = append(out, a)
	}
	for _, o := range olds {
		if !kept[o.key()] && !o.keep() && o.known {
			out = append(out, of("delete", o))
		}
	}
	return out, nil
}

// applyRelease updates the cluster from the old manifest to the new one.
func (c *Client) applyRelease(ctx context.Context, ns, oldManifest, newManifest string) error {
	olds, err := c.parseManifest(ctx, oldManifest, ns)
	if err != nil {
		return err
	}
	news, err := c.parseManifest(ctx, newManifest, ns)
	if err != nil {
		return err
	}
	oldBy := map[string]*manifestObj{}
	for i := range olds {
		oldBy[olds[i].key()] = &olds[i]
	}
	newKeys := map[string]bool{}
	slices.SortStableFunc(news, func(a, b manifestObj) int { return kindRank(a.kind) - kindRank(b.kind) })
	for _, n := range news {
		newKeys[n.key()] = true
		if err := c.updateResource(ctx, n, oldBy[n.key()]); err != nil {
			return err
		}
	}
	slices.SortStableFunc(olds, func(a, b manifestObj) int { return kindRank(b.kind) - kindRank(a.kind) })
	for _, o := range olds {
		if newKeys[o.key()] || o.keep() {
			continue
		}
		if err := c.deleteResource(ctx, o); err != nil {
			return err
		}
	}
	return nil
}

// HelmUninstall deletes the resources of the latest revision, then every
// revision Secret.
func (c *Client) HelmUninstall(ctx context.Context, ns, name string, guard ObjectGuard) error {
	metas, _, err := c.listRevisionMeta(ctx, ns, name)
	if err != nil {
		return err
	}
	if len(metas) == 0 {
		return releaseNotFound(ns, name)
	}
	last := latestRevisions(metas)[0]
	if busy(last.status) {
		return opError(http.StatusConflict, "ReleaseBusy", "another operation (%s) is in progress for release %q", last.status, name)
	}
	cur, err := c.loadRev(ctx, ns, name, last.version)
	if err != nil {
		return err
	}
	docs, err := c.parseManifest(ctx, cur.doc.Manifest, ns)
	if err != nil {
		return err
	}
	if err := checkObjects(docs, guard); err != nil {
		return err
	}
	if err := c.setStatus(ctx, ns, name, last.version, "uninstalling", "Deletion in progress (or silently failed)", true); err != nil {
		return err
	}
	slices.SortStableFunc(docs, func(a, b manifestObj) int { return kindRank(b.kind) - kindRank(a.kind) })
	var errs []error
	for _, d := range docs {
		if d.keep() {
			continue
		}
		if err := c.deleteResource(ctx, d); err != nil {
			errs = append(errs, err)
		}
	}
	bk, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if len(errs) > 0 {
		msg := fmt.Sprintf("Uninstall failed: %s", errors.Join(errs...))
		if len(msg) > 512 {
			msg = msg[:512]
		}
		_ = c.setStatus(bk, ns, name, last.version, "failed", msg, false)
		// One deletion with no clear answer makes the whole outcome unknown.
		for _, e := range errs {
			if errors.Is(e, ErrOutcomeUnknown) {
				return fmt.Errorf("uninstall: %w", errors.Join(errs...))
			}
		}
		if se, ok := AsStatus(errs[0]); ok {
			return se
		}
		return opError(http.StatusInternalServerError, "UninstallFailed", "%v", errors.Join(errs...))
	}
	for _, m := range metas {
		err := c.Delete(bk, secretsGVR, ns, m.secret, nil, "")
		if err != nil && !isStatus(err, http.StatusNotFound) {
			return wrapOp("deleting revision "+strconv.Itoa(m.version), forbiddenHint(err))
		}
	}
	return nil
}
