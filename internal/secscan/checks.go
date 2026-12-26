package secscan

import (
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var dangerousCaps = map[string]bool{
	"ALL": true, "SYS_ADMIN": true, "NET_ADMIN": true, "SYS_MODULE": true, "SYS_PTRACE": true,
	"SYS_RAWIO": true, "SYS_BOOT": true, "DAC_READ_SEARCH": true, "DAC_OVERRIDE": true,
	"BPF": true, "PERFMON": true, "NET_RAW": true, "SYS_TIME": true, "MKNOD": true,
}

type checkRunner struct {
	now            time.Time
	inv            *inventory
	findings       []Finding
	strongSubjects map[subject]bool
}

func (r *checkRunner) add(rule string, cat Category, severity Severity, exposed Exposure, ref ObjectRef, c, detail, title, evidence string) {
	f := newFinding(rule, cat, configSeverity(severity, exposed), exposed, ref, detail, r.now)
	f.Container, f.Title = c, title
	if evidence != "" {
		f.Evidence = []string{evidence}
	}
	r.findings = append(r.findings, f)
}

func (r *checkRunner) workload(w workload, exposed Exposure) {
	add := func(rule string, severity Severity, c, detail, title, evidence string) {
		r.add(rule, CategoryConfig, severity, exposed, w.ref, c, detail, title, evidence)
	}
	p := w.spec
	for _, flag := range []struct {
		set         bool
		name, label string
	}{
		{p.HostNetwork, "host-network", "hostNetwork"},
		{p.HostPID, "host-pid", "hostPID"},
		{p.HostIPC, "host-ipc", "hostIPC"},
	} {
		if flag.set {
			add(flag.name, Medium, "", "", "Workload shares a host namespace", flag.label+" is enabled.")
		}
	}
	for _, v := range p.Volumes {
		if v.HostPath != nil {
			add("host-path", Medium, "", "", "Workload mounts a host path", "A hostPath volume is configured.")
			break
		}
	}
	p.forContainers(func(c container) {
		s := c.SecurityContext
		if yes(s.Privileged) {
			add("privileged", High, c.Name, c.Name, "Privileged container", "privileged is enabled.")
		}
		if s.Capabilities != nil {
			for _, cap := range s.Capabilities.Add {
				cap = strings.ToUpper(strings.TrimPrefix(cap, "CAP_"))
				if dangerousCaps[cap] {
					add("dangerous-capability", Medium, c.Name, c.Name+"/"+cap, "Container adds a powerful capability", cap+" is added.")
				}
			}
		}
		user, nonRoot := s.RunAsUser, s.RunAsNonRoot
		if user == nil {
			user = p.SecurityContext.RunAsUser
		}
		if nonRoot == nil {
			nonRoot = p.SecurityContext.RunAsNonRoot
		}
		if user != nil && *user == 0 || user == nil && !yes(nonRoot) {
			evidence := "The pod and container settings do not require a non-root user."
			if user != nil {
				evidence = "runAsUser is set to 0."
			}
			add("run-as-root", Low, c.Name, c.Name, "Container can run as root", evidence)
		}
		if s.AllowPrivilegeEscalation == nil || *s.AllowPrivilegeEscalation {
			add("privilege-escalation", Low, c.Name, c.Name, "Container allows privilege escalation", "allowPrivilegeEscalation defaults to true or is enabled.")
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil {
				continue
			}
			if looksCredential(e.Name, e.Value) {
				add("hardcoded-credential", Medium, c.Name, c.Name+"/"+e.Name, "Credential set in a container environment variable", "Environment key "+e.Name+".")
			}
			if e.Name == "SPRING_APPLICATION_JSON" {
				for key, value := range configJSON(e.Value) {
					if looksCredential(key, value) {
						add("hardcoded-credential", Medium, c.Name, c.Name+"/"+e.Name+"/"+key,
							"Credential set in a container environment variable", "Key "+key+" in environment entry "+e.Name+".")
					}
				}
			}
		}
	})
	if r.inv.networkPoliciesRead && exposed == ExposurePublic && !r.inv.netPolicies[w.ref.Namespace] {
		add("no-network-policy", Medium, "", "", "Public workload is in a namespace without NetworkPolicy", "No NetworkPolicy was found in the workload namespace.")
	}
	accountName := p.ServiceAccountName
	if accountName == "" {
		accountName = "default"
	}
	if r.accountStrong(w.ref.Namespace, accountName) && tokenMounted(p, r.inv.accounts[namespaced{w.ref.Namespace, accountName}]) {
		r.add("strong-account-token", CategoryAccess, Medium, exposed, w.ref, "", accountName,
			"Workload mounts a token for a powerful ServiceAccount", "ServiceAccount "+accountName+" has strong rights and its token is mounted.")
	}
}

func tokenMounted(p *podSpec, a account) bool {
	for _, v := range p.Volumes {
		if v.Projected == nil {
			continue
		}
		for _, s := range v.Projected.Sources {
			if s.ServiceAccountToken != nil {
				return true
			}
		}
	}
	auto := p.AutomountServiceAccountToken
	if auto == nil {
		auto = a.AutomountServiceAccountToken
	}
	return auto == nil || *auto
}

func (r *checkRunner) accountStrong(ns, name string) bool {
	for _, s := range []subject{
		{Kind: "ServiceAccount", Namespace: ns, Name: name},
		{Kind: "User", Name: "system:serviceaccount:" + ns + ":" + name},
		{Kind: "Group", Name: "system:serviceaccounts:" + ns},
		{Kind: "Group", Name: "system:serviceaccounts"},
		{Kind: "Group", Name: "system:authenticated"},
	} {
		if r.strongSubjects[s] {
			return true
		}
	}
	return false
}

func (r *checkRunner) access() {
	r.strongSubjects = make(map[subject]bool)
	for _, b := range r.inv.bindings {
		ns := b.Metadata.Namespace
		kind := "RoleBinding"
		if ns == "" {
			kind = "ClusterRoleBinding"
		}
		ref := object("rbac.authorization.k8s.io", kind, b.Metadata)
		roleRef := ObjectRef{Group: ref.Group, Kind: b.RoleRef.Kind, Name: b.RoleRef.Name}
		if roleRef.Kind == "Role" {
			roleRef.Namespace = ns
		}
		role, found := r.inv.roles[roleRef]
		admin := roleRef.Kind == "ClusterRole" && roleRef.Name == "cluster-admin"
		wild, strong, discovery := permissionTraits(role.Rules)
		if !found && !admin {
			appendGap(&r.inv.gaps, CategoryAccess, "role_missing", "A binding refers to a role the scan could not read.", &ref)
		}
		for _, s := range b.Subjects {
			if s.Kind == "ServiceAccount" && s.Namespace == "" {
				s.Namespace = ns
			}
			if admin || strong {
				r.strongSubjects[s] = true
			}
			detail := s.Kind + "/" + s.Namespace + "/" + s.Name
			evidence := "Subject " + s.Kind + " " + s.Name + " is bound to " + roleRef.Kind + " " + roleRef.Name + "."
			if defaultBinding(ref, roleRef, s) {
				continue
			}
			if admin {
				r.add("cluster-admin-binding", CategoryAccess, High, ExposureNone, ref, "", detail, "Subject is bound to cluster-admin", evidence)
			} else if wild {
				r.add("wildcard-binding", CategoryAccess, Medium, ExposureNone, ref, "", detail, "Subject has wildcard permissions", evidence)
			}
			broad := s.Kind == "User" && s.Name == "system:anonymous" || s.Kind == "Group" &&
				(s.Name == "system:authenticated" || s.Name == "system:unauthenticated")
			if broad && (admin || (found && !discovery)) {
				r.add("broad-subject-binding", CategoryAccess, High, ExposureNone, ref, "", detail, "Broad identity has permissions beyond discovery", evidence)
			}
		}
	}
}

// defaultBinding recognises the bindings that Kubernetes and kubeadm make on
// every cluster. They are the same everywhere and must stay, so they are no
// finding; any other subject or role in a binding of the same name still is.
func defaultBinding(ref, role ObjectRef, s subject) bool {
	switch ref.Kind + "/" + ref.Namespace + "/" + ref.Name {
	case "ClusterRoleBinding//cluster-admin":
		return role.Name == "cluster-admin" && s.Kind == "Group" && s.Name == "system:masters"
	case "ClusterRoleBinding//kubeadm:cluster-admins":
		return role.Name == "cluster-admin" && s.Kind == "Group" && s.Name == "kubeadm:cluster-admins"
	case "RoleBinding/kube-public/kubeadm:bootstrap-signer-clusterinfo":
		return role.Kind == "Role" && role.Name == ref.Name && s.Kind == "User" && s.Name == "system:anonymous"
	}
	// The control plane: its own users and the controllers in kube-system.
	return strings.HasPrefix(ref.Name, "system:") && role.Name == ref.Name &&
		(s.Kind == "User" && strings.HasPrefix(s.Name, "system:kube-") || s.Kind == "ServiceAccount" && s.Namespace == "kube-system")
}

func permissionTraits(rules []policyRule) (wild, strong, discovery bool) {
	discovery = true
	for _, r := range rules {
		wild = wild || slices.Contains(r.Resources, "*") || slices.Contains(r.Verbs, "*") ||
			slices.Contains(r.APIGroups, "*") || slices.Contains(r.NonResourceURLs, "*")
		if slices.Contains(r.Resources, "*") || slices.Contains(r.Verbs, "*") ||
			(slices.Contains(r.Resources, "secrets") && (slices.Contains(r.Verbs, "get") || slices.Contains(r.Verbs, "list") || slices.Contains(r.Verbs, "watch"))) ||
			slices.Contains(r.Verbs, "bind") || slices.Contains(r.Verbs, "escalate") || slices.Contains(r.Verbs, "impersonate") ||
			(slices.Contains(r.Resources, "pods/exec") && slices.Contains(r.Verbs, "create")) {
			strong = true
		}
		for _, nonResource := range r.NonResourceURLs {
			switch nonResource {
			case "/api", "/api/*", "/apis", "/apis/*", "/healthz", "/livez", "/readyz", "/version", "/version/", "/openapi", "/openapi/*", "/.well-known/openid-configuration", "/openid/v1/jwks":
			default:
				discovery = false
			}
		}
		if len(r.NonResourceURLs) > 0 && slices.ContainsFunc(r.Verbs, func(v string) bool { return v != "get" }) {
			discovery = false
		}
		for _, resource := range r.Resources {
			switch resource {
			case "selfsubjectaccessreviews", "selfsubjectrulesreviews", "selfsubjectreviews":
				if slices.ContainsFunc(r.Verbs, func(v string) bool { return v != "create" }) {
					discovery = false
				}
			default:
				discovery = false
			}
		}
	}
	return
}

var credentialKey = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,160}$`)
var credentialName = regexp.MustCompile(`(?i)(^|[._-])(?:password|passwd|pass|pwd|secret|secretkey|secret[._-]key|token|apikey|api[._-]key|clientsecret|client[._-]secret|privatekey|private[._-]key|accesskey|access[._-]key)$`)

func looksCredential(key, value string) bool {
	keyLower := strings.ToLower(key)
	v := strings.TrimSpace(value)
	if !credentialKey.MatchString(key) || strings.HasSuffix(keyLower, "_file") ||
		strings.HasSuffix(keyLower, "-file") || strings.HasSuffix(keyLower, ".file") ||
		v == "" || strings.Contains(v, "${") || strings.Contains(v, "$(") ||
		strings.EqualFold(v, "true") || strings.EqualFold(v, "false") {
		return false
	}
	if credentialName.MatchString(key) {
		return true
	}
	if strings.HasSuffix(keyLower, "url") || strings.HasSuffix(keyLower, "uri") {
		u, err := url.Parse(strings.TrimPrefix(v, "jdbc:"))
		if err == nil && u.Host != "" && u.User != nil {
			password, ok := u.User.Password()
			return ok && password != ""
		}
	}
	return false
}

func configJSON(value string) map[string]string {
	var doc map[string]any
	if json.Unmarshal([]byte(value), &doc) != nil {
		return nil
	}
	out := make(map[string]string)
	flattenSpring("", doc, out)
	return out
}

func (r *checkRunner) configMap(ref ObjectRef, cm *configMap, exposed Exposure) {
	if cm == nil {
		return
	}
	add := func(key, file string) {
		evidence := "ConfigMap key " + key + "."
		if file != "" {
			evidence = "Key " + key + " in ConfigMap entry " + file + "."
		}
		r.add("hardcoded-credential", CategoryConfig, Medium, exposed, ref, "", file+"/"+key, "Credential stored in a ConfigMap", evidence)
	}
	for _, key := range slices.Sorted(maps.Keys(cm.Data)) {
		value := cm.Data[key]
		if looksCredential(key, value) {
			add(key, "")
			continue
		}
		if !credentialKey.MatchString(key) {
			continue
		}
		_, ext, _ := strings.Cut(strings.ToLower(key), ".")
		if n := strings.LastIndexByte(ext, '.'); n >= 0 {
			ext = ext[n+1:]
		}
		if ext == "json" || key == "SPRING_APPLICATION_JSON" {
			for k, v := range configJSON(value) {
				if looksCredential(k, v) {
					add(k, key)
				}
			}
			continue
		}
		if ext != "yml" && ext != "yaml" && ext != "properties" {
			continue
		}
		docs, ok := parseSpringFile("."+ext, value)
		if !ok {
			appendGap(&r.inv.gaps, CategoryConfig, "config_unreadable", "A referenced ConfigMap entry could not be parsed.", &ref)
		}
		for _, doc := range docs {
			for k, v := range doc {
				if looksCredential(k, v) {
					add(k, key)
				}
			}
		}
	}
}
