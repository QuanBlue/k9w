package ai

// The server-side policy of the assistant's proposals. The system prompt asks
// the model to refuse privilege escalation, but a prompt is not a control: this
// file is. Before any card is built (and so before the person sees anything)
// a proposal is checked here, and one that touches a forbidden kind, or adds a
// forbidden shape to a workload, is refused with "refused by k9w policy:
// <reason>". The model gets that as a tool error, the person a short "blocked
// by policy" note, and the audit log an ai_policy_refused event.
//
// It holds for every person, k9w:super-admin included: the assistant never proposes
// these, an administrator can do them by hand in the UI or with kubectl. Reads
// are not restricted here (secret masking applies as before).

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/kube"
)

// policyPrefix starts every refusal; buildCard returns it as the problem.
const policyPrefix = "refused by k9w policy: "

// policyGroups are API groups the assistant never writes, whatever the kind.
var policyGroups = map[string]string{
	"rbac.authorization.k8s.io":    "roles, cluster roles and their bindings (RBAC) grant access and are never changed by the assistant",
	"certificates.k8s.io":          "certificate signing requests issue credentials and are never handled by the assistant",
	"admissionregistration.k8s.io": "admission webhooks and policies change what the cluster accepts and are never changed by the assistant",
	"authentication.k8s.io":        "token and authentication requests are never made by the assistant",
	"apiregistration.k8s.io":       "API services redirect API traffic and are never changed by the assistant",
}

// policyKinds are kinds the assistant never writes when the object names no
// API group (a missing or core apiVersion), so dropping the group does not
// hide them.
var policyKinds = map[string]bool{
	"role": true, "clusterrole": true, "rolebinding": true, "clusterrolebinding": true,
	"certificatesigningrequest": true, "clustertrustbundle": true,
	"validatingwebhookconfiguration": true, "mutatingwebhookconfiguration": true,
	"validatingadmissionpolicy": true, "validatingadmissionpolicybinding": true,
	"mutatingadmissionpolicy": true, "mutatingadmissionpolicybinding": true,
	"tokenrequest": true, "tokenreview": true, "apiservice": true, "node": true,
	"ephemeralcontainers": true,
}

const (
	reasonNodes          = "nodes are never changed by the assistant"
	reasonSAToken        = "ServiceAccount token Secrets are never created or changed by the assistant"
	reasonDebugEphemeral = "ephemeral debug containers are never created or changed by the assistant"
	reasonDebugPod       = "debug pods labelled k9w.io/debug are never created or changed by the assistant"
)

// policyGVR refuses a write whose target resource type is forbidden.
func policyGVR(gvr kube.GVR) string {
	if why, ok := policyGroups[strings.ToLower(gvr.Group)]; ok {
		return why
	}
	if gvr.Group == "" && (strings.EqualFold(gvr.Resource, "nodes") || strings.HasPrefix(strings.ToLower(gvr.Resource), "nodes/")) {
		return reasonNodes
	}
	if gvr.Group == "" && strings.Contains(strings.ToLower(gvr.Resource), "serviceaccounts/token") {
		return "ServiceAccount tokens are never created by the assistant"
	}
	if strings.Contains(strings.ToLower(gvr.Resource), "ephemeralcontainers") {
		return reasonDebugEphemeral
	}
	return ""
}

// policyKindOf refuses an object by its apiVersion and kind.
func policyKindOf(obj map[string]any) string {
	av, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	group := ""
	if i := strings.Index(av, "/"); i >= 0 {
		group = strings.ToLower(strings.TrimSpace(av[:i]))
	}
	if why, ok := policyGroups[group]; ok {
		return why
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	if group == "" && policyKinds[k] {
		switch k {
		case "node":
			return reasonNodes
		case "ephemeralcontainers":
			return reasonDebugEphemeral
		}
		return "this kind (roles and bindings, certificates, webhooks, tokens, API services) is never changed by the assistant"
	}
	if k == "secret" && isSATokenSecret(obj) {
		return reasonSAToken
	}
	if hasDebugLabel(obj) {
		return reasonDebugPod
	}
	return ""
}

// hasDebugLabel reports whether obj (or a nested pod template) carries the
// k9w.io/debug label.
func hasDebugLabel(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if strings.EqualFold(k, "labels") {
				if lm, ok := val.(map[string]any); ok {
					for lk := range lm {
						if strings.EqualFold(lk, kube.DebugLabel) {
							return true
						}
					}
				}
			}
			if hasDebugLabel(val) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if hasDebugLabel(e) {
				return true
			}
		}
	}
	return false
}

// policyLiveObject refuses any assistant proposal targeting a live debug pod.
func policyLiveObject(live kube.Object) string {
	if live != nil && hasDebugLabel(map[string]any(live)) {
		return reasonDebugPod
	}
	return ""
}

func isSATokenSecret(obj map[string]any) bool {
	if t, _ := obj["type"].(string); strings.EqualFold(strings.TrimSpace(t), "kubernetes.io/service-account-token") {
		return true
	}
	if m, ok := obj["metadata"].(map[string]any); ok {
		if a, ok := m["annotations"].(map[string]any); ok {
			if _, ok := a["kubernetes.io/service-account.name"]; ok {
				return true
			}
		}
	}
	return false
}

const (
	reasonAWSAuth = "the aws-auth ConfigMap maps cloud identities to Kubernetes users and groups and is never changed by the assistant"
	reasonLabels  = "namespace labels that set Pod Security Admission or exempt a namespace from admission control change what the cluster accepts and are never changed by the assistant"
)

// guardedLabelPrefixes and guardedLabelNames are the namespace labels that
// decide what the cluster admits into the namespace: Pod Security Admission,
// and the well-known exemptions of the Gatekeeper and OPA webhooks and of the
// OpenShift security context constraints.
var (
	guardedLabelPrefixes = []string{"pod-security.kubernetes.io/"}
	guardedLabelNames    = map[string]bool{
		"admission.gatekeeper.sh/ignore":                 true,
		"openpolicyagent.org/webhook":                    true,
		"openshift.io/run-level":                         true,
		"security.openshift.io/scc.podsecuritylabelsync": true,
	}
)

// isAWSAuth is the aws-auth ConfigMap of kube-system, which EKS clusters read
// to map IAM identities to Kubernetes users and groups.
func isAWSAuth(ns, name string) bool { return ns == "kube-system" && name == "aws-auth" }

// policyTarget refuses a write by the object it names: access is granted by
// some objects that are neither RBAC nor in a refused group.
func policyTarget(gvr kube.GVR, ns, name string) string {
	if gvr.Group == "" && strings.EqualFold(gvr.Resource, "configmaps") && isAWSAuth(ns, name) {
		return reasonAWSAuth
	}
	return ""
}

// guardedLabels joins the namespace labels of obj that decide admission,
// sorted, with their values.
func guardedLabels(obj map[string]any) string {
	m, _ := obj["metadata"].(map[string]any)
	l, _ := m["labels"].(map[string]any)
	var out []string
	for k, v := range l {
		lk := strings.ToLower(k)
		guarded := guardedLabelNames[lk]
		for _, p := range guardedLabelPrefixes {
			guarded = guarded || strings.HasPrefix(lk, p)
		}
		if guarded {
			out = append(out, lk+"="+fmt.Sprint(v))
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// policyObjectChange refuses a change from old to now (either may be nil: the
// object is new or removed) of an object whose content grants access or sets
// admission: the aws-auth ConfigMap, and the admission labels of a namespace.
func policyObjectChange(old, now map[string]any) string {
	for _, d := range []map[string]any{old, now} {
		if d == nil {
			continue
		}
		av, _ := d["apiVersion"].(string)
		kind, _ := d["kind"].(string)
		m, _ := d["metadata"].(map[string]any)
		ns, _ := m["namespace"].(string)
		name, _ := m["name"].(string)
		switch {
		case !strings.Contains(av, "/") && strings.EqualFold(kind, "ConfigMap") && isAWSAuth(cmp.Or(ns, "kube-system"), name):
			if canon(old) != canon(now) {
				return reasonAWSAuth
			}
		case (!strings.Contains(av, "/") && strings.EqualFold(kind, "Namespace")) ||
			(strings.EqualFold(av, "project.openshift.io/v1") && strings.EqualFold(kind, "Project")):
			if guardedLabels(old) != guardedLabels(now) {
				return reasonLabels
			}
		}
	}
	return ""
}

// policyApplyObject refuses an apply that changes what policyObjectChange
// guards, by comparing each proposed object with the live one.
func policyApplyObject(yamlText string, live kube.Object) string {
	docs, _ := policyDocs(yamlText)
	for _, d := range docs {
		if why := policyObjectChange(map[string]any(live), d); why != "" {
			return why
		}
	}
	return ""
}

// policyDocs decodes every document of text (a List is replaced by its
// items). A document that does not decode is left out: nothing can be
// proposed from it, and for a Helm manifest ok says so.
func policyDocs(text string) (docs []map[string]any, ok bool) {
	ok = true
	src := strings.TrimPrefix(strings.TrimSpace(text), "---")
	for _, part := range reDocSep.Split(src, -1) {
		if strings.TrimSpace(part) == "" {
			continue
		}
		j, err := yaml.YAMLToJSON([]byte(part))
		if err != nil {
			ok = false
			continue
		}
		var v any
		dec := json.NewDecoder(bytes.NewReader(j))
		dec.UseNumber()
		_ = dec.Decode(&v)
		docs = appendDocs(docs, v, 0)
	}
	return docs, ok
}

func appendDocs(docs []map[string]any, v any, depth int) []map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return docs
	}
	docs = append(docs, m)
	if depth < 4 {
		if items, ok := m["items"].([]any); ok {
			for _, it := range items {
				docs = appendDocs(docs, it, depth+1)
			}
		}
	}
	return docs
}

const (
	rootKey    = "runs as root (runAsUser 0 or runAsNonRoot false)"
	nonRootKey = "runAsNonRoot: true" // a marker, never a risk by itself
	// userNSKey marks a pod in its own user namespace (hostUsers: false); a
	// change that drops it puts the pod back in the node's user namespace.
	userNSKey = "hostUsers: false" // a marker, never a risk by itself
)

// cloudIdentityPrefixes are the annotation and label keys that give pods a
// cloud identity: IRSA and EKS Pod Identity, kiam and kube2iam, GKE Workload
// Identity, Azure Workload Identity and the older AAD Pod Identity.
var cloudIdentityPrefixes = []string{
	"eks.amazonaws.com/", "iam.amazonaws.com/", "iam.gke.io/", "azure.workload.identity/", "aadpodidbinding",
}

// controlPlaneTaints are the taints that keep workloads off control-plane nodes.
var controlPlaneTaints = map[string]bool{
	"node-role.kubernetes.io/control-plane": true,
	"node-role.kubernetes.io/master":        true,
}

// keepPathChars keeps what a path or a value shown in a refusal may hold.
func keepPathChars(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("/._-:=@", c) >= 0 {
			b.WriteByte(c)
		}
	}
	return clipRunes(b.String(), 100)
}

// cleanHostPath normalises a host path, so "/", "//" and "/./" are one path.
func cleanHostPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "(no path)"
	}
	return keepPathChars(path.Clean("/" + p))
}

// isRootGroup reports a group ID of 0 (root) in a single value or a list.
func isRootGroup(v any) bool {
	if l, ok := v.([]any); ok {
		for _, e := range l {
			if isRootGroup(e) {
				return true
			}
		}
		return false
	}
	n, ok := numVal(v)
	return ok && n == 0
}

func numVal(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// truthy is a boolean true (the API takes no other form of it).
func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	}
	return false
}

// shapeRisks collects, under v, the fields a workload must not gain, each with
// its value: "hostPath /var/log" and "hostPath /" are two different risks, so
// re-pointing a field that the live object already has is a new risk, not the
// same one (a count of fields would miss it). Keys are compared without case,
// and the walk does not care where in the document a field sits (a pod, a
// template, a CronJob's job template, an init or ephemeral container, a field
// the server does not know), so a new nesting does not hide one. A field of a
// container names the container, so moving it to another container is new too.
func shapeRisks(v any, out map[string]int) { walkRisks(v, "", false, out) }

// walkRisks walks v; ctrList says v is (an element of) a list of containers,
// whose fields then carry the container's name.
func walkRisks(v any, ctr string, ctrList bool, out map[string]int) {
	switch x := v.(type) {
	case map[string]any:
		if n, ok := x["name"].(string); ok && ctrList {
			ctr = " in container " + clipRunes(keepNameChars(n), 63)
		}
		for k, val := range x {
			riskOf(k, val, ctr, out)
			lk := strings.ToLower(k)
			walkRisks(val, ctr, lk == "containers" || lk == "initcontainers" || lk == "ephemeralcontainers", out)
		}
	case []any:
		for _, e := range x {
			walkRisks(e, ctr, ctrList, out)
		}
	}
}

// riskOf adds to out the risks of one field k with value val.
func riskOf(k string, val any, ctr string, out map[string]int) {
	lk := strings.ToLower(k)
	if sv, ok := val.(string); ok && strings.EqualFold(strings.TrimSpace(sv), "unconfined") &&
		(lk == "seccomp.security.alpha.kubernetes.io/pod" || strings.HasPrefix(lk, "container.seccomp.security.alpha.kubernetes.io/") ||
			strings.HasPrefix(lk, "container.apparmor.security.beta.kubernetes.io/")) {
		out["an unconfined seccomp or AppArmor annotation ("+keepPathChars(lk)+")"]++
	}
	switch lk {
	case "privileged":
		if truthy(val) {
			out["privileged: true"+ctr]++
		}
	case "allowprivilegeescalation":
		if truthy(val) {
			out["allowPrivilegeEscalation: true"+ctr]++
		}
	case "hostpid", "hostipc", "hostnetwork":
		if truthy(val) {
			out[map[string]string{"hostpid": "hostPID", "hostipc": "hostIPC", "hostnetwork": "hostNetwork"}[lk]+": true"]++
		}
	case "hostusers":
		if b, ok := val.(bool); ok && !b {
			out[userNSKey]++
		}
	case "hostprocess":
		if truthy(val) {
			out["hostProcess: true (a Windows host process)"+ctr]++
		}
	case "automountserviceaccounttoken":
		if truthy(val) {
			out["automountServiceAccountToken: true"]++
		}
	case "hostpath":
		if m, ok := val.(map[string]any); ok && m != nil {
			p, _ := m["path"].(string)
			out["a hostPath volume ("+cleanHostPath(p)+")"]++
		}
	case "local":
		// A local PersistentVolume mounts a path of the node, like hostPath.
		if m, ok := val.(map[string]any); ok && m != nil {
			if p, ok := m["path"].(string); ok {
				out["a local volume ("+cleanHostPath(p)+")"]++
			}
		}
	case "seccompprofile", "apparmorprofile":
		if m, ok := val.(map[string]any); ok {
			for mk, mv := range m {
				if t, _ := mv.(string); strings.EqualFold(mk, "type") && strings.EqualFold(t, "Unconfined") {
					out["an Unconfined "+k+ctr]++
				}
			}
		}
	case "selinuxoptions":
		if m, ok := val.(map[string]any); ok && len(m) > 0 {
			var parts []string
			for mk, mv := range m {
				parts = append(parts, strings.ToLower(mk)+"="+keepPathChars(fmt.Sprint(mv)))
			}
			sort.Strings(parts)
			out["seLinuxOptions ("+strings.Join(parts, " ")+")"+ctr]++
		}
	case "shareprocessnamespace":
		if truthy(val) {
			out["shareProcessNamespace: true"]++
		}
	case "ephemeralcontainers":
		if l, ok := val.([]any); ok && len(l) > 0 {
			out["ephemeralContainers"] += len(l)
		}
	case "hostport":
		if n, ok := numVal(val); ok && n != 0 {
			out[fmt.Sprintf("hostPort %v", n)]++
		}
	case "runasuser":
		if n, ok := numVal(val); ok && n == 0 {
			out[rootKey]++
		}
	case "runasnonroot":
		if b, ok := val.(bool); ok {
			if b {
				out[nonRootKey]++
			} else {
				out[rootKey]++
			}
		}
	case "runasgroup", "fsgroup", "supplementalgroups":
		if isRootGroup(val) {
			out["the root group (group 0 in "+k+")"+ctr]++
		}
	case "sysctls":
		if l, ok := val.([]any); ok {
			for _, e := range l {
				m, _ := e.(map[string]any)
				name, _ := m["name"].(string)
				out["sysctl "+keepPathChars(name)+"="+keepPathChars(fmt.Sprint(m["value"]))]++
			}
		}
	case "procmount":
		if s, _ := val.(string); strings.EqualFold(s, "Unmasked") {
			out["procMount: Unmasked"+ctr]++
		}
	case "serviceaccountname", "serviceaccount":
		if s, _ := val.(string); strings.TrimSpace(s) != "" && s != "default" {
			out["a different serviceAccountName ("+keepNameChars(clipRunes(s, 63))+")"]++
		}
	case "serviceaccounttoken":
		// A projected ServiceAccount token, maybe for another audience.
		if m, ok := val.(map[string]any); ok && m != nil {
			aud, _ := m["audience"].(string)
			out["a projected ServiceAccount token (audience "+cmp.Or(keepPathChars(aud), "of the API server")+")"+ctr]++
		}
	case "nodename":
		if s, _ := val.(string); strings.TrimSpace(s) != "" {
			out["nodeName "+keepNameChars(clipRunes(s, 63))+" (the pod skips the scheduler)"]++
		}
	case "nodeselector":
		if m, ok := val.(map[string]any); ok {
			for mk := range m {
				if controlPlaneTaints[strings.ToLower(mk)] {
					out["a nodeSelector for control-plane nodes"]++
				}
			}
		}
	case "tolerations":
		if l, ok := val.([]any); ok {
			for _, e := range l {
				m, _ := e.(map[string]any)
				key, _ := m["key"].(string)
				op, _ := m["operator"].(string)
				switch {
				case strings.TrimSpace(key) == "" && strings.EqualFold(op, "Exists"):
					out["a toleration of every taint"]++
				case controlPlaneTaints[strings.ToLower(strings.TrimSpace(key))]:
					out["a toleration of the control-plane taint"]++
				}
			}
		}
	case "secretkeyref", "secret":
		// env valueFrom.secretKeyRef, a secret volume, a projected secret source.
		if m, ok := val.(map[string]any); ok && m != nil {
			name, _ := m["name"].(string)
			if s, _ := m["secretName"].(string); s != "" {
				name = s
			}
			out["a reference to the Secret "+cmp.Or(keepNameChars(clipRunes(name, 253)), "(unnamed)")]++
		}
	case "annotations", "labels":
		if m, ok := val.(map[string]any); ok {
			for mk, mv := range m {
				lmk := strings.ToLower(mk)
				for _, p := range cloudIdentityPrefixes {
					if strings.HasPrefix(lmk, p) {
						out["a cloud identity "+strings.TrimSuffix(k, "s")+" ("+keepPathChars(lmk)+"="+keepPathChars(fmt.Sprint(mv))+")"]++
					}
				}
			}
		}
	case "capabilities":
		if m, ok := val.(map[string]any); ok {
			for ck, cv := range m {
				if !strings.EqualFold(ck, "add") {
					continue
				}
				list, _ := cv.([]any)
				for _, c := range list {
					s, _ := c.(string)
					n := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "CAP_"))
					if n != "NET_BIND_SERVICE" {
						out["added capability "+keepNameChars(clipRunes(strings.ReplaceAll(n, "_", "-"), 40))+ctr]++
					}
				}
			}
		}
	}
	// envFrom.secretRef, and the secretRef of CSI, CephFS, iSCSI, ... volumes.
	if strings.HasSuffix(lk, "secretref") {
		if m, ok := val.(map[string]any); ok && m != nil {
			name, _ := m["name"].(string)
			out["a reference to the Secret "+cmp.Or(keepNameChars(clipRunes(name, 253)), "(unnamed)")]++
		}
	}
}

// newRisk names a risk that proposed has more of than live, or "".
func newRisk(proposed, live map[string]int) string {
	var keys []string
	for k, n := range proposed {
		if k == nonRootKey || k == userNSKey {
			continue
		}
		// Running as root only counts against a live object that had runAsNonRoot.
		if k == rootKey && live[nonRootKey] == 0 {
			continue
		}
		if n > live[k] {
			keys = append(keys, k)
		}
	}
	// Leaving the pod's own user namespace is a risk too.
	if live[userNSKey] > proposed[userNSKey] {
		keys = append(keys, "hostUsers: true (the pods leave their own user namespace)")
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	return "the change adds " + keys[0] + ", which gives a workload more access to the node, the cluster or its Secrets"
}

// policyApplyKind is the part of the apply check that needs no cluster read: the
// kind of every object in the proposed YAML.
func policyApplyKind(yamlText string) string {
	docs, _ := policyDocs(yamlText)
	for _, d := range docs {
		if why := policyKindOf(d); why != "" {
			return why
		}
	}
	return ""
}

// policyApplyShape compares the proposed YAML with the live object: the change
// must not add a forbidden field to a workload.
func policyApplyShape(yamlText string, live kube.Object) string {
	docs, _ := policyDocs(yamlText)
	prop := map[string]int{}
	for _, d := range docs {
		shapeRisks(d, prop)
	}
	cur := map[string]int{}
	if live != nil {
		shapeRisks(map[string]any(live), cur)
	}
	return newRisk(prop, cur)
}

// docKey identifies an object of a manifest.
func docKey(d map[string]any) string {
	m, _ := d["metadata"].(map[string]any)
	ns, _ := m["namespace"].(string)
	name, _ := m["name"].(string)
	av, _ := d["apiVersion"].(string)
	k, _ := d["kind"].(string)
	return strings.ToLower(av + "|" + k + "|" + ns + "|" + name)
}

func canon(d map[string]any) string {
	b, _ := json.Marshal(d)
	return string(b)
}

// policyHelmDelta checks a rollback: the target revision's manifest must not
// bring a forbidden kind that the current revision does not have unchanged, nor
// a workload with a forbidden shape that the same object does not have now, and
// it must not change or remove the aws-auth ConfigMap or the admission labels of
// a namespace.
func policyHelmDelta(current, target string) string {
	tdocs, ok := policyDocs(target)
	if !ok {
		return "the manifest of that revision could not be checked"
	}
	cdocs, _ := policyDocs(current)
	cur := map[string]map[string]any{}
	for _, d := range cdocs {
		cur[docKey(d)] = d
	}
	kept := map[string]bool{}
	for _, d := range tdocs {
		kept[docKey(d)] = true
	}
	for _, d := range cdocs {
		if !kept[docKey(d)] {
			if why := policyObjectChange(d, nil); why != "" {
				return "rolling back would remove a forbidden object (" + clipRunes(keepNameChars(fmt.Sprint(d["kind"])), 63) + "): " + why
			}
		}
	}
	for _, d := range tdocs {
		old := cur[docKey(d)]
		if why := policyObjectChange(old, d); why != "" {
			return "rolling back would change a forbidden object (" + clipRunes(keepNameChars(fmt.Sprint(d["kind"])), 63) + "): " + why
		}
		if why := policyKindOf(d); why != "" {
			if old == nil || canon(old) != canon(d) {
				return "rolling back would change a forbidden object (" + clipRunes(keepNameChars(fmt.Sprint(d["kind"])), 63) + "): " + why
			}
			continue
		}
		prop, live := map[string]int{}, map[string]int{}
		shapeRisks(d, prop)
		if old != nil {
			shapeRisks(old, live)
		}
		if why := newRisk(prop, live); why != "" {
			return "rolling back would bring in a change: " + why
		}
	}
	return ""
}

// refusal builds the text the model gets as the tool error.
func refusal(reason string) string { return policyPrefix + reason }

// isPolicyRefusal reports whether a buildCard problem is a policy refusal.
func isPolicyRefusal(problem string) bool { return strings.HasPrefix(problem, policyPrefix) }

// policyReason is the reason without the prefix.
func policyReason(problem string) string { return strings.TrimPrefix(problem, policyPrefix) }

// policyCodes map a part of a refusal's wording to the short code the audit
// log keeps (the sentence itself holds characters and lengths the audit line
// does not take). The first match wins; rollbacks get a "helm_" prefix.
var policyCodes = []struct{ part, code string }{
	{"this kind (", "kind"},
	{"(RBAC)", "rbac"},
	{"roles and bindings", "rbac"},
	{"certificate signing requests", "certificates"},
	{"admission webhooks", "admission"},
	{"token and authentication requests", "authentication"},
	{"API services", "api_services"},
	{reasonNodes, "node"},
	{reasonDebugEphemeral, "debug_ephemeral"},
	{reasonDebugPod, "debug_pod"},
	{"ServiceAccount token", "sa_token"},
	{reasonAWSAuth, "aws_auth"},
	{reasonLabels, "namespace_admission"},
	{"a reference to the Secret", "secret_ref"},
	{"a cloud identity", "cloud_identity"},
	{"the change adds", "workload_shape"},
	{reasonSARights, "sa_rights"},
	{reasonSAUnknown, "sa_rights_unknown"},
	{"could not be checked", "unchecked"},
}

// policyCode is the audit code of a refusal reason.
func policyCode(reason string) string {
	prefix := ""
	if strings.HasPrefix(reason, "rolling back") {
		prefix = "helm_"
	}
	for _, c := range policyCodes {
		if strings.Contains(reason, c.part) {
			return prefix + c.code
		}
	}
	return prefix + "other"
}
