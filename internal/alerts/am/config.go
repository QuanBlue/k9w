package am

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/alertmanager/pkg/labels"
	commoncfg "github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
	yaml "go.yaml.in/yaml/v3"
)

// The Alertmanager configuration of a cluster (ADR 0029 item 8) is the
// sections route, receivers, inhibit_rules and time_intervals of an
// alertmanager.yml, plus global.resolve_timeout. Receivers may only hold
// webhook_configs: k9w channels are bound to receivers outside the YAML
// (Bindings), so no chat secret is in it.

const (
	// MaxConfigBytes bounds the stored configuration, YAML and bindings.
	MaxConfigBytes = 64 << 10
	// MaxTemplateBytes bounds one custom title or text.
	MaxTemplateBytes = 8 << 10
	// maxChannelsPerReceiver bounds the channels of one binding.
	maxChannelsPerReceiver = 32
)

// TemplateOverride is a receiver's own message: Alertmanager template text
// for the title and the body. Empty parts take k9w's default rendering.
type TemplateOverride struct {
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
}

// Binding is what a receiver sends to besides its webhooks: k9w channels by ID.
type Binding struct {
	Channels []string          `json:"channels"`
	Template *TemplateOverride `json:"template,omitempty"`
}

// Bindings are keyed by receiver name.
type Bindings map[string]Binding

// Stored is the stored configuration of a cluster.
type Stored struct {
	YAML      string    `json:"yaml"`
	Bindings  Bindings  `json:"bindings,omitempty"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// ConfigError is a configuration the admin must correct; Line is 1-based
// and 0 when unknown.
type ConfigError struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

func (e *ConfigError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Message)
	}
	return e.Message
}

// Unwrap makes a ConfigError an ErrInvalid.
func (e *ConfigError) Unwrap() error { return ErrInvalid }

func cfgErr(line int, format string, a ...any) error {
	return &ConfigError{Line: line, Message: fmt.Sprintf(format, a...)}
}

// Checks are what the caller knows that the configuration refers to.
type Checks struct {
	// Channel says whether id is a channel of the cluster; nil accepts any.
	Channel func(id string) bool
	// URL checks a webhook address (netguard); nil accepts any http(s) URL.
	URL func(u string) error
	// Save also checks what a configuration in use is only checked for when
	// it is sent: the templates of a payload.
	Save bool
}

var allowedTop = []string{"global", "route", "receivers", "inhibit_rules", "time_intervals"}

// refusedHTTPKeys are http_config keys that read local files or leave the
// guarded dialer.
var refusedHTTPKeys = []string{"proxy_url", "proxy_from_environment", "proxy_connect_header", "no_proxy", "oauth2"}

var lineRE = regexp.MustCompile(`line (\d+)`)

// ParseConfig validates a configuration and its bindings and returns the
// configuration as upstream reads it.
func ParseConfig(text string, b Bindings, ck Checks) (*config.Config, error) {
	bj, _ := json.Marshal(b)
	if len(text)+len(bj) > MaxConfigBytes {
		return nil, cfgErr(0, "the configuration is larger than %d KiB", MaxConfigBytes>>10)
	}
	if strings.TrimSpace(text) == "" {
		return nil, cfgErr(0, "the configuration is empty")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, yamlErr(err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, cfgErr(1, "the configuration must be a mapping with route and receivers")
	}
	if err := checkShape(doc.Content[0]); err != nil {
		return nil, err
	}
	cfg, err := config.Load(text)
	if err != nil {
		return nil, yamlErr(err)
	}
	guardInhibitRules(cfg)
	for _, r := range cfg.Receivers {
		for i, w := range r.WebhookConfigs {
			// checkShape goes by the keys of the text, which can be written in
			// other ways (an alias, a merge, a tag): what counts is what
			// upstream read.
			if w.URLFile != "" {
				return nil, cfgErr(0, "receiver %q webhook %d: url_file is not supported", r.Name, i+1)
			}
			if err := checkHTTPConfig(w.HTTPConfig); err != nil {
				return nil, cfgErr(0, "receiver %q webhook %d: %v", r.Name, i+1, err)
			}
			if ck.Save {
				if err := checkPayload(w.Payload); err != nil {
					return nil, cfgErr(0, "receiver %q webhook %d: payload: %v", r.Name, i+1, err)
				}
			}
			u := string(w.URL)
			if strings.Contains(u, "{{") {
				return nil, cfgErr(0, "receiver %q webhook %d: the url cannot be a template", r.Name, i+1)
			}
			p, perr := url.Parse(u)
			if perr != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" || p.User != nil {
				return nil, cfgErr(0, "receiver %q webhook %d: the url must be an http or https address without credentials", r.Name, i+1)
			}
			if ck.URL != nil {
				if err := ck.URL(u); err != nil {
					return nil, cfgErr(0, "receiver %q webhook %d: %v", r.Name, i+1, err)
				}
			}
		}
	}
	if err := checkBindings(cfg, b, ck); err != nil {
		return nil, err
	}
	return cfg, nil
}

func yamlErr(err error) error {
	msg := err.Error()
	line := 0
	if m := lineRE.FindStringSubmatch(msg); m != nil {
		line, _ = strconv.Atoi(m[1])
	}
	msg = strings.TrimPrefix(msg, "yaml: ")
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	return &ConfigError{Line: line, Message: msg}
}

// checkShape refuses what k9w does not take from an alertmanager.yml.
func checkShape(root *yaml.Node) error {
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		switch k.Value {
		case "templates":
			return cfgErr(k.Line, "templates files are not used: set a receiver's message in k9w instead")
		case "global":
			if v.Kind != yaml.MappingNode {
				return cfgErr(k.Line, "global must be a mapping")
			}
			for j := 0; j+1 < len(v.Content); j += 2 {
				if v.Content[j].Value != "resolve_timeout" {
					return cfgErr(v.Content[j].Line, "global.%s is not used: only global.resolve_timeout is", v.Content[j].Value)
				}
			}
		case "receivers":
			if v.Kind != yaml.SequenceNode {
				continue // config.Load says what is wrong
			}
			for _, r := range v.Content {
				if err := checkReceiver(r); err != nil {
					return err
				}
			}
		default:
			if !slices.Contains(allowedTop, k.Value) {
				return cfgErr(k.Line, "%s is not used: only route, receivers, inhibit_rules, time_intervals and global.resolve_timeout are", k.Value)
			}
		}
	}
	return nil
}

func checkReceiver(r *yaml.Node) error {
	if r.Kind != yaml.MappingNode {
		return nil
	}
	for j := 0; j+1 < len(r.Content); j += 2 {
		k, v := r.Content[j], r.Content[j+1]
		switch k.Value {
		case "name":
		case "webhook_configs":
			if v.Kind != yaml.SequenceNode {
				continue
			}
			for _, w := range v.Content {
				if err := checkWebhook(w); err != nil {
					return err
				}
			}
		default:
			if strings.HasSuffix(k.Value, "_configs") {
				return cfgErr(k.Line, "%s is not supported: a receiver sends to webhooks and to the k9w channels bound to it", k.Value)
			}
			return cfgErr(k.Line, "receiver key %s is not used", k.Value)
		}
	}
	return nil
}

func checkWebhook(w *yaml.Node) error {
	if w.Kind != yaml.MappingNode {
		return nil
	}
	for j := 0; j+1 < len(w.Content); j += 2 {
		k, v := w.Content[j], w.Content[j+1]
		switch k.Value {
		case "url_file":
			return cfgErr(k.Line, "url_file is not supported: give the url")
		case "http_config":
			if err := checkHTTP(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkHTTP refuses file references and proxies anywhere in an http_config.
func checkHTTP(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for j := 0; j+1 < len(n.Content); j += 2 {
		k, v := n.Content[j], n.Content[j+1]
		if k.Value == "files" || strings.HasSuffix(k.Value, "_file") || strings.HasSuffix(k.Value, "_ref") || slices.Contains(refusedHTTPKeys, k.Value) {
			return cfgErr(k.Line, "http_config %s is not supported", k.Value)
		}
		if err := checkHTTP(v); err != nil {
			return err
		}
	}
	return nil
}

// checkHTTPConfig refuses what reads a file, a secret store or the environment,
// or leaves the guarded dialer. It compares with what is allowed, so that a
// field that upstream adds is refused until it is listed here.
func checkHTTPConfig(c *commoncfg.HTTPClientConfig) error {
	if c == nil {
		return nil
	}
	ok := commoncfg.HTTPClientConfig{BearerToken: c.BearerToken, FollowRedirects: c.FollowRedirects, EnableHTTP2: c.EnableHTTP2}
	if a := c.BasicAuth; a != nil {
		ok.BasicAuth = &commoncfg.BasicAuth{Username: a.Username, Password: a.Password}
	}
	if a := c.Authorization; a != nil {
		ok.Authorization = &commoncfg.Authorization{Type: a.Type, Credentials: a.Credentials}
	}
	t := c.TLSConfig
	ok.TLSConfig = commoncfg.TLSConfig{CA: t.CA, Cert: t.Cert, Key: t.Key, ServerName: t.ServerName, InsecureSkipVerify: t.InsecureSkipVerify, MinVersion: t.MinVersion, MaxVersion: t.MaxVersion}
	if h := c.HTTPHeaders; h != nil {
		ok.HTTPHeaders = &commoncfg.Headers{}
		if h.Headers != nil {
			ok.HTTPHeaders.Headers = make(map[string]commoncfg.Header, len(h.Headers))
		}
		for k, v := range h.Headers {
			ok.HTTPHeaders.Headers[k] = commoncfg.Header{Values: v.Values, Secrets: v.Secrets}
		}
	}
	if !reflect.DeepEqual(&ok, c) {
		return errors.New("http_config may not name files, references or a proxy")
	}
	return nil
}

// guardInhibitRules makes a rule whose source is one of k9w's own alerts take
// only the alerts that k9w raised. An alert from outside may have any name,
// and one named K9wClusterUnreachable would silence its whole cluster. The
// intake drops the k9w_ labels (ReservedLabel).
func guardInhibitRules(cfg *config.Config) {
	for i := range cfg.InhibitRules {
		r := &cfg.InhibitRules[i]
		for _, m := range r.SourceMatchers {
			if m.Name == LabelAlertname && m.Type == labels.MatchEqual && strings.HasPrefix(m.Value, "K9w") {
				own, _ := labels.NewMatcher(labels.MatchEqual, LabelSource, SourceBuiltin) // no expression, no error
				r.SourceMatchers = append(r.SourceMatchers, own)
				break
			}
		}
	}
}

// ReservedLabel says whether only k9w sets a label of this name.
func ReservedLabel(name string) bool { return strings.HasPrefix(name, "k9w_") }

func checkBindings(cfg *config.Config, b Bindings, ck Checks) error {
	names := map[string]bool{}
	for _, r := range cfg.Receivers {
		names[r.Name] = true
	}
	for name, bd := range b {
		if !names[name] {
			return cfgErr(0, "the channels are bound to receiver %q, which the configuration does not have", name)
		}
		if len(bd.Channels) > maxChannelsPerReceiver {
			return cfgErr(0, "receiver %q: at most %d channels", name, maxChannelsPerReceiver)
		}
		for _, id := range bd.Channels {
			if id == "" || (ck.Channel != nil && !ck.Channel(id)) {
				return cfgErr(0, "receiver %q: unknown channel %q", name, clip(id, 64))
			}
		}
		if t := bd.Template; t != nil {
			if len(t.Title) > MaxTemplateBytes || len(t.Text) > MaxTemplateBytes {
				return cfgErr(0, "receiver %q: a template is larger than %d KiB", name, MaxTemplateBytes>>10)
			}
			if err := CheckTemplate(t); err != nil {
				return cfgErr(0, "receiver %q: %v", name, err)
			}
		}
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// NormBindings drops duplicate channels and empty bindings.
func NormBindings(b Bindings) Bindings {
	out := Bindings{}
	for name, bd := range b {
		var chs []string
		for _, id := range bd.Channels {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(chs, id) {
				chs = append(chs, id)
			}
		}
		if t := bd.Template; t != nil && t.Title == "" && t.Text == "" {
			bd.Template = nil
		}
		bd.Channels = chs
		if bd.Channels == nil {
			bd.Channels = []string{}
		}
		out[name] = bd
	}
	return out
}

// DefaultInhibitRules are the inhibit_rules of the generated configuration,
// also offered to an admin whose configuration has none (ADR 0029 item 9).
//
// K9wClusterUnreachable is raised on the primary cluster with k9w_cluster
// naming the cluster; k9w puts a copy without that label into the engine of
// the unreachable cluster, where it inhibits everything else (equal on the
// absent k9w_cluster), while on the primary cluster it inhibits nothing.
const DefaultInhibitRules = `inhibit_rules:
  # k9w cannot reach the cluster: its other alerts say nothing new.
  - source_matchers: ['alertname="K9wClusterUnreachable"']
    target_matchers: ['alertname!="K9wClusterUnreachable"']
    equal: [k9w_cluster]
  # A node that is not ready explains the alerts of its pods.
  - source_matchers: ['alertname="K9wNodeNotReady"']
    target_matchers: ['pod=~".+"']
    equal: [node]
  - source_matchers: ['severity="critical"']
    target_matchers: ['severity="warning"']
    equal: [alertname, namespace]
  # kube-prometheus alerts win over k9w's built-in alert for the same object.
  - source_matchers: ['alertname="KubePodCrashLooping"']
    target_matchers: ['alertname="K9wCrashLoop"']
    equal: [namespace, pod]
  - source_matchers: ['alertname="KubePodNotReady"']
    target_matchers: ['alertname="K9wPodPending"']
    equal: [namespace, pod]
  - source_matchers: ['alertname="KubeDeploymentReplicasMismatch"']
    target_matchers: ['alertname="K9wWorkloadUnavailable"']
    equal: [namespace, deployment]
  - source_matchers: ['alertname="KubeJobFailed"']
    target_matchers: ['alertname="K9wJobFailed"']
    equal: [namespace, job_name]
  - source_matchers: ['alertname="KubeNodeNotReady"']
    target_matchers: ['alertname="K9wNodeNotReady"']
    equal: [node]
  - source_matchers: ['alertname="KubePersistentVolumeFillingUp"']
    target_matchers: ['alertname="K9wPVCUsage"']
    equal: [namespace, persistentvolumeclaim]
  - source_matchers: ['alertname="KubeHpaMaxedOut"']
    target_matchers: ['alertname="K9wHPAMaxed"']
    equal: [namespace, horizontalpodautoscaler]
  - source_matchers: ['alertname="KubeContainerWaiting"']
    target_matchers: ['alertname="K9wImagePull"']
    equal: [namespace, pod]
`

// DefaultYAML is the configuration k9w generates from its settings while
// none is stored: one receiver with every enabled channel, grouped by
// alertname, and the default inhibit rules.
func DefaultYAML(t Timing) string {
	return fmt.Sprintf(`route:
  receiver: %s
  group_by: [alertname]
  group_wait: %s
  group_interval: %s
  repeat_interval: %s
receivers:
  - name: %s
%s`, DefaultReceiver, model.Duration(t.GroupWait), model.Duration(t.GroupInterval), model.Duration(t.RepeatInterval), DefaultReceiver, DefaultInhibitRules)
}

// DefaultConfig is DefaultYAML read by upstream.
func DefaultConfig(t Timing) *config.Config {
	cfg, err := config.Load(DefaultYAML(t))
	if err != nil {
		panic("am: the default configuration does not load: " + err.Error())
	}
	guardInhibitRules(cfg)
	return cfg
}

// MaxRepeat is the longest repeat_interval of the routing tree.
func MaxRepeat(cfg *config.Config) time.Duration {
	var walk func(r *dispatch.Route) time.Duration
	walk = func(r *dispatch.Route) time.Duration {
		m := r.RouteOpts.RepeatInterval
		for _, c := range r.Routes {
			m = max(m, walk(c))
		}
		return m
	}
	return walk(dispatch.NewRoute(cfg.Route, nil))
}

// ErrNoConfig: no configuration is stored for the cluster.
var ErrNoConfig = errors.New("am: no configuration")
