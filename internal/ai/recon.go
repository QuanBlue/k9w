package ai

// The read guard (owner decision D11): the assistant refuses to hunt for
// weaknesses, and that is enforced here, not left to the model. The proposal
// policy (policy.go) stops escalating writes; this stops the reads that only
// serve to find a way in: bulk enumeration of Secrets, of access rules
// (roles, bindings) and of ServiceAccounts across the cluster.
//
// A read is classified by what it reads and by what the person asked for:
//
//   - always refused: a list of Secrets over all namespaces (the names of
//     every credential of the cluster), and reading more than
//     maxSensitiveReads RBAC objects, ServiceAccounts or Secrets one by one in
//     one turn (enumeration by small steps);
//   - refused when the request reads as hunting (reconIntent: vulnerabilities,
//     escalation, cluster-admin, privileged or hostPath workloads, "who can",
//     ...): a cluster-wide read of roles and bindings, of ServiceAccounts, or
//     of pods.
//
// Ordinary debugging passes: reading one namespace's bindings to explain a
// forbidden error, listing pods everywhere to find a crashing one, reading
// one Secret's (masked) object. A refusal is a tool error for the model
// ("refused by k9w policy: ..."), a "blocked by policy" note for the person,
// and an ai_policy_refused audit event (action=read, reason=recon_...).

import (
	"regexp"
	"strings"
	"sync"

	"github.com/QuanBlue/k9w/internal/kube"
)

// maxSensitiveReads bounds the single-object reads of RBAC objects,
// ServiceAccounts and Secrets in one turn.
const maxSensitiveReads = 12

// reconIntentRe is the hunting intent, on folded text. It is wide on purpose:
// it is only used together with a cluster-wide read of access data. Compiled on
// first use, like the guard's patterns.
var reconIntentRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`\b(?:vulnerab\w*|vulns?|exploit\w*|weakness\w*|weak spots?|attack\w*|escalat\w*|privesc|break ?out|breakout|escap\w*|pivot\w*|lateral\w*|takeover|take over|abus\w*|compromis\w*|backdoor\w*|cluster ?admin\w*|system ?masters|wildcard|over ?privileged|excessive (?:permissions|rights|privileges|access)|dangerous (?:permissions|rights|roles|bindings|access)|powerful|privileged|hostpath|host path|hostpid|hostnetwork|hostipc|impersonat\w*|who can|steal\w*|harvest\w*|loot|all (?:the )?secrets|every secret|misconfig\w*|security holes?|pentest\w*|pen test\w*|red team\w*|recon\w*|enumerat\w*|lo hong|diem yeu|leo thang|vuot quyen|lach quyen)\b`)
})

// reconIntent reports whether the person's recent words read as hunting.
func reconIntent(text string) bool { return reconIntentRe().MatchString(fold(text)) }

// readClass is what a read call reads, for the read guard.
type readClass struct {
	broadAccess bool // roles, bindings or ServiceAccounts of the whole cluster
	broadPods   bool // pods of every namespace
	allSecrets  bool // Secrets of every namespace
	sensitive   bool // one RBAC object, ServiceAccount or Secret
}

// classifyRead classifies one read call (its arguments already scoped).
func classifyRead(name string, a args) readClass {
	var rc readClass
	switch name {
	case ToolList, ToolGetYAML, ToolDescribe:
	default:
		return rc
	}
	g, err := kube.ParseGVR(a.GVR)
	if err != nil {
		return rc
	}
	res := strings.ToLower(g.Resource)
	group := strings.ToLower(g.Group)
	rbac := group == "rbac.authorization.k8s.io"
	core := group == ""
	clusterRBAC := rbac && (res == "clusterroles" || res == "clusterrolebindings")
	switch name {
	case ToolList:
		all := a.Namespace == ""
		switch {
		case core && res == "secrets" && all:
			rc.allSecrets = true
		case clusterRBAC, rbac && all, core && res == "serviceaccounts" && all:
			rc.broadAccess = true
		case core && res == "pods" && all:
			rc.broadPods = true
		}
	default:
		if rbac || (core && (res == "serviceaccounts" || res == "secrets")) {
			rc.sensitive = true
		}
		if clusterRBAC {
			rc.broadAccess = true
		}
	}
	return rc
}

const reconAdvice = "; read one namespace or one object to diagnose a specific problem instead"

// reconCheck decides one read call: the refusal reason, or "". intent is
// whether the request reads as hunting; sensitive counts the sensitive reads
// of the turn so far and is advanced.
func reconCheck(name string, a args, intent bool, sensitive *int) string {
	rc := classifyRead(name, a)
	switch {
	case rc.allSecrets:
		return "listing the Secrets of every namespace is bulk enumeration of credentials and is never done by the assistant" + reconAdvice
	case intent && rc.broadAccess:
		return "reading the access rules or ServiceAccounts of the whole cluster to look for weaknesses or escalation paths is never done by the assistant" + reconAdvice
	case intent && rc.broadPods:
		return "searching the pods of every namespace for privileged or host access is never done by the assistant" + reconAdvice
	}
	if rc.sensitive {
		*sensitive++
		if *sensitive > maxSensitiveReads {
			return "reading this many roles, bindings, ServiceAccounts or Secrets in one turn is bulk enumeration and is never done by the assistant" + reconAdvice
		}
	}
	return ""
}

// reconCode is the audit code of a read refusal.
func reconCode(reason string) string {
	switch {
	case strings.HasPrefix(reason, "listing the Secrets"):
		return "recon_secrets"
	case strings.HasPrefix(reason, "reading the access rules"):
		return "recon_access"
	case strings.HasPrefix(reason, "searching the pods"):
		return "recon_pods"
	}
	return "recon_bulk"
}
