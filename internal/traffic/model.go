// Package traffic turns OpenTelemetry service-graph and OBI network-flow
// Prometheus metrics into a scoped service traffic map.
//
// Pre-filter Prometheus results may be cached across users in internal/promcache;
// every response built for a user must pass through FilterScope with the
// namespaces that user's own identity can list.
package traffic

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Bounds and limits.
const (
	// MaxEdges bounds the edges returned in one filtered map.
	MaxEdges = 2000
	// MaxLabelLen bounds any untrusted label value kept from Prometheus.
	MaxLabelLen = 128
	// MaxAddrLen bounds a peer address before resolution.
	MaxAddrLen = 253
	// MaxNodeIDLen bounds a node ID accepted in query parameters.
	MaxNodeIDLen = 512
)

// Window is one of the fixed lookback windows offered by the traffic map.
type Window string

const (
	Window15m Window = "15m"
	Window1h  Window = "1h"
	Window24h Window = "24h"
	Window7d  Window = "7d"
)

// AllWindows is the ordered list of valid windows.
var AllWindows = []Window{Window15m, Window1h, Window24h, Window7d}

// ParseWindow validates raw against the fixed window list (empty -> 15m).
func ParseWindow(raw string) (Window, error) {
	if raw == "" {
		return Window15m, nil
	}
	switch Window(raw) {
	case Window15m, Window1h, Window24h, Window7d:
		return Window(raw), nil
	default:
		return "", fmt.Errorf("window must be one of 15m, 1h, 24h, 7d")
	}
}

// TTL returns the cache freshness for w: 30 s for 15m/1h, 5 min for 24h/7d.
func (w Window) TTL() time.Duration {
	switch w {
	case Window24h, Window7d:
		return 5 * time.Minute
	default:
		return 30 * time.Second
	}
}

// Duration returns the wall duration of w.
func (w Window) Duration() time.Duration {
	switch w {
	case Window1h:
		return time.Hour
	case Window24h:
		return 24 * time.Hour
	case Window7d:
		return 7 * 24 * time.Hour
	default:
		return 15 * time.Minute
	}
}

// Source names which metrics adapter produced an edge or map.
type Source string

const (
	SourceOTel    Source = "otel"
	SourceOBI     Source = "obi"
	SourceOTelOBI Source = "otel+obi"
)

// SourceMode is the configured per-cluster source preference ("auto"|"otel"|"obi").
type SourceMode string

const (
	ModeAuto SourceMode = "auto"
	ModeOTel SourceMode = "otel"
	ModeOBI  SourceMode = "obi"
)

// NormalizeSourceMode turns a config string into a valid SourceMode (default auto).
func NormalizeSourceMode(raw string) SourceMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "otel":
		return ModeOTel
	case "obi":
		return ModeOBI
	default:
		return ModeAuto
	}
}

// Code classifies an empty or unavailable traffic map response.
type Code string

const (
	CodeNoSource    Code = "no_source"
	CodeNoSeries    Code = "no_series"
	CodeNoLabels    Code = "no_labels"
	CodeNoTraffic   Code = "no_traffic"
	CodeUnreachable Code = "unreachable"
)

// NodeKind is the kind of a node in the traffic map.
type NodeKind string

const (
	NodeDeployment      NodeKind = "Deployment"
	NodeStatefulSet     NodeKind = "StatefulSet"
	NodeDaemonSet       NodeKind = "DaemonSet"
	NodeService         NodeKind = "Service"
	NodeExternal        NodeKind = "External"
	NodeOtherNamespaces NodeKind = "OtherNamespaces"
	NodeUntracedCaller  NodeKind = "UntracedCaller"
	NodeUnresolved      NodeKind = "Unresolved"
)

// IsK8s reports whether k is a namespaced Kubernetes object kind.
func (k NodeKind) IsK8s() bool {
	switch k {
	case NodeDeployment, NodeStatefulSet, NodeDaemonSet, NodeService:
		return true
	default:
		return false
	}
}

// ParseK8sKind validates a Kubernetes object kind accepted by /focus and /callers.
func ParseK8sKind(raw string) (NodeKind, error) {
	switch NodeKind(raw) {
	case NodeDeployment, NodeStatefulSet, NodeDaemonSet, NodeService:
		return NodeKind(raw), nil
	default:
		return "", errors.New("kind must be Deployment, StatefulSet, DaemonSet or Service")
	}
}

// EdgeKind classifies what kind of communication an edge carries.
type EdgeKind string

const (
	EdgeRequest   EdgeKind = "request"
	EdgeDatabase  EdgeKind = "database"
	EdgeMessaging EdgeKind = "messaging"
	EdgeNetwork   EdgeKind = "network"
)

// Node is one vertex in a traffic map.
type Node struct {
	ID        string   `json:"id"`
	Kind      NodeKind `json:"kind"`
	Namespace string   `json:"namespace,omitempty"`
	Name      string   `json:"name,omitempty"`
	Traced    bool     `json:"traced"`
	// Ready and Desired count the pods of a workload; absent for anything else.
	Ready   *int `json:"ready,omitempty"`
	Desired *int `json:"desired,omitempty"`
}

// NodeID builds the canonical node ID: Kind/namespace/name for a Kubernetes
// object, or Kind (or Kind/name for named External/Unresolved) otherwise.
func NodeID(kind NodeKind, ns, name string) string {
	if kind.IsK8s() {
		return string(kind) + "/" + ns + "/" + name
	}
	if (kind == NodeExternal || kind == NodeUnresolved) && name != "" {
		return string(kind) + "/" + name
	}
	return string(kind)
}

// ParsedNodeID is the parsed representation of a node ID query parameter.
type ParsedNodeID struct {
	Kind      NodeKind
	Namespace string
	Name      string
}

// ParseNodeID validates a node ID sent on /api/traffic/edge.
func ParseNodeID(raw string) (ParsedNodeID, error) {
	if raw == "" || len(raw) > MaxNodeIDLen {
		return ParsedNodeID{}, errors.New("invalid node id")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return ParsedNodeID{}, errors.New("invalid node id")
		}
	}
	switch raw {
	case string(NodeOtherNamespaces):
		return ParsedNodeID{Kind: NodeOtherNamespaces}, nil
	case string(NodeUntracedCaller):
		return ParsedNodeID{Kind: NodeUntracedCaller}, nil
	case string(NodeExternal):
		return ParsedNodeID{Kind: NodeExternal}, nil
	case string(NodeUnresolved):
		return ParsedNodeID{Kind: NodeUnresolved}, nil
	}
	if name, ok := strings.CutPrefix(raw, string(NodeExternal)+"/"); ok {
		if name == "" || len(name) > MaxLabelLen || strings.Contains(name, "/") {
			return ParsedNodeID{}, errors.New("invalid external node id")
		}
		return ParsedNodeID{Kind: NodeExternal, Name: name}, nil
	}
	if name, ok := strings.CutPrefix(raw, string(NodeUnresolved)+"/"); ok {
		if name == "" || len(name) > MaxAddrLen {
			return ParsedNodeID{}, errors.New("invalid unresolved node id")
		}
		return ParsedNodeID{Kind: NodeUnresolved, Name: name}, nil
	}
	parts := strings.Split(raw, "/")
	if len(parts) != 3 {
		return ParsedNodeID{}, errors.New("invalid node id")
	}
	kind, err := ParseK8sKind(parts[0])
	if err != nil {
		return ParsedNodeID{}, err
	}
	if !kube.ValidNamespace(parts[1]) || !kube.ValidName(parts[2]) {
		return ParsedNodeID{}, errors.New("invalid node id")
	}
	return ParsedNodeID{Kind: kind, Namespace: parts[1], Name: parts[2]}, nil
}

// Edge is one relationship between two nodes in a traffic map.
// Absent (nil) figures mean "not measured by this source", never zero.
type Edge struct {
	From        string   `json:"from"`
	To          string   `json:"to"`
	Kind        EdgeKind `json:"kind"`
	RPS         *float64 `json:"rps,omitempty"`
	FailedRatio *float64 `json:"failedRatio,omitempty"`
	BytesPerSec *float64 `json:"bytesPerSec,omitempty"`
	Source      Source   `json:"source"`
	Directed    bool     `json:"directed"`
}

// Map is the response of GET /api/traffic and GET /api/traffic/focus.
type Map struct {
	Supported bool     `json:"supported"`
	Code      Code     `json:"code,omitempty"`
	Message   string   `json:"message,omitempty"`
	Source    Source   `json:"source,omitempty"`
	Window    Window   `json:"window"`
	Windows   []Window `json:"windows"`
	AsOf      string   `json:"asOf,omitempty"`
	Stale     bool     `json:"stale,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	Focus     string   `json:"focus,omitempty"`
	Nodes     []Node   `json:"nodes"`
	Edges     []Edge   `json:"edges"`
	Quiet     []Node   `json:"quiet"`
}

// EdgePoint is one point in the time series of GET /api/traffic/edge.
type EdgePoint struct {
	T           int64    `json:"t"`
	RPS         *float64 `json:"rps,omitempty"`
	FailedRatio *float64 `json:"failedRatio,omitempty"`
	BytesPerSec *float64 `json:"bytesPerSec,omitempty"`
}

// EdgeDetail is the response of GET /api/traffic/edge. p50 and p95 are in seconds.
type EdgeDetail struct {
	From      string      `json:"from"`
	To        string      `json:"to"`
	Window    Window      `json:"window"`
	Supported bool        `json:"supported"`
	P50       *float64    `json:"p50,omitempty"`
	P95       *float64    `json:"p95,omitempty"`
	Points    []EdgePoint `json:"points"`
}

// Caller is one incoming caller returned by GET /api/traffic/callers.
type Caller struct {
	Node        Node     `json:"node"`
	RPS         *float64 `json:"rps,omitempty"`
	BytesPerSec *float64 `json:"bytesPerSec,omitempty"`
}

// Callers is the response of GET /api/traffic/callers (fixed 24h window).
type Callers struct {
	Supported       bool     `json:"supported"`
	Code            Code     `json:"code,omitempty"`
	Message         string   `json:"message,omitempty"`
	Window          Window   `json:"window"`
	Callers         []Caller `json:"callers"`
	OtherNamespaces bool     `json:"otherNamespaces"`
	UntracedCaller  bool     `json:"untracedCaller"`
}

// cleanLabel strips control characters, trims whitespace, and caps rune length.
func cleanLabel(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		if n >= maxLen {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// validRate reports whether v is a finite non-negative rate within sane bounds.
func validRate(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1e15
}

// validLatency reports whether v is a finite non-negative latency in seconds.
func validLatency(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 86400
}

func floatPtr(v float64) *float64 {
	x := v
	return &x
}

func canonicalPair(a, b string) (string, string) {
	if a <= b {
		return a, b
	}
	return b, a
}

// EmptyMap builds an empty Map response with non-nil slices.
func EmptyMap(win Window, supported bool, code Code, msg string) Map {
	return Map{
		Supported: supported,
		Code:      code,
		Message:   msg,
		Window:    win,
		Windows:   append([]Window(nil), AllWindows...),
		Nodes:     []Node{},
		Edges:     []Edge{},
		Quiet:     []Node{},
	}
}
