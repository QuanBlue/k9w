package ai

// The tools the model can call. Every read tool goes through Reader (the
// user's own Kubernetes identity, GET only), validates its input before any
// cluster call, and returns text the model can act on, errors included.
// ask_user and propose_action never touch the cluster: the agent loop handles
// them (see IsInteractive, ParseQuestion, ParseAction).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	callTimeout           = 20 * time.Second
	maxMetricsCallTimeout = 3 * time.Minute
	metricsTimeoutMargin  = 5 * time.Second
	maxSelectorLen        = 1024
	maxLogLineBytes       = 4 << 10
	// maxLogReadBytes is the most of a log stream the logs tool reads.
	maxLogReadBytes = 1 << 20
	maxCellRunes    = 160
	maxEventFetch   = 2000
	maxPages        = 40
	maxActionYAML   = 256 << 10
	maxReplicas     = 10000
	maxTextRunes    = 600
	maxOptionRunes  = 80
	maxOptions      = 4
)

// ---- definitions ----

type prop struct{ name, typ, desc string }

// objSchema builds a strict object schema: every property required, no extras.
// The property order is the argument order, so the bytes never change.
func objSchema(props ...prop) json.RawMessage {
	var b bytes.Buffer
	b.WriteString(`{"type":"object","properties":{`)
	for i, p := range props {
		if i > 0 {
			b.WriteByte(',')
		}
		n, _ := json.Marshal(p.name)
		d, _ := json.Marshal(p.desc)
		b.Write(n)
		b.WriteString(`:{`)
		b.WriteString(p.typ)
		b.WriteString(`,"description":`)
		b.Write(d)
		b.WriteByte('}')
	}
	b.WriteString(`},"required":[`)
	for i, p := range props {
		if i > 0 {
			b.WriteByte(',')
		}
		n, _ := json.Marshal(p.name)
		b.Write(n)
	}
	b.WriteString(`],"additionalProperties":false}`)
	return b.Bytes()
}

const (
	tStr  = `"type":"string"`
	tBool = `"type":"boolean"`
	tInt  = `"type":"integer"`
)

var (
	pGVR  = prop{"gvr", tStr, `Resource type as returned by list_kinds, e.g. "v1/pods" or "apps/v1/deployments".`}
	pNS   = prop{"namespace", tStr, "Namespace name."}
	pNSAl = prop{"namespace", tStr, `Namespace name; "" means all namespaces.`}
	pName = prop{"name", tStr, "Object name."}
	pRel  = prop{"name", tStr, "Helm release name."}
)

// ToolDefs returns every tool except helm_values, read tools first, in a fixed
// order (the bytes must be identical on every call: prompt caching depends on
// it).
func ToolDefs() []ToolDef { return ToolDefsWith(false) }

// ToolDefsWith is ToolDefs with helm_values included when helmValues is true.
// Helm values are treated like Secrets: the tool exists only on a server that
// runs with the secret-reveal feature.
func ToolDefsWith(helmValues bool) []ToolDef { return ToolDefsFor(helmValues, false, false) }

// ToolDefsFor is ToolDefsWith with query_external and query_metrics, offered only when metrics is
// true (a Prometheus is configured); with rawPromQL the tool also takes raw
// PromQL, which the server still refuses to anyone but k9w:super-admin. They
// sit after the read tools and before ask_user.
func ToolDefsFor(helmValues, metrics, rawPromQL bool) []ToolDef {
	all := allToolDefs()
	out := make([]ToolDef, 0, len(all)+2)
	for _, d := range all {
		if d.Name == ToolHelmValues && !helmValues {
			continue
		}
		if d.Name == ToolAskUser && metrics {
			out = append(out, externalToolDef(), metricsToolDef(rawPromQL))
		}
		out = append(out, d)
	}
	return out
}

func allToolDefs() []ToolDef {
	return []ToolDef{
		{ToolListKinds, "Discover which resource types this cluster has. Returns one line per type: gvr, kind, namespaced or cluster, short names. Call it first when you need a gvr string you are not sure of.",
			objSchema()},
		{ToolList, "List objects of one resource type as a table (the same columns kubectl get shows), at most 200 rows. Use it to find objects and see their status at a glance. Narrow with namespace and selectors on big clusters.",
			objSchema(pGVR, pNSAl,
				prop{"label_selector", tStr, `Kubernetes label selector, e.g. "app=api,tier!=db"; "" for none.`},
				prop{"field_selector", tStr, `Kubernetes field selector, e.g. "status.phase=Running"; "" for none.`})},
		{ToolGetYAML, "Get the full YAML of one object, as the API server holds it. Secret values are always masked. Use it to read the exact spec before explaining or proposing a change.",
			objSchema(pGVR, prop{"namespace", tStr, `Namespace; "" for cluster-scoped resources.`}, pName)},
		{ToolDescribe, "Describe one object like kubectl describe: spec summary, conditions and the events that mention it. Best first look at why a pod or node is unhealthy.",
			objSchema(pGVR, prop{"namespace", tStr, `Namespace; "" for cluster-scoped resources.`}, pName)},
		{ToolEvents, "List recent Kubernetes events, newest 100. Filter by the object they are about, or only warnings. Use it to learn what the cluster did recently (scheduling failures, probe failures, image pulls, OOM kills).",
			objSchema(pNSAl,
				prop{"involved_name", tStr, `Only events about the object with this name; "" for any.`},
				prop{"involved_kind", tStr, `Only events about this kind, e.g. "Pod"; "" for any.`},
				prop{"only_warnings", tBool, "Only events of type Warning."})},
		{ToolLogs, "Read the last lines of a container's log (no streaming). Returns timestamped lines, at most 64 KiB. Use previous=true to read the log of the last crashed container.",
			objSchema(pNS,
				prop{"pod", tStr, "Pod name."},
				prop{"container", tStr, `Container name; "" for the pod's default container.`},
				prop{"previous", tBool, "Read the previous (crashed) container instance."},
				prop{"tail_lines", tInt, "How many lines from the end; 0 means 200, the maximum is 1000."},
				prop{"since_seconds", tInt, "Only lines newer than this many seconds; 0 for no limit."})},
		{ToolUsage, "Current CPU (millicores) and memory (Mi) use of pods or nodes from metrics-server, sorted by memory, highest first. Fails if metrics-server is not installed.",
			objSchema(prop{"kind", `"type":"string","enum":["pods","nodes"]`, "What to measure."},
				prop{"namespace", tStr, `For pods: namespace, "" for all; ignored for nodes.`})},
		{ToolHelmList, "List Helm releases (latest revision of each): namespace, name, revision, status, chart, app version, update time.",
			objSchema(pNSAl)},
		{ToolHelmHistory, "List every revision of one Helm release with status and description. Use it to see what changed and when.",
			objSchema(pNS, pRel)},
		{ToolHelmValues, "Get the values of a Helm release as YAML. Everything under a key that looks like a credential is replaced by [REDACTED], always; the unmasked values are only in the web UI after a step-up.",
			objSchema(pNS, pRel,
				prop{"revision", tInt, "Revision number; 0 for the latest."},
				prop{"all", tBool, "Include the chart's default values, not only the ones the user set."})},
		{ToolHelmManifest, "Get the rendered Kubernetes manifest of a Helm release revision. Secret data is masked.",
			objSchema(pNS, pRel, prop{"revision", tInt, "Revision number; 0 for the latest."})},
		{ToolAskUser, "Ask the person a question when you need a fact only they know (which environment, what changed, whether a downtime is acceptable). Do not use it for anything you can read from the cluster. At most 4 short options; the person can always type another answer. Ends your turn until they answer.",
			objSchema(prop{"question", tStr, "The question, one or two sentences."},
				prop{"options", `"type":"array","items":{"type":"string"}`, "0 to 4 short answers the person can click; [] for a free-text answer."})},
		{ToolProposeAction, "Propose ONE change or connectivity check to the cluster. This does NOT execute anything: a person sees a card with your reason and risk and must confirm it. Propose one action at a time and wait for the outcome. For kind apply, yaml must be the complete object as returned by get_yaml with only the intended fields changed. Use restart for a rollout restart of a workload, scale with replicas, delete for one object, helm_rollback with revision (gvr is ignored), or connect to test DNS/TCP/TLS reachability from a running pod to host:port (gvr is ignored; namespace and name identify the pod).",
			objSchema(prop{"kind", `"type":"string","enum":["scale","restart","delete","apply","helm_rollback","connect"]`, "The kind of action."},
				prop{"gvr", tStr, `Resource type, e.g. "apps/v1/deployments"; "" for helm_rollback and connect.`},
				prop{"namespace", tStr, `Namespace; "" for cluster-scoped objects.`},
				prop{"name", tStr, "Object name, Helm release name for helm_rollback, or Pod name for connect."},
				prop{"replicas", tInt, "New replica count for scale; 0 for every other kind."},
				prop{"yaml", tStr, `The whole object after the change for apply; "" for every other kind.`},
				prop{"revision", tInt, "Revision to return to for helm_rollback; 0 for every other kind."},
				prop{"container", tStr, `Container name for connect ("" if the pod has only one container); "" for every other kind.`},
				prop{"host", tStr, `Target hostname or IP address for connect; "" for every other kind.`},
				prop{"port", tInt, "Target TCP port (1-65535) for connect; 0 for every other kind."},
				prop{"tls", tBool, "Also test TLS handshake for connect; false for every other kind."},
				prop{"reason", tStr, "Why this action helps, one or two sentences."},
				prop{"risk", tStr, "What could go wrong or who is affected."},
				prop{"undo", tStr, "How to undo it (or note that connect is read-only)."})},
	}
}

// IsInteractive reports whether name is ask_user or propose_action: tools the
// agent loop handles itself instead of Toolbox.Run.
func IsInteractive(name string) bool { return name == ToolAskUser || name == ToolProposeAction }

// ---- input ----

// args is the union of every tool's input. Numbers are floats so that 200.0
// from a model is accepted; intArg checks they are whole.
type args struct {
	GVR           string  `json:"gvr"`
	Namespace     string  `json:"namespace"`
	Name          string  `json:"name"`
	LabelSelector string  `json:"label_selector"`
	FieldSelector string  `json:"field_selector"`
	InvolvedName  string  `json:"involved_name"`
	InvolvedKind  string  `json:"involved_kind"`
	OnlyWarnings  bool    `json:"only_warnings"`
	Pod           string  `json:"pod"`
	Container     string  `json:"container"`
	Previous      bool    `json:"previous"`
	TailLines     float64 `json:"tail_lines"`
	SinceSeconds  float64 `json:"since_seconds"`
	Kind          string  `json:"kind"`
	Revision      float64 `json:"revision"`
	All           bool    `json:"all"`
	Replicas      float64 `json:"replicas"`
	YAML          string  `json:"yaml"`
	Host          string  `json:"host"`
	Port          float64 `json:"port"`
	TLS           bool    `json:"tls"`
	Reason        string  `json:"reason"`
	Risk          string  `json:"risk"`
	Undo          string  `json:"undo"`
	Question      string  `json:"question"`
	Options       []any   `json:"options"`
	Template      string  `json:"template"`
	Range         string  `json:"range"`
	PromQL        string  `json:"promql"`
	Node          string  `json:"node"`
	Op            string  `json:"op"`
	Search        string  `json:"search"`
	Instance      string  `json:"instance"`
	Job           string  `json:"job"`
	Metric        string  `json:"metric"`
}

func decodeArgs(in json.RawMessage) (args, error) {
	var a args
	if len(bytes.TrimSpace(in)) == 0 {
		return a, nil
	}
	errBad := errors.New("input is not a JSON object that matches the tool schema")
	if dupKeys(in) {
		return args{}, errBad
	}
	dec := json.NewDecoder(bytes.NewReader(in))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return args{}, errBad
	}
	if _, err := dec.Token(); err != io.EOF {
		return args{}, errBad
	}
	return a, nil
}

// dupKeys reports whether any JSON object in in has the same key twice (or in
// is not valid JSON): encoding/json keeps the last one silently, which would
// let two readers of the same input disagree.
func dupKeys(in []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(in))
	var walk func() bool // true: a duplicate or a syntax error
	walk = func() bool {
		tok, err := dec.Token()
		if err != nil {
			return true
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return false
		}
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				ks, isStr := k.(string)
				if err != nil || !isStr || seen[ks] {
					return true
				}
				ks = strings.ToLower(ks) // the decoder matches names without regard to case
				if seen[ks] {
					return true
				}
				seen[ks] = true
				if walk() {
					return true
				}
			}
		case '[':
			for dec.More() {
				if walk() {
					return true
				}
			}
		}
		_, err = dec.Token() // the closing delimiter
		return err != nil
	}
	return walk()
}

// intArg returns f as a whole number in [lo, hi].
func intArg(f float64, lo, hi int64) (int64, bool) {
	if math.IsNaN(f) || f != math.Trunc(f) || f < float64(lo) || f > float64(hi) {
		return 0, false
	}
	return int64(f), true
}

func truncRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ParseQuestion decodes and validates the input of ask_user. It only checks
// shape and limits.
func ParseQuestion(call ToolCall) (Question, error) {
	a, err := decodeArgs(call.Input)
	if err != nil {
		return Question{}, err
	}
	q := truncRunes(a.Question, maxTextRunes)
	if q == "" {
		return Question{}, errors.New("question must not be empty")
	}
	if len(a.Options) > maxOptions {
		return Question{}, fmt.Errorf("at most %d options", maxOptions)
	}
	opts := make([]string, 0, len(a.Options))
	for _, o := range a.Options {
		s, ok := o.(string)
		if !ok {
			return Question{}, errors.New("options must be strings")
		}
		s = truncRunes(s, maxOptionRunes)
		if s == "" {
			return Question{}, errors.New("options must not be empty")
		}
		opts = append(opts, s)
	}
	return Question{ID: call.ID, Text: q, Options: opts}, nil
}

// ParseAction decodes and validates the input of propose_action. It only
// checks shape and limits; the cluster is not asked.
func ParseAction(call ToolCall) (Action, error) {
	a, err := decodeArgs(call.Input)
	if err != nil {
		return Action{}, err
	}
	act := Action{
		Kind:      a.Kind,
		Namespace: a.Namespace,
		Name:      a.Name,
		Reason:    truncRunes(a.Reason, maxTextRunes),
		Risk:      truncRunes(a.Risk, maxTextRunes),
		Undo:      truncRunes(a.Undo, maxTextRunes),
	}
	if !kube.ValidNamespace(a.Namespace) {
		return Action{}, errors.New("namespace is not a valid namespace name")
	}
	switch a.Kind {
	case ActionScale, ActionRestart, ActionDelete, ActionApply:
		g, err := kube.ParseGVR(a.GVR)
		if err != nil {
			return Action{}, errors.New("gvr is not valid; use a value from list_kinds")
		}
		act.GVR = g.String()
		if !kube.ValidName(a.Name) {
			return Action{}, errors.New("name is not a valid object name")
		}
		switch a.Kind {
		case ActionScale:
			n, ok := intArg(a.Replicas, 0, maxReplicas)
			if !ok {
				return Action{}, fmt.Errorf("replicas must be a whole number from 0 to %d", maxReplicas)
			}
			r := int32(n)
			act.Replicas = &r
		case ActionApply:
			if strings.TrimSpace(a.YAML) == "" {
				return Action{}, errors.New("yaml must hold the complete object")
			}
			if len(a.YAML) > maxActionYAML {
				return Action{}, errors.New("yaml is larger than 256 KiB")
			}
			act.YAML = unwrapToolData(a.YAML)
		}
	case ActionHelmRollback:
		if a.Namespace == "" {
			return Action{}, errors.New("namespace is required for helm_rollback")
		}
		if !kube.ValidReleaseName(a.Name) {
			return Action{}, errors.New("name is not a valid Helm release name")
		}
		rev, ok := intArg(a.Revision, 1, 1<<20)
		if !ok {
			return Action{}, errors.New("revision must be a whole number >= 1")
		}
		act.Revision = int(rev)
	case ActionConnect:
		if a.Namespace == "" {
			return Action{}, errors.New("namespace is required for connect")
		}
		if !kube.ValidName(a.Name) {
			return Action{}, errors.New("name is not a valid pod name")
		}
		if a.Container != "" && !kube.ValidName(a.Container) {
			return Action{}, errors.New("container is not a valid container name")
		}
		host := strings.TrimSpace(a.Host)
		if !ValidProbeHost(host) {
			return Action{}, errors.New("host must be a valid hostname or IP address (link-local, unspecified and multicast addresses are not allowed)")
		}
		port, ok := intArg(a.Port, 1, 65535)
		if !ok {
			return Action{}, errors.New("port must be a whole number from 1 to 65535")
		}
		act.GVR = "v1/pods"
		act.Container = a.Container
		act.Host = host
		act.Port = int(port)
		act.TLS = a.TLS
	default:
		return Action{}, errors.New("kind must be one of scale, restart, delete, apply, helm_rollback, connect")
	}
	return act, nil
}

// ---- toolbox ----

// Toolbox runs read tools for one user through r.
type Toolbox struct {
	r       Reader
	redact  bool
	timeout time.Duration

	// helm is true when helm_values may run; onHelm is told about each read.
	helm   bool
	onHelm func(ns, name string, err error)

	// scopeNS is the namespace the person scoped the conversation to: a read
	// that names none looks there. Guidance only; RBAC still decides.
	scopeNS string

	// metrics answers query_metrics and query_external; nil when no Prometheus is configured.
	metrics *MetricsSource
	// rightSizing answers the rightsizing tool; nil refuses it.
	rightSizing RightSizingFunc
}

// scoped fills in the scoped namespace for a read that names none.
func (t *Toolbox) scoped(name string, a args) args {
	if a.Namespace != "" || t.scopeNS == "" {
		return a
	}
	switch name {
	case ToolList, ToolGetYAML, ToolDescribe, ToolEvents, ToolLogs, ToolUsage, ToolHelmList, ToolHelmHistory, ToolHelmValues, ToolHelmManifest, ToolRightSizing:
		a.Namespace = t.scopeNS
	case ToolQueryMetrics:
		if tpl := findMetricTemplate(a.Template); tpl == nil || tpl.scope != scopeNodes {
			a.Namespace = t.scopeNS
		}
	}
	return a
}

// EnableHelmValues lets Run answer helm_values. onRead (may be nil) is called
// once for every release read that is attempted, with the cluster error or nil,
// so the caller can audit it. Without this call the tool is refused.
func (t *Toolbox) EnableHelmValues(onRead func(ns, name string, err error)) {
	t.helm, t.onHelm = true, onRead
}

// NewToolbox returns a Toolbox over r. With redact true, text that may hold
// credentials (logs, describe, YAML, manifests) goes through Redact.
func NewToolbox(r Reader, redact bool) *Toolbox {
	return &Toolbox{r: r, redact: redact, timeout: callTimeout}
}

type outcome struct {
	text  string
	note  string
	isErr bool
}

func ok(text, note string) outcome { return outcome{text: text, note: note} }

func bad(field, msg string) outcome {
	return outcome{text: "invalid input: " + field + " " + msg, note: "bad input", isErr: true}
}

func fail(note, text string) outcome { return outcome{text: text, note: note, isErr: true} }

func nsPhrase(ns string) string {
	if ns == "" {
		return "all namespaces"
	}
	return ns
}

func singular(r string) string {
	switch {
	case strings.HasSuffix(r, "ies"):
		return r[:len(r)-3] + "y"
	case strings.HasSuffix(r, "sses"):
		return r[:len(r)-2]
	case strings.HasSuffix(r, "s"):
		return r[:len(r)-1]
	}
	return r
}

func resourceOf(gvr string) string {
	if g, err := kube.ParseGVR(gvr); err == nil {
		return g.Resource
	}
	return strings.TrimSpace(truncRunes(gvr, 40))
}

func objLabel(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "/" + name
}

func target(name string, a args) string {
	switch name {
	case ToolListKinds:
		return "resource kinds"
	case ToolList:
		return resourceOf(a.GVR) + " in " + nsPhrase(a.Namespace)
	case ToolGetYAML:
		return "yaml " + singular(resourceOf(a.GVR)) + " " + objLabel(a.Namespace, a.Name)
	case ToolDescribe:
		return "describe " + singular(resourceOf(a.GVR)) + " " + objLabel(a.Namespace, a.Name)
	case ToolEvents:
		s := "events in " + nsPhrase(a.Namespace)
		if a.InvolvedName != "" {
			s += " for " + a.InvolvedName
		}
		return s
	case ToolLogs:
		s := "logs " + a.Pod
		if a.Container != "" {
			s += "/" + a.Container
		}
		return s
	case ToolUsage:
		if a.Kind == "nodes" {
			return "node usage"
		}
		return "pod usage in " + nsPhrase(a.Namespace)
	case ToolHelmList:
		return "helm releases in " + nsPhrase(a.Namespace)
	case ToolHelmHistory:
		return "helm history " + objLabel(a.Namespace, a.Name)
	case ToolHelmValues:
		return "helm values " + objLabel(a.Namespace, a.Name)
	case ToolHelmManifest:
		return "helm manifest " + objLabel(a.Namespace, a.Name)
	case ToolQueryMetrics:
		return metricsTarget(a)
	case ToolQueryExternal:
		return externalTarget(a)
	case ToolRightSizing:
		return "right-sizing " + objLabel(a.Namespace, a.Name)
	case ToolAskUser:
		return truncRunes(a.Question, 60)
	case ToolProposeAction:
		return a.Kind + " " + resourceOf(a.GVR) + " " + objLabel(a.Namespace, a.Name)
	}
	return name
}

// Describe returns the "start" event for call (Target filled) without running it.
func (t *Toolbox) Describe(call ToolCall) ToolEvent {
	a, _ := decodeArgs(call.Input) // bad input is reported by Run
	a = t.scoped(call.Name, a)
	return ToolEvent{Call: call.ID, Name: call.Name, Target: strings.TrimSpace(target(call.Name, a)), State: "start"}
}

// Run executes one read tool. It never returns a Go error: every failure
// becomes a ToolResult with IsError true and a text the model can act on, and
// the ToolEvent says "ok" or "error" with a short Note. It never panics on any input.
func (t *Toolbox) Run(ctx context.Context, call ToolCall) (res ToolResult, ev ToolEvent) {
	ev = t.Describe(call)
	started := time.Now()
	res = ToolResult{CallID: call.ID}
	defer func() {
		if recover() != nil {
			res = ToolResult{CallID: call.ID, Content: "internal error while running the tool", IsError: true}
			ev.State, ev.Note = "error", "internal error"
		}
	}()
	out := t.run(ctx, call)
	text := capResult(out.text)
	if len(text) != len(out.text) && !out.isErr {
		out.note += ", truncated"
	}
	res.Content, res.IsError = text, out.isErr
	ev.Note = out.note
	ev.Ms = time.Since(started).Milliseconds()
	if out.isErr {
		ev.State = "error"
	} else {
		ev.State = "ok"
	}
	return res, ev
}

func (t *Toolbox) run(ctx context.Context, call ToolCall) outcome {
	var h func(context.Context, args) outcome
	switch call.Name {
	case ToolListKinds:
		h = t.listKinds
	case ToolList:
		h = t.list
	case ToolGetYAML:
		h = t.getYAML
	case ToolDescribe:
		h = t.describe
	case ToolEvents:
		h = t.events
	case ToolLogs:
		h = t.logs
	case ToolUsage:
		h = t.usage
	case ToolHelmList:
		h = t.helmList
	case ToolHelmHistory:
		h = t.helmHistory
	case ToolHelmValues:
		if !t.helm {
			return fail("disabled", "reading Helm values is disabled on this server")
		}
		h = t.helmValues
	case ToolHelmManifest:
		h = t.helmManifest
	case ToolQueryMetrics:
		h = t.queryMetrics
	case ToolQueryExternal:
		h = t.queryExternal
	case ToolRightSizing:
		h = t.rightsizing
	case ToolAskUser, ToolProposeAction:
		return fail("not a read tool", call.Name+" is handled by the agent loop, not run against the cluster")
	default:
		return fail("unknown tool", "unknown tool")
	}
	a, err := decodeArgs(call.Input)
	if err != nil {
		return bad("input", "is not a JSON object that matches the tool schema")
	}
	a = t.scoped(call.Name, a)
	ctx, cancel := context.WithTimeout(ctx, t.callTimeoutFor(call.Name, a))
	defer cancel()
	return h(ctx, a)
}

// callTimeoutFor returns the deadline for one tool call. query_metrics can run
// up to maxMetricQueries Prometheus queries (query_external maxExtQueries), each with its own configured
// timeout (up to 60s), so it gets max(t.timeout, promTimeout*queries + margin),
// bounded at maxMetricsCallTimeout.
func (t *Toolbox) callTimeoutFor(name string, a args) time.Duration {
	if (name != ToolQueryMetrics && name != ToolQueryExternal) || t.metrics == nil || t.metrics.client == nil {
		return t.timeout
	}
	if name == ToolQueryExternal {
		return max(t.timeout, min(t.metrics.client.timeout*maxExtQueries+metricsTimeoutMargin, maxMetricsCallTimeout))
	}
	queries := 1
	if a.Template != metricsRaw {
		if tpl := findMetricTemplate(a.Template); tpl != nil {
			if n := len(tpl.build(metricParams{ns: "x", win: "120s"})); n > 0 {
				queries = min(n, maxMetricQueries)
			}
		}
	}
	return metricsCallTimeout(t.timeout, t.metrics.client.timeout, queries)
}

func metricsCallTimeout(base, promTimeout time.Duration, queries int) time.Duration {
	if promTimeout <= 0 {
		promTimeout = DefaultPromTimeout
	}
	if queries < 1 {
		queries = 1
	} else if queries > maxMetricQueries {
		queries = maxMetricQueries
	}
	need := min(promTimeout*time.Duration(queries)+metricsTimeoutMargin, maxMetricsCallTimeout)
	return max(base, need)
}

// capResult cuts s to MaxToolResultBytes on a UTF-8 boundary and says how much
// was left out.
func capResult(s string) string {
	if len(s) <= MaxToolResultBytes {
		return s
	}
	keep := MaxToolResultBytes - 64
	for keep > 0 && !utf8.RuneStart(s[keep]) {
		keep--
	}
	return s[:keep] + fmt.Sprintf("\n... truncated (%d bytes omitted)", len(s)-keep)
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// kerr turns a Kubernetes error into a result the model can relay. It never
// includes the Go error chain: URLs there may carry tokens.
func kerr(err error, verb, what, scope string) outcome {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fail("timeout", "the Kubernetes API server did not answer in time")
	case errors.Is(err, context.Canceled):
		return fail("cancelled", "cancelled")
	}
	var ge *GuardError
	if errors.As(err, &ge) {
		return fail("refused", ge.Message)
	}
	if se, ok := kube.AsStatus(err); ok {
		switch se.Code {
		case 403:
			return fail("forbidden", fmt.Sprintf("forbidden: this user may not %s %s%s (403)", verb, what, scope))
		case 404:
			return fail("not found", "not found (404)")
		case 401:
			return fail("unauthorized", "unauthorized (401): the Kubernetes credentials of this user were rejected")
		case 400:
			return fail("bad request", "bad request (400): "+clip(se.Message, 300))
		}
		return fail(fmt.Sprintf("error %d", se.Code), fmt.Sprintf("kubernetes API error %d %s", se.Code, clip(se.Reason, 60)))
	}
	return fail("unreachable", "cannot reach the Kubernetes API server")
}

func scopeOf(ns string, namespaced bool) string {
	switch {
	case ns != "":
		return " in namespace " + ns
	case namespaced:
		return " in all namespaces"
	}
	return ""
}

func validSelector(s string) bool {
	if len(s) > maxSelectorLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// resolve validates gvr and namespace, asks discovery whether the resource
// exists and returns the namespace to use (empty for cluster-scoped).
func (t *Toolbox) resolve(ctx context.Context, a args, needNS bool) (kube.GVR, kube.APIResource, string, *outcome) {
	g, err := kube.ParseGVR(a.GVR)
	if err != nil {
		o := bad("gvr", `is not valid; use a value from list_kinds such as "v1/pods"`)
		return g, kube.APIResource{}, "", &o
	}
	if !kube.ValidNamespace(a.Namespace) {
		o := bad("namespace", "is not a valid namespace name")
		return g, kube.APIResource{}, "", &o
	}
	res, found, err := t.r.Lookup(ctx, g)
	if err != nil {
		o := kerr(err, "discover", "resources", "")
		return g, res, "", &o
	}
	if !found {
		o := fail("unknown resource", "unknown resource; call list_kinds")
		return g, res, "", &o
	}
	ns := a.Namespace
	if !res.Namespaced {
		ns = ""
	} else if needNS && ns == "" {
		o := bad("namespace", "is required for a namespaced resource")
		return g, res, "", &o
	}
	return g, res, ns, nil
}

func (t *Toolbox) maybeRedact(s string) string {
	if t.redact {
		return Redact(s)
	}
	return s
}

func lineCount(s string) int {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// ---- list_kinds, list, events ----

func (t *Toolbox) listKinds(ctx context.Context, _ args) outcome {
	rs, err := t.r.Resources(ctx)
	if err != nil {
		return kerr(err, "discover", "resources", "")
	}
	lines := make([]string, 0, len(rs))
	for _, r := range rs {
		g := kube.GVR{Group: r.Group, Version: r.Version, Resource: r.Resource}
		scope := "cluster"
		if r.Namespaced {
			scope = "namespaced"
		}
		lines = append(lines, g.String()+"  "+r.Kind+"  "+scope+"  "+strings.Join(r.ShortNames, ","))
	}
	sort.Strings(lines)
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return ok(strings.Join(lines, "\n")+"\n", plural(len(lines), "kind"))
}

func (t *Toolbox) selectors(a args) (kube.Selectors, *outcome) {
	if !validSelector(a.LabelSelector) {
		o := bad("label_selector", "is too long or has control characters")
		return kube.Selectors{}, &o
	}
	if !validSelector(a.FieldSelector) {
		o := bad("field_selector", "is too long or has control characters")
		return kube.Selectors{}, &o
	}
	return kube.Selectors{Label: a.LabelSelector, Field: a.FieldSelector}, nil
}

// fetchRows follows the continue tokens until limit rows are held. truncated
// says that more rows exist.
func (t *Toolbox) fetchRows(ctx context.Context, g kube.GVR, ns string, sel kube.Selectors, limit int) (cols []kube.Column, rows []kube.Row, truncated bool, err error) {
	cont := ""
	for range maxPages {
		tbl, err := t.r.ListTable(ctx, g, ns, sel, cont)
		if err != nil {
			return nil, nil, false, err
		}
		if cols == nil {
			cols = tbl.Columns
		}
		for i := range tbl.Rows {
			if len(rows) == limit {
				return cols, rows, true, nil
			}
			rows = append(rows, tbl.Rows[i])
		}
		cont = tbl.Metadata.Continue
		if cont == "" {
			return cols, rows, false, nil
		}
		if len(rows) >= limit {
			return cols, rows, true, nil
		}
	}
	return cols, rows, true, nil
}

func cellText(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		v = string(raw)
	}
	var s string
	switch x := v.(type) {
	case nil:
	case string:
		s = x
	default:
		b, _ := json.Marshal(x)
		s = string(b)
	}
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxCellRunes {
		s = string([]rune(s)[:maxCellRunes-3]) + "..."
	}
	return s
}

// renderTable lays out the server's columns (wide columns left out) as an
// aligned text table, with a NAMESPACE column first when withNS.
func renderTable(cols []kube.Column, rows []kube.Row, withNS bool) string {
	var idx []int
	var head []string
	if withNS {
		head = append(head, "NAMESPACE")
	}
	for i, c := range cols {
		if c.Priority > 0 {
			continue
		}
		idx = append(idx, i)
		head = append(head, strings.ToUpper(c.Name))
	}
	table := [][]string{head}
	for i := range rows {
		var line []string
		if withNS {
			line = append(line, rows[i].Meta().Namespace)
		}
		for _, ci := range idx {
			if ci < len(rows[i].Cells) {
				line = append(line, cellText(rows[i].Cells[ci]))
			} else {
				line = append(line, "")
			}
		}
		table = append(table, line)
	}
	return alignRows(table)
}

func alignRows(table [][]string) string {
	if len(table) == 0 {
		return ""
	}
	w := make([]int, len(table[0]))
	for _, l := range table {
		for i, c := range l {
			if n := utf8.RuneCountInString(c); i < len(w) && n > w[i] {
				w[i] = n
			}
		}
	}
	var b strings.Builder
	for _, l := range table {
		var line strings.Builder
		for i, c := range l {
			line.WriteString(c)
			if i < len(l)-1 {
				line.WriteString(strings.Repeat(" ", w[i]-utf8.RuneCountInString(c)+2))
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

func (t *Toolbox) list(ctx context.Context, a args) outcome {
	g, res, ns, bo := t.resolve(ctx, a, false)
	if bo != nil {
		return *bo
	}
	sel, bo := t.selectors(a)
	if bo != nil {
		return *bo
	}
	cols, rows, trunc, err := t.fetchRows(ctx, g, ns, sel, MaxListRows)
	if err != nil {
		return kerr(err, "list", g.Resource, scopeOf(ns, res.Namespaced))
	}
	if len(rows) == 0 {
		return ok("No resources found.\n", "0 rows")
	}
	out := renderTable(cols, rows, res.Namespaced && ns == "")
	if trunc {
		out += fmt.Sprintf("... truncated at %d rows; narrow with a selector or namespace\n", MaxListRows)
	}
	return ok(out, plural(len(rows), "row"))
}

var reKind = regexp.MustCompile(`^[A-Za-z0-9]{1,63}$`)

func (t *Toolbox) events(ctx context.Context, a args) outcome {
	if !kube.ValidNamespace(a.Namespace) {
		return bad("namespace", "is not a valid namespace name")
	}
	if a.InvolvedName != "" && (!kube.ValidName(a.InvolvedName) || strings.ContainsAny(a.InvolvedName, ",=!")) {
		return bad("involved_name", "is not a valid object name")
	}
	if a.InvolvedKind != "" && !reKind.MatchString(a.InvolvedKind) {
		return bad("involved_kind", `is not a valid kind such as "Pod"`)
	}
	var terms []string
	if a.InvolvedName != "" {
		terms = append(terms, "involvedObject.name="+a.InvolvedName)
	}
	if a.InvolvedKind != "" {
		terms = append(terms, "involvedObject.kind="+a.InvolvedKind)
	}
	if a.OnlyWarnings {
		terms = append(terms, "type=Warning")
	}
	g := kube.GVR{Version: "v1", Resource: "events"}
	cols, rows, trunc, err := t.fetchRows(ctx, g, a.Namespace, kube.Selectors{Field: strings.Join(terms, ",")}, maxEventFetch)
	if err != nil {
		return kerr(err, "list", "events", scopeOf(a.Namespace, true))
	}
	if len(rows) == 0 {
		return ok("No events found.\n", "0 events")
	}
	total := len(rows)
	rows = newestEvents(cols, rows, MaxEventRows)
	out := renderTable(cols, rows, a.Namespace == "")
	if total > len(rows) {
		more := ""
		if trunc {
			more = "+"
		}
		out += fmt.Sprintf("... showing the newest %d of %d%s events\n", len(rows), total, more)
	}
	return ok(out, plural(len(rows), "event"))
}

var reAge = regexp.MustCompile(`(\d+)([ydhms])`)

// parseAge reads a kubectl age such as "5m", "2d3h" or "1h30m". Unknown
// values sort as the oldest.
func parseAge(s string) time.Duration {
	ms := reAge.FindAllStringSubmatch(s, -1)
	if len(ms) == 0 {
		return math.MaxInt64
	}
	var d time.Duration
	for _, m := range ms {
		n, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil {
			return math.MaxInt64
		}
		unit := map[string]time.Duration{"y": 365 * 24 * time.Hour, "d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}[m[2]]
		d += time.Duration(n) * unit
	}
	return d
}

// newestEvents keeps the newest n rows, oldest first. Without a "Last Seen"
// column it keeps the last n in server order.
func newestEvents(cols []kube.Column, rows []kube.Row, n int) []kube.Row {
	seen := -1
	for i, c := range cols {
		if strings.EqualFold(c.Name, "last seen") {
			seen = i
		}
	}
	if len(rows) <= n && seen < 0 {
		return rows
	}
	if seen < 0 {
		return rows[len(rows)-n:]
	}
	age := func(r kube.Row) time.Duration {
		if seen < len(r.Cells) {
			return parseAge(cellText(r.Cells[seen]))
		}
		return math.MaxInt64
	}
	sorted := append([]kube.Row(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return age(sorted[i]) > age(sorted[j]) })
	if len(sorted) > n {
		sorted = sorted[len(sorted)-n:]
	}
	return sorted
}

// ---- get_yaml, describe ----

func (t *Toolbox) getYAML(ctx context.Context, a args) outcome {
	g, res, ns, bo := t.resolve(ctx, a, true)
	if bo != nil {
		return *bo
	}
	if !kube.ValidName(a.Name) {
		return bad("name", "is not a valid object name")
	}
	obj, err := t.r.GetObject(ctx, g, ns, a.Name)
	if err != nil {
		return kerr(err, "get", g.Resource, scopeOf(ns, res.Namespaced))
	}
	kube.Sanitize(g, obj) // always: masks Secret values
	// The last-applied annotation repeats the object as one JSON string, out
	// of reach of the structural redaction: a credential in an env value would
	// reach the provider through it. It is dropped for every kind.
	dropLastApplied(obj)
	if t.redact {
		RedactObject(obj)
	}
	y, err := kube.ToYAML(obj)
	if err != nil {
		return fail("error", "the object could not be rendered as YAML")
	}
	y = t.maybeRedact(y)
	return ok(y, plural(lineCount(y), "line"))
}

func (t *Toolbox) describe(ctx context.Context, a args) outcome {
	g, res, ns, bo := t.resolve(ctx, a, true)
	if bo != nil {
		return *bo
	}
	if !kube.ValidName(a.Name) {
		return bad("name", "is not a valid object name")
	}
	s, err := t.r.Describe(ctx, g, ns, a.Name)
	if err != nil {
		return kerr(err, "get", g.Resource, scopeOf(ns, res.Namespaced))
	}
	s = t.maybeRedact(s)
	return ok(s, plural(lineCount(s), "line"))
}

// ---- logs ----

func cutLine(l string) string {
	if len(l) <= maxLogLineBytes {
		return l
	}
	n := maxLogLineBytes
	for n > 0 && !utf8.RuneStart(l[n]) {
		n--
	}
	return l[:n] + " ...[line cut]"
}

// readLogs reads at most maxLogReadBytes+1 bytes of a container's log.
func (t *Toolbox) readLogs(ctx context.Context, a args, tail, since int64, previous bool) ([]byte, *outcome) {
	rc, err := t.r.Logs(ctx, a.Namespace, a.Pod, kube.LogOptions{
		Container: a.Container, Previous: previous, Timestamps: true, TailLines: &tail, SinceSeconds: since,
	})
	if err != nil {
		o := kerr(err, "get", "pods/log", " in namespace "+a.Namespace)
		return nil, &o
	}
	defer rc.Close()
	// Memory is bounded by maxLogReadBytes whatever the stream holds.
	data, rerr := io.ReadAll(io.LimitReader(rc, maxLogReadBytes+1))
	if rerr != nil && len(data) == 0 {
		o := kerr(rerr, "get", "pods/log", " in namespace "+a.Namespace)
		return nil, &o
	}
	return data, nil
}

// logsGone reports the kubelet's whole answer for a container whose log is already removed.
func logsGone(data []byte) bool {
	l := bytes.TrimSpace(data)
	return bytes.HasPrefix(l, []byte("unable to retrieve container logs for ")) && !bytes.ContainsRune(l, '\n')
}

func (t *Toolbox) logs(ctx context.Context, a args) outcome {
	if a.Namespace == "" || !kube.ValidNamespace(a.Namespace) {
		return bad("namespace", "is required and must be a valid namespace name")
	}
	if a.Pod == "" || !kube.ValidPodName(a.Pod) {
		return bad("pod", "is required and must be a valid pod name")
	}
	if !kube.ValidContainerName(a.Container) {
		return bad("container", "is not a valid container name")
	}
	tail, okT := intArg(a.TailLines, 0, math.MaxInt32)
	if !okT {
		return bad("tail_lines", "must be a whole number >= 0")
	}
	if tail == 0 {
		tail = DefaultLogLines
	}
	tail = min(tail, MaxLogLines)
	since, okS := intArg(a.SinceSeconds, 0, 1<<40)
	if !okS {
		return bad("since_seconds", "must be a whole number >= 0")
	}
	data, fail := t.readLogs(ctx, a, tail, since, a.Previous)
	if fail != nil {
		return *fail
	}
	// A container that crash-loops can be gone by the time its log is asked for: the kubelet
	// then answers 200 with only this line. The previous container holds what the model wants.
	if !a.Previous && logsGone(data) {
		if prev, fail := t.readLogs(ctx, a, tail, since, true); fail == nil && len(prev) > 0 {
			data = prev
		}
	}
	if len(data) > maxLogReadBytes {
		// The read stopped inside a line: drop the partial one.
		data = data[:maxLogReadBytes]
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		}
	}
	raw := strings.TrimSuffix(strings.ToValidUTF8(string(data), "?"), "\n")
	if raw == "" {
		return ok("(no log lines)\n", "0 lines")
	}
	lines := strings.Split(raw, "\n")
	for i := range lines {
		lines[i] = cutLine(lines[i])
	}
	// Keep the newest lines that fit; the oldest are what gets cut.
	const notice = "... earlier lines omitted (%d lines)\n"
	budget := MaxToolResultBytes - len(fmt.Sprintf(notice, len(lines))) - 1
	size, start := 0, len(lines)
	for start > 0 && size+len(lines[start-1])+1 <= budget {
		start--
		size += len(lines[start]) + 1
	}
	text := strings.Join(lines[start:], "\n") + "\n"
	if start > 0 {
		text = fmt.Sprintf(notice, start) + text
	}
	return ok(t.maybeRedact(text), plural(len(lines)-start, "line"))
}

// ---- usage ----

type usageRow struct {
	name string
	u    kube.Usage
}

func (t *Toolbox) usage(ctx context.Context, a args) outcome {
	var m map[string]kube.Usage
	var err error
	switch a.Kind {
	case "pods":
		if !kube.ValidNamespace(a.Namespace) {
			return bad("namespace", "is not a valid namespace name")
		}
		m, err = t.r.PodMetrics(ctx, a.Namespace, kube.Selectors{})
	case "nodes":
		m, err = t.r.NodeMetrics(ctx, kube.Selectors{})
	default:
		return bad("kind", `must be "pods" or "nodes"`)
	}
	if err != nil {
		return kerr(err, "read", "metrics", scopeOf(a.Namespace, a.Kind == "pods"))
	}
	rows := make([]usageRow, 0, len(m))
	for k, u := range m {
		rows = append(rows, usageRow{k, u})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].u.Mem != rows[j].u.Mem {
			return rows[i].u.Mem > rows[j].u.Mem
		}
		return rows[i].name < rows[j].name
	})
	if len(rows) == 0 {
		return ok("No metrics found.\n", "0 rows")
	}
	table := [][]string{{"NAME", "CPU(m)", "MEMORY(Mi)"}}
	for i, r := range rows {
		if i == MaxListRows {
			break
		}
		table = append(table, []string{r.name, strconv.FormatInt(r.u.CPU, 10), strconv.FormatInt(r.u.Mem>>20, 10)})
	}
	out := alignRows(table)
	shown := len(table) - 1
	if len(rows) > shown {
		out += fmt.Sprintf("... truncated at %d rows; narrow with a namespace\n", MaxListRows)
	}
	return ok(out, plural(shown, "row"))
}

// ---- helm ----

func helmTarget(a args) *outcome {
	if a.Namespace == "" || !kube.ValidNamespace(a.Namespace) {
		o := bad("namespace", "is required and must be a valid namespace name")
		return &o
	}
	if !kube.ValidReleaseName(a.Name) || a.Name == "" {
		o := bad("name", "is not a valid Helm release name")
		return &o
	}
	return nil
}

const helmWhat = "Helm releases (stored in Secrets)"

func helmRows(infos []kube.HelmInfo, withNS bool) string {
	head := []string{"NAME", "REVISION", "STATUS", "CHART", "APP VERSION", "UPDATED", "DESCRIPTION"}
	if withNS {
		head = append([]string{"NAMESPACE"}, head...)
	}
	table := [][]string{head}
	for i, h := range infos {
		if i == MaxListRows {
			break
		}
		line := []string{h.Name, strconv.Itoa(h.Revision), h.Status, h.Chart, h.AppVersion, h.Updated.UTC().Format(time.RFC3339), clip(h.Description, 120)}
		if withNS {
			line = append([]string{h.Namespace}, line...)
		}
		table = append(table, line)
	}
	out := alignRows(table)
	if len(infos) > MaxListRows {
		out += fmt.Sprintf("... truncated at %d rows; narrow with a namespace\n", MaxListRows)
	}
	return out
}

func (t *Toolbox) helmList(ctx context.Context, a args) outcome {
	if !kube.ValidNamespace(a.Namespace) {
		return bad("namespace", "is not a valid namespace name")
	}
	infos, _, err := t.r.HelmReleases(ctx, a.Namespace)
	if err != nil {
		return kerr(err, "read", helmWhat, scopeOf(a.Namespace, true))
	}
	if len(infos) == 0 {
		return ok("No Helm releases found.\n", "0 releases")
	}
	sort.SliceStable(infos, func(i, j int) bool {
		if infos[i].Namespace != infos[j].Namespace {
			return infos[i].Namespace < infos[j].Namespace
		}
		return infos[i].Name < infos[j].Name
	})
	return ok(helmRows(infos, a.Namespace == ""), plural(len(infos), "release"))
}

func (t *Toolbox) helmHistory(ctx context.Context, a args) outcome {
	if bo := helmTarget(a); bo != nil {
		return *bo
	}
	infos, err := t.r.HelmHistory(ctx, a.Namespace, a.Name)
	if err != nil {
		return kerr(err, "read", helmWhat, scopeOf(a.Namespace, true))
	}
	if len(infos) == 0 {
		return fail("not found", "not found (404)")
	}
	return ok(helmRows(infos, false), plural(len(infos), "revision"))
}

func (t *Toolbox) helmRelease(ctx context.Context, a args, onRead func(ns, name string, err error)) (*kube.HelmRelease, *outcome) {
	if bo := helmTarget(a); bo != nil {
		return nil, bo
	}
	rev, okR := intArg(a.Revision, 0, 1<<20)
	if !okR {
		o := bad("revision", "must be a whole number >= 0")
		return nil, &o
	}
	rel, err := t.r.HelmGet(ctx, a.Namespace, a.Name, int(rev))
	if onRead != nil {
		onRead(a.Namespace, a.Name, err)
	}
	if err != nil {
		o := kerr(err, "read", helmWhat, scopeOf(a.Namespace, true))
		return nil, &o
	}
	return rel, nil
}

func (t *Toolbox) helmValues(ctx context.Context, a args) outcome {
	rel, bo := t.helmRelease(ctx, a, t.onHelm)
	if bo != nil {
		return *bo
	}
	y, _ := rel.ValuesYAML(a.All)
	// Values routinely hold passwords: always filtered, whatever the toolbox setting.
	var v any
	_ = yaml.Unmarshal([]byte(y), &v)
	v = maskSecretValues(v)
	b, _ := yaml.Marshal(v)
	out := Redact(string(b))
	return ok(out, plural(lineCount(out), "line"))
}

// maskSecretValues is RedactObject for Helm values, which hold credentials in
// any shape: the whole value under a key that looks secret (a map or list as
// well as a string or number) is replaced, not only the strings inside it. The
// tool has no step-up like the web endpoint that shows the real values, so it
// must never return them.
func maskSecretValues(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if looksSecretKey(k) {
				switch s := e.(type) {
				case nil, bool:
					continue
				case string:
					if !isSecretValue(s) {
						continue
					}
				}
				x[k] = Redacted
				continue
			}
			if s, ok := e.(string); ok {
				x[k] = Redact(s)
				continue
			}
			x[k] = maskSecretValues(e)
		}
		RedactObject(x)
		return x
	case []any:
		for i, e := range x {
			if s, ok := e.(string); ok {
				x[i] = Redact(s)
				continue
			}
			x[i] = maskSecretValues(e)
		}
		return x
	}
	return v
}

func (t *Toolbox) helmManifest(ctx context.Context, a args) outcome {
	rel, bo := t.helmRelease(ctx, a, nil)
	if bo != nil {
		return *bo
	}
	m, _ := kube.MaskManifest(rel.Manifest)
	m = t.maybeRedact(m)
	return ok(m, plural(lineCount(m), "line"))
}
