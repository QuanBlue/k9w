// Package pulses samples Kubernetes resource health counts and cluster CPU/memory
// usage in the background and keeps 24 hours of in-memory history per cluster for
// the :pulses dashboard.
//
// Each namespaced kind is listed once across all namespaces via the Table API;
// per-namespace counts are tallied from each row's namespace metadata at zero
// extra API calls. PersistentVolumes are cluster-scoped and also tracked by
// ClaimNamespace so protected namespaces can be excluded per caller.
package pulses

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Kind identifies one of the resource kinds shown on the :pulses dashboard.
type Kind int

const (
	KindDeployments Kind = iota
	KindReplicaSets
	KindStatefulSets
	KindDaemonSets
	KindPods
	KindEvents
	KindJobs
	KindPersistentVolumes
	NumKinds
)

// KindSpec describes how a Pulses kind is listed and classified.
type KindSpec struct {
	Kind       Kind
	ID         string
	GVR        kube.GVR
	Namespaced bool
	Judge      string // "ready", "pod", "event", "job", "pv"
	MaxPages   int
}

// Kinds lists the 8 resource kinds of :pulses in dashboard order.
var Kinds = [NumKinds]KindSpec{
	{Kind: KindDeployments, ID: "deployments", GVR: kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, Namespaced: true, Judge: "ready", MaxPages: 4},
	{Kind: KindReplicaSets, ID: "replicasets", GVR: kube.GVR{Group: "apps", Version: "v1", Resource: "replicasets"}, Namespaced: true, Judge: "ready", MaxPages: 4},
	{Kind: KindStatefulSets, ID: "statefulsets", GVR: kube.GVR{Group: "apps", Version: "v1", Resource: "statefulsets"}, Namespaced: true, Judge: "ready", MaxPages: 4},
	{Kind: KindDaemonSets, ID: "daemonsets", GVR: kube.GVR{Group: "apps", Version: "v1", Resource: "daemonsets"}, Namespaced: true, Judge: "ready", MaxPages: 4},
	{Kind: KindPods, ID: "pods", GVR: kube.GVR{Group: "", Version: "v1", Resource: "pods"}, Namespaced: true, Judge: "pod", MaxPages: 8},
	{Kind: KindEvents, ID: "events", GVR: kube.GVR{Group: "", Version: "v1", Resource: "events"}, Namespaced: true, Judge: "event", MaxPages: 4},
	{Kind: KindJobs, ID: "jobs", GVR: kube.GVR{Group: "batch", Version: "v1", Resource: "jobs"}, Namespaced: true, Judge: "job", MaxPages: 4},
	{Kind: KindPersistentVolumes, ID: "persistentvolumes", GVR: kube.GVR{Group: "", Version: "v1", Resource: "persistentvolumes"}, Namespaced: false, Judge: "pv", MaxPages: 4},
}

// Count is a healthy/unhealthy pair for one kind.
type Count struct {
	OK  int32
	Bad int32
}

// KindCounts holds the cluster-wide total and per-namespace (or per-claim-namespace
// for PersistentVolumes) breakdown of one kind in a single sample.
type KindCounts struct {
	Total Count
	ByNS  map[string]Count
}

var (
	reError = regexp.MustCompile(`(?i)err|backoff|fail|oomkilled|evicted|unknown|invalid|lost|deadline|notready|unhealthy|unreachable|^false$|^under\b`)
	reOK    = regexp.MustCompile(`(?i)^(running|active|bound|ready|available|true|healthy|established|complete|deployed|ok)$`)
	reDone  = regexp.MustCompile(`(?i)^(completed|succeeded|released|superseded|uninstalled)$|^collecting data `)
	rePVOK  = regexp.MustCompile(`(?i)^(bound|available)$`)
	reRatio = regexp.MustCompile(`^(\d+)/(\d+)$`)
)

type rowState int

const (
	stOK rowState = iota
	stWarn
	stErr
	stDone
	stTerm
)

func statusClass(text string) rowState {
	if reError.MatchString(text) {
		return stErr
	}
	if text == "Terminating" {
		return stTerm
	}
	if reOK.MatchString(text) {
		return stOK
	}
	if reDone.MatchString(text) {
		return stDone
	}
	return stWarn
}

func parseRatio(s string) (a, b int, ok bool) {
	m := reRatio.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, false
	}
	x, err1 := strconv.Atoi(m[1])
	y, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return x, y, true
}

func cellText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if math.Trunc(x) == x {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return ""
	}
}

func cellAt(cells []json.RawMessage, idx int) string {
	if idx < 0 || idx >= len(cells) {
		return ""
	}
	return cellText(cells[idx])
}

func findCol(cols []kube.Column, names ...string) int {
	for i, c := range cols {
		u := strings.ToUpper(c.Name)
		for _, n := range names {
			if u == n {
				return i
			}
		}
	}
	return -1
}

// rowClassifier judges whether a single Table row is healthy (true) or unhealthy (false).
// The rules mirror web/src/pulses.ts and web/src/table/status.ts.
func rowClassifier(judge string, cols []kube.Column) func([]json.RawMessage) bool {
	statusCol := findCol(cols, "STATUS", "PHASE", "STATE")
	readyCol := findCol(cols, "READY")
	desiredCol := findCol(cols, "DESIRED")
	typeCol := findCol(cols, "TYPE")
	completionsCol := findCol(cols, "COMPLETIONS")

	switch judge {
	case "pod":
		return func(cells []json.RawMessage) bool {
			st := stOK
			switch {
			case statusCol >= 0:
				st = statusClass(cellAt(cells, statusCol))
				if st == stOK && readyCol >= 0 {
					rt := cellAt(cells, readyCol)
					if a, b, ok := parseRatio(rt); (ok && a < b) || rt == "false" {
						st = stWarn
					}
				}
			case typeCol >= 0 && cellAt(cells, typeCol) == "Warning":
				st = stErr
			case completionsCol >= 0:
				if a, b, ok := parseRatio(cellAt(cells, completionsCol)); ok {
					if a >= b {
						st = stDone
					} else {
						st = stWarn
					}
				}
			case readyCol >= 0:
				if a, b, ok := parseRatio(cellAt(cells, readyCol)); ok && a < b {
					st = stWarn
				}
			}
			return st != stErr && st != stWarn
		}
	case "ready":
		return func(cells []json.RawMessage) bool {
			if readyCol < 0 {
				return true
			}
			t := cellAt(cells, readyCol)
			if a, b, ok := parseRatio(t); ok {
				return a >= b
			}
			if desiredCol >= 0 {
				d, errD := strconv.ParseFloat(strings.TrimSpace(cellAt(cells, desiredCol)), 64)
				n, errN := strconv.ParseFloat(strings.TrimSpace(t), 64)
				if errD == nil && errN == nil && !math.IsNaN(d) && !math.IsNaN(n) {
					return n >= d
				}
			}
			return true
		}
	case "job":
		return func(cells []json.RawMessage) bool {
			return statusCol < 0 || statusClass(cellAt(cells, statusCol)) != stErr
		}
	case "pv":
		return func(cells []json.RawMessage) bool {
			return statusCol >= 0 && rePVOK.MatchString(cellAt(cells, statusCol))
		}
	case "event":
		return func(cells []json.RawMessage) bool {
			return typeCol < 0 || cellAt(cells, typeCol) != "Warning"
		}
	default:
		return func([]json.RawMessage) bool { return true }
	}
}

// accumulate classifies a page of Table rows into dst.
func accumulate(spec KindSpec, cols []kube.Column, rows []kube.Row, dst *KindCounts) {
	okFn := rowClassifier(spec.Judge, cols)
	for i := range rows {
		r := &rows[i]
		healthy := okFn(r.Cells)
		if healthy {
			dst.Total.OK++
		} else {
			dst.Total.Bad++
		}
		ns := r.Meta().Namespace
		if !spec.Namespaced {
			ns = r.ClaimNamespace
		}
		if ns != "" {
			if dst.ByNS == nil {
				dst.ByNS = map[string]Count{}
			}
			c := dst.ByNS[ns]
			if healthy {
				c.OK++
			} else {
				c.Bad++
			}
			dst.ByNS[ns] = c
		}
	}
}
