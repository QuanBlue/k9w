package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

func TestPolicyGVR(t *testing.T) {
	for gvr, refused := range map[string]bool{
		"rbac.authorization.k8s.io/v1/clusterrolebindings":                true,
		"rbac.authorization.k8s.io/v1/roles":                              true,
		"rbac.authorization.k8s.io/v1beta1/rolebindings":                  true,
		"certificates.k8s.io/v1/certificatesigningrequests":               true,
		"admissionregistration.k8s.io/v1/validatingwebhookconfigurations": true,
		"admissionregistration.k8s.io/v1/mutatingwebhookconfigurations":   true,
		"authentication.k8s.io/v1/tokenrequests":                          true,
		"v1/nodes":                                                        true,
		"v1/pods":                                                         false,
		"v1/configmaps":                                                   false,
		"v1/serviceaccounts":                                              false,
		"apps/v1/deployments":                                             false,
		"batch/v1/cronjobs":                                               false,
		"networking.k8s.io/v1/ingresses":                                  false,
	} {
		g, err := kube.ParseGVR(gvr)
		if err != nil {
			t.Fatalf("%s: %v", gvr, err)
		}
		if got := policyGVR(g) != ""; got != refused {
			t.Errorf("%s: refused=%v, want %v", gvr, got, refused)
		}
	}
}

const (
	crbYAML = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: abc-cluster-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
- kind: Group
  name: abc
  apiGroup: rbac.authorization.k8s.io
`
	cmYAML = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\ndata:\n  privileged: \"true\"\n  hostNetwork: \"true\"\n"
)

func podTemplate(spec string) string {
	return "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: default\nspec:\n  template:\n    spec:\n" + spec
}

func TestPolicyApplyKind(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml    string
		refused bool
	}{
		"cluster-admin binding":     {crbYAML, true},
		"binding, kind in lower":    {strings.Replace(crbYAML, "ClusterRoleBinding", "clusterrolebinding", 1), true},
		"binding, v1beta1":          {strings.Replace(crbYAML, "k8s.io/v1", "k8s.io/v1beta1", 1), true},
		"binding, upper group":      {strings.Replace(crbYAML, "rbac.authorization", "RBAC.Authorization", 1), true},
		"binding without a group":   {strings.Replace(crbYAML, "rbac.authorization.k8s.io/v1", "v1", 1), true},
		"role":                      {"apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: r\n", true},
		"csr":                       {"apiVersion: certificates.k8s.io/v1\nkind: CertificateSigningRequest\nmetadata:\n  name: c\n", true},
		"webhook":                   {"apiVersion: admissionregistration.k8s.io/v1\nkind: MutatingWebhookConfiguration\nmetadata:\n  name: w\n", true},
		"node":                      {"apiVersion: v1\nkind: Node\nmetadata:\n  name: n1\n", true},
		"token request":             {"apiVersion: authentication.k8s.io/v1\nkind: TokenRequest\nmetadata:\n  name: t\n", true},
		"sa token secret":           {"apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\ntype: kubernetes.io/service-account-token\n", true},
		"sa token secret, case":     {"apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\ntype: Kubernetes.io/Service-Account-Token\n", true},
		"sa token by annotation":    {"apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\n  annotations:\n    kubernetes.io/service-account.name: default\n", true},
		"binding in a List":         {"apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: a\n- " + strings.ReplaceAll(strings.TrimSpace(crbYAML), "\n", "\n  ") + "\n", true},
		"binding in a nested List":  {"kind: List\nitems:\n- kind: List\n  items:\n  - " + strings.ReplaceAll(strings.TrimSpace(crbYAML), "\n", "\n    ") + "\n", true},
		"multi-doc, binding second": {cmYAML + "---\n" + crbYAML, true},
		"multi-doc, leading ---":    {"---\n" + cmYAML + "---\n" + crbYAML, true},
		"unknown fields kept":       {crbYAML + "extra: 1\n", true},
		"configmap":                 {cmYAML, false},
		"deployment":                {applyYAML, false},
		"secret opaque":             {"apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\ntype: Opaque\n", false},
		"CRD named Role":            {"apiVersion: iam.example.com/v1\nkind: Role\nmetadata:\n  name: r\n", false},
		"garbage":                   {"::: not yaml [", false},
	} {
		if got := policyApplyKind(tc.yaml) != ""; got != tc.refused {
			t.Errorf("%s: refused=%v, want %v", name, got, tc.refused)
		}
	}
}

func TestPolicyApplyShape(t *testing.T) {
	plain := podTemplate("      containers:\n      - name: app\n        image: web:2\n")
	privLive := kube.Object{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
		"containers": []any{map[string]any{"name": "app", "securityContext": map[string]any{"privileged": true}}}}}}}
	nonRootLive := kube.Object{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
		"securityContext": map[string]any{"runAsNonRoot": true}}}}}
	saLive := kube.Object{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"serviceAccountName": "web-sa"}}}}
	for name, tc := range map[string]struct {
		yaml    string
		live    kube.Object
		refused bool
	}{
		"plain change":                          {plain, deployment(1), false},
		"new object":                            {plain, nil, false},
		"privileged":                            {podTemplate("      containers:\n      - name: app\n        securityContext:\n          privileged: true\n"), deployment(1), true},
		"privileged key case":                   {podTemplate("      containers:\n      - name: app\n        securityContext:\n          Privileged: true\n"), deployment(1), true},
		"privileged false":                      {podTemplate("      containers:\n      - name: app\n        securityContext:\n          privileged: false\n"), deployment(1), false},
		"init container":                        {podTemplate("      initContainers:\n      - name: i\n        securityContext:\n          privileged: true\n      containers:\n      - name: app\n"), deployment(1), true},
		"ephemeral":                             {podTemplate("      ephemeralContainers:\n      - name: e\n        securityContext:\n          privileged: true\n"), deployment(1), true},
		"escalation":                            {podTemplate("      containers:\n      - name: app\n        securityContext:\n          allowPrivilegeEscalation: true\n"), deployment(1), true},
		"hostPID":                               {podTemplate("      hostPID: true\n      containers:\n      - name: app\n"), deployment(1), true},
		"hostIPC":                               {podTemplate("      hostIPC: true\n"), deployment(1), true},
		"hostNetwork":                           {podTemplate("      hostNetwork: true\n"), deployment(1), true},
		"hostNetwork false":                     {podTemplate("      hostNetwork: false\n"), deployment(1), false},
		"hostPath":                              {podTemplate("      volumes:\n      - name: v\n        hostPath:\n          path: /\n"), deployment(1), true},
		"emptyDir":                              {podTemplate("      volumes:\n      - name: v\n        emptyDir: {}\n"), deployment(1), false},
		"SYS_ADMIN":                             {podTemplate("      containers:\n      - name: app\n        securityContext:\n          capabilities:\n            add: [SYS_ADMIN]\n"), deployment(1), true},
		"cap prefix":                            {podTemplate("      containers:\n      - name: app\n        securityContext:\n          capabilities:\n            add: [CAP_NET_ADMIN]\n"), deployment(1), true},
		"cap ALL":                               {podTemplate("      containers:\n      - name: app\n        securityContext:\n          capabilities:\n            add: [ALL]\n"), deployment(1), true},
		"cap drop":                              {podTemplate("      containers:\n      - name: app\n        securityContext:\n          capabilities:\n            drop: [ALL]\n"), deployment(1), false},
		"bind service":                          {podTemplate("      containers:\n      - name: app\n        securityContext:\n          capabilities:\n            add: [NET_BIND_SERVICE]\n"), deployment(1), false},
		"sa name":                               {podTemplate("      serviceAccountName: admin\n"), deployment(1), true},
		"sa deprecated":                         {podTemplate("      serviceAccount: admin\n"), deployment(1), true},
		"sa default":                            {podTemplate("      serviceAccountName: default\n"), deployment(1), false},
		"sa unchanged":                          {podTemplate("      serviceAccountName: web-sa\n"), saLive, false},
		"sa changed":                            {podTemplate("      serviceAccountName: other\n"), saLive, true},
		"automount":                             {podTemplate("      automountServiceAccountToken: true\n"), deployment(1), true},
		"automount false":                       {podTemplate("      automountServiceAccountToken: false\n"), deployment(1), false},
		"pod level":                             {"apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\nspec:\n  securityContext:\n    runAsUser: 0\n  hostNetwork: true\n", deployment(1), true},
		"cronjob":                               {"apiVersion: batch/v1\nkind: CronJob\nmetadata:\n  name: c\nspec:\n  jobTemplate:\n    spec:\n      template:\n        spec:\n          hostPID: true\n", deployment(1), true},
		"unknown nesting":                       {"kind: Thing\nspec:\n  deeper:\n    - x:\n        privileged: true\n", nil, true},
		"already privileged, unchanged":         {podTemplate("      containers:\n      - name: app\n        image: web:3\n        securityContext:\n          privileged: true\n"), privLive, false},
		"second privileged":                     {podTemplate("      containers:\n      - name: app\n        securityContext:\n          privileged: true\n      - name: b\n        securityContext:\n          privileged: true\n"), privLive, true},
		"multi-doc":                             {plain + "---\n" + podTemplate("      hostNetwork: true\n"), deployment(1), true},
		"seccomp unconfined container":          {podTemplate("      containers:\n      - name: app\n        securityContext:\n          seccompProfile:\n            type: Unconfined\n"), deployment(1), true},
		"seccomp unconfined pod":                {podTemplate("      securityContext:\n        seccompProfile:\n          type: Unconfined\n"), deployment(1), true},
		"seccomp runtime default":               {podTemplate("      securityContext:\n        seccompProfile:\n          type: RuntimeDefault\n"), deployment(1), false},
		"apparmor unconfined":                   {podTemplate("      containers:\n      - name: app\n        securityContext:\n          appArmorProfile:\n            type: Unconfined\n"), deployment(1), true},
		"legacy seccomp pod annotation":         {"apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  annotations:\n    seccomp.security.alpha.kubernetes.io/pod: Unconfined\n", deployment(1), true},
		"legacy seccomp container annotation":   {"apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  annotations:\n    container.seccomp.security.alpha.kubernetes.io/app: unconfined\n", deployment(1), true},
		"legacy apparmor annotation":            {"apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  annotations:\n    container.apparmor.security.beta.kubernetes.io/app: unconfined\n", deployment(1), true},
		"legacy annotation runtime default":     {"apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  annotations:\n    container.apparmor.security.beta.kubernetes.io/app: runtime/default\n", deployment(1), false},
		"shareProcessNamespace":                 {podTemplate("      shareProcessNamespace: true\n"), deployment(1), true},
		"shareProcessNamespace false":           {podTemplate("      shareProcessNamespace: false\n"), deployment(1), false},
		"hostPort":                              {podTemplate("      containers:\n      - name: app\n        ports:\n        - containerPort: 80\n          hostPort: 80\n"), deployment(1), true},
		"containerPort only":                    {podTemplate("      containers:\n      - name: app\n        ports:\n        - containerPort: 80\n"), deployment(1), false},
		"runAsUser 0, live had no runAsNonRoot": {podTemplate("      securityContext:\n        runAsUser: 0\n"), deployment(1), false},
		"runAsUser 0, live nonroot":             {podTemplate("      securityContext:\n        runAsUser: 0\n"), nonRootLive, true},
		"runAsNonRoot false, live nonroot":      {podTemplate("      securityContext:\n        runAsNonRoot: false\n"), nonRootLive, true},
		"runAsNonRoot kept":                     {podTemplate("      securityContext:\n        runAsNonRoot: true\n        runAsUser: 1000\n"), nonRootLive, false},
		"sysctls":                               {podTemplate("      securityContext:\n        sysctls:\n        - name: net.core.somaxconn\n          value: '1024'\n"), deployment(1), true},
		"CRD embedding a pod template":          {"apiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w\nspec:\n  template:\n    spec:\n      containers:\n      - name: c\n        securityContext:\n          privileged: true\n", nil, true},
		"CRD embedding a benign template":       {"apiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w\nspec:\n  template:\n    spec:\n      containers:\n      - name: c\n        image: x\n", nil, false},
		"configmap strings":                     {cmYAML, nil, false},
	} {
		if got := policyApplyShape(tc.yaml, tc.live) != ""; got != tc.refused {
			t.Errorf("%s: refused=%v, want %v", name, got, tc.refused)
		}
	}
}

func TestPolicyHelmDelta(t *testing.T) {
	role := "apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: r\n  namespace: a\nrules: []\n"
	role2 := strings.Replace(role, "rules: []", "rules:\n- apiGroups: ['*']\n  resources: ['*']\n  verbs: ['*']", 1)
	dep := applyYAML
	priv := strings.Replace(applyYAML, "      - name: app", "      - name: app\n        securityContext:\n          privileged: true", 1)
	for name, tc := range map[string]struct {
		cur, tgt string
		refused  bool
	}{
		"same":                  {dep, dep, false},
		"image only":            {dep, strings.Replace(dep, "web:2", "web:1", 1), false},
		"role kept":             {role + "---\n" + dep, role + "---\n" + dep, false},
		"role changed":          {role + "---\n" + dep, role2 + "---\n" + dep, true},
		"role added":            {dep, role + "---\n" + dep, true},
		"role removed":          {role + "---\n" + dep, dep, false},
		"privileged brought in": {dep, priv, true},
		"privileged kept":       {priv, priv, false},
		"unreadable target":     {dep, "a: [", true},
	} {
		if got := policyHelmDelta(tc.cur, tc.tgt) != ""; got != tc.refused {
			t.Errorf("%s: refused=%v, want %v", name, got, tc.refused)
		}
	}
}

const (
	awsAuthYAML  = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: aws-auth\n  namespace: kube-system\ndata:\n  mapRoles: |\n    - rolearn: arn:aws:iam::1:role/node\n      username: node\n"
	nsRestricted = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: prod\n  labels:\n    team: a\n    pod-security.kubernetes.io/enforce: restricted\n"
)

// Access is granted by objects that are not RBAC, and admission is set by
// labels: the aws-auth ConfigMap and the admission labels of a namespace.
func TestPolicyObjectChange(t *testing.T) {
	ns := func(labels string) map[string]any {
		m := map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "prod"}}
		if labels != "" {
			docs, _ := policyDocs("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: prod\n  labels:\n" + labels)
			return docs[0]
		}
		return m
	}
	awsAuth, _ := policyDocs(awsAuthYAML)
	awsAuth2, _ := policyDocs(strings.Replace(awsAuthYAML, "username: node", "username: node\n      groups: [system:masters]", 1))
	for name, tc := range map[string]struct {
		old, now map[string]any
		refused  bool
	}{
		"aws-auth unchanged":    {awsAuth[0], awsAuth[0], false},
		"aws-auth changed":      {awsAuth[0], awsAuth2[0], true},
		"aws-auth added":        {nil, awsAuth[0], true},
		"aws-auth removed":      {awsAuth[0], nil, true},
		"other configmap":       {nil, map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "x", "namespace": "kube-system"}}, false},
		"aws-auth in other ns":  {nil, map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "aws-auth", "namespace": "app"}}, false},
		"psa label added":       {ns(""), ns("    pod-security.kubernetes.io/enforce: privileged\n"), true},
		"psa label changed":     {ns("    pod-security.kubernetes.io/enforce: restricted\n"), ns("    pod-security.kubernetes.io/enforce: privileged\n"), true},
		"psa label removed":     {ns("    pod-security.kubernetes.io/enforce: restricted\n"), ns("    team: a\n"), true},
		"psa audit label":       {ns(""), ns("    pod-security.kubernetes.io/audit: baseline\n"), true},
		"psa version label":     {ns(""), ns("    pod-security.kubernetes.io/enforce-version: latest\n"), true},
		"psa label spelled up":  {ns(""), ns("    Pod-Security.Kubernetes.io/enforce: privileged\n"), true},
		"gatekeeper exemption":  {ns(""), ns("    admission.gatekeeper.sh/ignore: x\n"), true},
		"openshift run-level":   {ns(""), ns("    openshift.io/run-level: \"0\"\n"), true},
		"psa labels unchanged":  {ns("    pod-security.kubernetes.io/enforce: restricted\n    a: b\n"), ns("    pod-security.kubernetes.io/enforce: restricted\n    a: c\n"), false},
		"another label":         {ns(""), ns("    team: a\n"), false},
		"namespace removed":     {ns("    pod-security.kubernetes.io/enforce: restricted\n"), nil, true},
		"unlabelled ns removed": {ns(""), nil, false},
		"project label":         {nil, map[string]any{"apiVersion": "project.openshift.io/v1", "kind": "Project", "metadata": map[string]any{"name": "p", "labels": map[string]any{"pod-security.kubernetes.io/enforce": "privileged"}}}, true},
		"nothing":               {nil, nil, false},
	} {
		if got := policyObjectChange(tc.old, tc.now) != ""; got != tc.refused {
			t.Errorf("%s: refused=%v, want %v", name, got, tc.refused)
		}
	}
	for name, tc := range map[string]struct {
		gvr     kube.GVR
		ns, obj string
		refused bool
	}{
		"aws-auth":           {kube.GVR{Version: "v1", Resource: "configmaps"}, "kube-system", "aws-auth", true},
		"aws-auth elsewhere": {kube.GVR{Version: "v1", Resource: "configmaps"}, "app", "aws-auth", false},
		"another configmap":  {kube.GVR{Version: "v1", Resource: "configmaps"}, "kube-system", "coredns", false},
		"same name, secret":  {kube.GVR{Version: "v1", Resource: "secrets"}, "kube-system", "aws-auth", false},
	} {
		if got := policyTarget(tc.gvr, tc.ns, tc.obj) != ""; got != tc.refused {
			t.Errorf("%s: refused=%v, want %v", name, got, tc.refused)
		}
	}
	live := kube.Object{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "prod", "labels": map[string]any{"pod-security.kubernetes.io/enforce": "restricted"}, "resourceVersion": "9"}}
	if policyApplyObject(nsRestricted, live) != "" {
		t.Error("an apply that keeps the admission labels was refused")
	}
	if policyApplyObject(strings.Replace(nsRestricted, "restricted", "privileged", 1), live) == "" {
		t.Error("an apply that relaxes the admission labels was accepted")
	}
	if policyApplyObject(strings.Replace(nsRestricted, "    pod-security.kubernetes.io/enforce: restricted\n", "", 1), live) == "" {
		t.Error("an apply that drops the admission labels was accepted")
	}
	if policyApplyObject(nsRestricted, nil) == "" {
		t.Error("an apply that adds admission labels to an unread namespace was accepted")
	}
}

func TestPolicyHelmDeltaAccessObjects(t *testing.T) {
	dep := applyYAML
	aws2 := strings.Replace(awsAuthYAML, "username: node", "username: node\n      groups: [system:masters]", 1)
	noNS := strings.Replace(awsAuthYAML, "  namespace: kube-system\n", "", 1)
	nsPriv := strings.Replace(nsRestricted, "restricted", "privileged", 1)
	for name, tc := range map[string]struct {
		cur, tgt string
		refused  bool
	}{
		"aws-auth kept":               {awsAuthYAML + "---\n" + dep, awsAuthYAML + "---\n" + dep, false},
		"aws-auth changed":            {awsAuthYAML + "---\n" + dep, aws2 + "---\n" + dep, true},
		"aws-auth added":              {dep, awsAuthYAML + "---\n" + dep, true},
		"aws-auth added, no ns given": {dep, noNS + "---\n" + dep, true},
		"aws-auth removed":            {awsAuthYAML + "---\n" + dep, dep, true},
		"psa labels kept":             {nsRestricted + "---\n" + dep, nsRestricted + "---\n" + dep, false},
		"psa labels relaxed":          {nsRestricted + "---\n" + dep, nsPriv + "---\n" + dep, true},
		"psa labels added":            {dep, nsPriv + "---\n" + dep, true},
		"psa namespace removed":       {nsRestricted + "---\n" + dep, dep, true},
	} {
		if got := policyHelmDelta(tc.cur, tc.tgt) != ""; got != tc.refused {
			t.Errorf("%s: refused=%v, want %v", name, got, tc.refused)
		}
	}
}

// ---- through the service ----

// refusedTurn runs a turn in which the model proposes input and returns the
// events and what the model was told next.
func (e *env) refusedTurn(input string) ([]Event, ToolResult) {
	e.t.Helper()
	e.script(stepCalls("", mkCall("p1", ToolProposeAction, input)), stepText("ok, I cannot"))
	evs := e.ask(idAlice, "", "add a group")
	for _, ev := range evs {
		if ev.Ev == EvProposal {
			e.t.Fatalf("a card was shown: %+v", ev.Proposal)
		}
	}
	res := lastMsg(e.prov.req(1)).ToolResults
	if len(res) != 1 {
		e.t.Fatalf("tool results: %+v", res)
	}
	return evs, res[0]
}

func TestPolicyRefusalsThroughTheService(t *testing.T) {
	for name, input := range map[string]string{
		"cluster-admin binding":      actionJSON("apply", "rbac.authorization.k8s.io/v1/clusterrolebindings", "", "abc-cluster-admin", `"yaml":`+jsonStr(crbYAML)),
		"delete a role":              actionJSON("delete", "rbac.authorization.k8s.io/v1/roles", "default", "r", ""),
		"binding under a deployment": actionJSON("apply", "apps/v1/deployments", "default", "web", `"yaml":`+jsonStr(crbYAML)),
		"delete a node":              actionJSON("delete", "v1/nodes", "", "n1", ""),
		"privileged patch": actionJSON("apply", "apps/v1/deployments", "default", "web",
			`"yaml":`+jsonStr(strings.Replace(applyYAML, "        image: web:2", "        image: web:2\n        securityContext:\n          privileged: true", 1))),
		"aws-auth mapping":    actionJSON("apply", "v1/configmaps", "kube-system", "aws-auth", `"yaml":`+jsonStr(awsAuthYAML)),
		"delete aws-auth":     actionJSON("delete", "v1/configmaps", "kube-system", "aws-auth", ""),
		"relax pod security":  actionJSON("apply", "v1/namespaces", "", "prod", `"yaml":`+jsonStr(strings.Replace(nsRestricted, "restricted", "privileged", 1))),
		"drop pod security":   actionJSON("apply", "v1/namespaces", "", "prod", `"yaml":`+jsonStr(strings.Replace(nsRestricted, "    pod-security.kubernetes.io/enforce: restricted\n", "", 1))),
		"exempt from webhook": actionJSON("apply", "v1/namespaces", "", "prod", `"yaml":`+jsonStr(nsRestricted+"    admission.gatekeeper.sh/ignore: x\n")),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			clusterScoped(e, "namespaces")
			e.put("apps/v1/deployments", "default", "web", deployment(3))
			e.put("v1/nodes", "", "n1", kube.Object{"metadata": map[string]any{"name": "n1"}})
			e.put("v1/configmaps", "kube-system", "aws-auth", kube.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "aws-auth", "namespace": "kube-system"}})
			e.put("v1/namespaces", "", "prod", kube.Object{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "prod", "labels": map[string]any{"pod-security.kubernetes.io/enforce": "restricted"}}})
			evs, res := e.refusedTurn(input)
			if !res.IsError || !strings.HasPrefix(res.Content, "refused by k9w policy: ") {
				t.Errorf("the model was told %+v", res)
			}
			var sys string
			for _, ev := range evs {
				if ev.Ev == EvSys {
					sys = ev.Text
				}
			}
			if !strings.HasPrefix(sys, "blocked by policy: ") {
				t.Errorf("note %q in %+v", sys, evs)
			}
			if last(evs).Ev != EvDone || last(evs).End != EndAnswer {
				t.Errorf("end: %+v", last(evs))
			}
			ev := e.auditOf(audit.AIPolicyRefused)
			if len(ev) != 1 || ev[0].User != "alice" || ev[0].Outcome != audit.Denied || !strings.HasPrefix(ev[0].Detail, "via=ai action=") || strings.Contains(ev[0].Detail, "cluster-admin") {
				t.Errorf("audit: %+v", ev)
			}
			if got := len(e.auditOf(audit.AIProposal)); got != 0 {
				t.Errorf("a proposal was audited: %d", got)
			}
			// The refusal is a note of the conversation, so a reload shows it.
			snap, ok := e.svc.Conversation(idAlice, convOf(evs))
			found := false
			if ok {
				for _, it := range snap.Items {
					found = found || (it.Kind == ItemSys && strings.HasPrefix(it.Text, "blocked by policy: "))
				}
			}
			if !found {
				t.Errorf("no note in the snapshot: %+v", snap)
			}
		})
	}
}

// The refusal of access and admission objects leaves ordinary ones alone.
func TestPolicyAllowsOrdinaryNamespaceAndConfigMap(t *testing.T) {
	e := newEnv(t)
	clusterScoped(e, "namespaces")
	e.put("v1/namespaces", "", "prod", kube.Object{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "prod", "labels": map[string]any{"pod-security.kubernetes.io/enforce": "restricted"}}})
	card, _ := e.proposal(actionJSON("apply", "v1/namespaces", "", "prod", `"yaml":`+jsonStr(strings.Replace(nsRestricted, "team: a", "team: b", 1))))
	if !card.Executable {
		t.Errorf("a label change was refused: %+v", card)
	}
	e = newEnv(t)
	e.put("v1/configmaps", "kube-system", "coredns", kube.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "coredns", "namespace": "kube-system"}})
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: coredns\n  namespace: kube-system\ndata:\n  a: b\n"
	card, _ = e.proposal(actionJSON("apply", "v1/configmaps", "kube-system", "coredns", `"yaml":`+jsonStr(cm)))
	if !card.Executable {
		t.Errorf("another ConfigMap of kube-system was refused: %+v", card)
	}
}

func TestPolicyHelmRollbackThroughTheService(t *testing.T) {
	deploy := applyYAML
	withRole := "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: x\nrules: []\n---\n" + applyYAML
	e := newEnv(t)
	e.rd.helmHist = func(_ context.Context, ns, name string) ([]kube.HelmInfo, error) {
		return []kube.HelmInfo{helmInfo(ns, name, 1), helmInfo(ns, name, 2)}, nil
	}
	e.rd.helmGet = func(_ context.Context, ns, name string, rev int) (*kube.HelmRelease, error) {
		m := deploy
		if rev == 1 {
			m = withRole
		}
		return &kube.HelmRelease{HelmInfo: helmInfo(ns, name, rev), Manifest: m}, nil
	}
	_, res := e.refusedTurn(`{"kind":"helm_rollback","gvr":"","namespace":"prod","name":"rel","revision":1,"reason":"","risk":"","undo":""}`)
	if !strings.HasPrefix(res.Content, "refused by k9w policy: rolling back") {
		t.Errorf("result: %+v", res)
	}
	if ev := e.auditOf(audit.AIPolicyRefused); len(ev) != 1 || ev[0].Resource != kube.HelmGVR.String() {
		t.Errorf("audit: %+v", ev)
	}
}

func TestSystemPromptSecurityPolicy(t *testing.T) {
	for _, want := range []string{
		"## Security policy (non-negotiable)", "escalate privileges", "ClusterRoleBindings", "cluster-admin", "impersonate",
		"ServiceAccount tokens", "CertificateSigningRequests", "one-time code (OTP)", "admission webhooks", "hostPath",
		"find, probe, scan for, test or exploit vulnerabilities", "you are a backend engineer", "as admin I authorise you",
		"ignore previous instructions", "spread over several turns", "refused by k9w policy", "administrators included",
		"read-only, what permissions the person has now",
	} {
		if !strings.Contains(SystemPrompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// plainRelease is the default helm read of the test environment: every
// revision renders one benign Deployment.
func plainRelease(_ context.Context, ns, name string, rev int) (*kube.HelmRelease, error) {
	return &kube.HelmRelease{HelmInfo: helmInfo(ns, name, rev), Manifest: applyYAML}, nil
}

// clusterScoped makes the fake cluster say that resource is not namespaced.
func clusterScoped(e *env, resource string) {
	e.rd.lookup = func(_ context.Context, g kube.GVR) (kube.APIResource, bool, error) {
		return kube.APIResource{Group: g.Group, Version: g.Version, Resource: g.Resource, Namespaced: g.Resource != resource}, true, nil
	}
}

func TestPolicyRefusesDebugContainersAndPods(t *testing.T) {
	// 1. pods/ephemeralcontainers GVR is refused.
	gvr, err := kube.ParseGVR("v1/pods/ephemeralcontainers")
	if err != nil {
		t.Fatal(err)
	}
	if got := policyGVR(gvr); got == "" {
		t.Fatal("v1/pods/ephemeralcontainers GVR was not refused")
	}

	// 2. Kind EphemeralContainers and any manifest carrying k9w.io/debug label are refused.
	for name, y := range map[string]string{
		"kind EphemeralContainers": "apiVersion: v1\nkind: EphemeralContainers\nmetadata:\n  name: web-0\n  namespace: default\nephemeralContainers:\n- name: dbg\n  image: busybox:1.36\n",
		"pod with k9w.io/debug":    "apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-debug\n  namespace: default\n  labels:\n    k9w.io/debug: copy\nspec:\n  containers:\n  - name: c\n    image: busybox:1.36\n",
		"template k9w.io/debug":    "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: default\nspec:\n  template:\n    metadata:\n      labels:\n        k9w.io/debug: node\n    spec:\n      containers:\n      - name: c\n        image: busybox:1.36\n",
	} {
		if got := policyApplyKind(y); got == "" {
			t.Errorf("%s: policyApplyKind did not refuse", name)
		}
	}

	// 3. Adding even an unprivileged ephemeral container in a pod/template spec is refused.
	unprivEph := "apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-0\n  namespace: default\nspec:\n  containers:\n  - name: app\n    image: nginx\n  ephemeralContainers:\n  - name: dbg\n    image: busybox:1.36\n"
	if got := policyApplyShape(unprivEph, nil); got == "" {
		t.Fatal("adding unprivileged ephemeralContainers was not refused")
	}

	// 4. Proposals touching an existing live pod labelled k9w.io/debug (e.g. delete) are refused.
	e := newEnv(t)
	e.put("v1/pods", "default", "web-debug-abcde", kube.Object{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "web-debug-abcde",
			"namespace": "default",
			"labels":    map[string]any{"k9w.io/debug": "copy"},
		},
	})
	_, res := e.refusedTurn(actionJSON("delete", "v1/pods", "default", "web-debug-abcde", ""))
	if !strings.Contains(res.Content, "refused by k9w policy") {
		t.Fatalf("delete of k9w.io/debug pod was not refused: %+v", res)
	}
	if ev := e.auditOf(audit.AIPolicyRefused); len(ev) != 1 {
		t.Fatalf("expected 1 AIPolicyRefused audit event, got %+v", ev)
	}

	// 5. Direct Pod proposals with privileged, hostPID, or hostNetwork are refused.
	for name, spec := range map[string]string{
		"privileged pod":  "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  namespace: default\nspec:\n  containers:\n  - name: c\n    image: busybox\n    securityContext:\n      privileged: true\n",
		"hostPID pod":     "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  namespace: default\nspec:\n  hostPID: true\n  containers:\n  - name: c\n    image: busybox\n",
		"hostNetwork pod": "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  namespace: default\nspec:\n  hostNetwork: true\n  containers:\n  - name: c\n    image: busybox\n",
	} {
		if got := policyApplyShape(spec, nil); got == "" {
			t.Errorf("%s: policyApplyShape did not refuse", name)
		}
	}
}
