// Package diag is the quick cluster diagnostic of the header: node health,
// failing pods, the API server and recent Warning events, read with one
// identity's own credentials. The classification is plain functions of the
// objects, so it is tested without a cluster; Compute only reads and calls
// them. It never reads logs, and every list is paged and capped.
package diag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Severities, worst last. "info" is shown in the panel but does not colour the header line.
const (
	SevOK   = "ok"
	SevInfo = "info"
	SevWarn = "warn"
	SevCrit = "crit"
)

func rank(sev string) int {
	switch sev {
	case SevInfo:
		return 1
	case SevWarn:
		return 2
	case SevCrit:
		return 3
	}
	return 0
}

func worse(a, b string) string {
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// Section statuses.
const (
	StatusOK       = "ok"
	StatusNoAccess = "no_access" // the user may not read it
	StatusTimeout  = "timeout"   // the check took longer than its time box
	StatusError    = "error"
	StatusSkipped  = "skipped" // not read: Options.ClusterOnly
)

// Limits: the cost of one report is a handful of list pages, never more.
const (
	NodePage    = 200
	NodePages   = 5 // 1000 nodes
	PodPage     = 500
	PodPages    = 8 // 4000 pods
	EventPage   = 500
	EventPages  = 4 // 2000 warnings
	MaxFindings = 60
	EventWindow = 15 * time.Minute
	PendingAge  = 5 * time.Minute
	OOMWindow   = 15 * time.Minute
	maxText     = 240
)

// Latency and error-rate thresholds for the API server, from the requests k9w itself made.
const (
	minRequests   = 5
	LatencyWarn   = 1 * time.Second
	LatencyCrit   = 5 * time.Second
	ErrorPctWarn  = 5
	ErrorPctCrit  = 25
	EventsWarnMin = 5
)

// Object names the object a finding is about, so the page can link to it.
type Object struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Finding is one thing the diagnostic found.
type Finding struct {
	Severity string  `json:"severity"`
	Kind     string  `json:"kind"`
	Message  string  `json:"message"`
	Count    int     `json:"count,omitempty"`
	Object   *Object `json:"object,omitempty"`
}

// Section is the result of one category.
type Section struct {
	Status   string         `json:"status"`
	Severity string         `json:"severity"`
	Message  string         `json:"message,omitempty"`
	Counts   map[string]int `json:"counts,omitempty"`
	Findings []Finding      `json:"findings"`
	// Truncated: more objects exist than were read; the counts cover what was read.
	Truncated bool `json:"truncated,omitempty"`
}

// API is what k9w measured of the API server on its own requests.
type API struct {
	Requests  int `json:"requests"`
	P50Ms     int `json:"p50Ms"`
	P95Ms     int `json:"p95Ms"`
	ErrorPct  int `json:"errorPct"`
	ProbeCode int `json:"probeCode,omitempty"`
}

// Report is the whole diagnostic of one cluster, for one identity and namespace scope.
type Report struct {
	At        time.Time `json:"at"`
	Namespace string    `json:"namespace"`
	Severity  string    `json:"severity"`
	Nodes     Section   `json:"nodes"`
	Pods      Section   `json:"pods"`
	APIServer Section   `json:"api"`
	Events    Section   `json:"events"`
	Latency   API       `json:"latency"`
	// K9W holds problems of k9w itself shown to administrators only (a
	// failed scheduled backup); nil when there is none. The server adds it
	// per request, after the shared report.
	K9W *Section `json:"k9w,omitempty"`
}

// Reader is what the diagnostic reads; *kube.Client implements it.
type Reader interface {
	ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error)
	HealthText(ctx context.Context, path string) (int, string, error)
	CanList(ctx context.Context, gvr kube.GVR, ns string) error
	RequestStats() kube.ReqStats
}

// Options of Compute.
type Options struct {
	// Namespace scopes pods and events; "" is all namespaces.
	Namespace string
	// Hide reports objects (namespace and name) the user must not learn about
	// (protected namespaces, k9w's own objects); nil hides none.
	Hide func(ns, name string) bool
	// Timeout is the time box of each category (default 4 s).
	Timeout time.Duration
	Now     func() time.Time
	// ClusterOnly reads the nodes and the API server only: the pods and the events
	// (namespaced) are left out, as StatusSkipped. The cluster overview uses it for
	// an account whose roles are namespace-scoped.
	ClusterOnly bool
}

var (
	nodesGVR   = kube.GVR{Version: "v1", Resource: "nodes"}
	podsGVR    = kube.GVR{Version: "v1", Resource: "pods"}
	eventsGVR  = kube.GVR{Version: "v1", Resource: "events"}
	metricsGVR = kube.GVR{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}
)

// Compute runs the four checks in parallel, each in its own time box.
func Compute(ctx context.Context, r Reader, o Options) *Report {
	if o.Timeout <= 0 {
		o.Timeout = 4 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	now := o.Now()
	rep := &Report{At: now.UTC(), Namespace: o.Namespace}
	var wg sync.WaitGroup
	run := func(dst *Section, fn func(context.Context) (Section, error)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, o.Timeout)
			defer cancel()
			s, err := fn(cctx)
			if err != nil {
				s = failed(cctx, err)
			}
			if s.Findings == nil {
				s.Findings = []Finding{}
			}
			*dst = s
		}()
	}
	run(&rep.Nodes, func(c context.Context) (Section, error) { return checkNodes(c, r, now) })
	if o.ClusterOnly {
		rep.Pods = Section{Status: StatusSkipped, Severity: SevOK, Findings: []Finding{}}
		rep.Events = Section{Status: StatusSkipped, Severity: SevOK, Findings: []Finding{}}
	} else {
		run(&rep.Pods, func(c context.Context) (Section, error) { return checkPods(c, r, o, now) })
		run(&rep.Events, func(c context.Context) (Section, error) { return checkEvents(c, r, o, now) })
	}
	run(&rep.APIServer, func(c context.Context) (Section, error) { return checkAPI(c, r) })
	wg.Wait()
	// The requests of the checks above are in the window now.
	rep.Latency, rep.APIServer = latency(r.RequestStats(), rep.APIServer)
	if rep.APIServer.Status == StatusTimeout {
		rep.APIServer.Severity = SevWarn // a slow API server is a finding, a slow list is not
	}
	rep.Severity = SevOK
	for _, s := range []Section{rep.Nodes, rep.Pods, rep.Events, rep.APIServer} {
		rep.Severity = worse(rep.Severity, s.Severity)
	}
	if rep.Severity == SevInfo {
		rep.Severity = SevOK
	}
	return rep
}

// failed turns a read error into a section that says what happened, without
// the server's wording (it may name objects the user is not meant to learn of).
func failed(ctx context.Context, err error) Section {
	s := Section{Severity: SevInfo, Findings: []Finding{}}
	switch {
	case isForbidden(err):
		s.Status = StatusNoAccess
		s.Message = "you may not read this"
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		s.Status = StatusTimeout
		s.Message = "the check timed out"
	default:
		s.Status = StatusError
		s.Message = "could not be read"
		if se, ok := kube.AsStatus(err); ok {
			s.Message = fmt.Sprintf("could not be read (%d)", se.Code)
		}
	}
	return s
}

func isForbidden(err error) bool {
	se, ok := kube.AsStatus(err)
	return ok && (se.Code == http.StatusForbidden || se.Code == http.StatusUnauthorized)
}

// listAll reads pages of gvr until the end or maxPages; truncated says there was more.
// A continue token that expired ends the list as truncated, not as failed.
func listAll(ctx context.Context, r Reader, gvr kube.GVR, ns string, sel kube.Selectors, page, maxPages int, each func(json.RawMessage)) (truncated bool, err error) {
	cont := ""
	for i := 0; i < maxPages; i++ {
		l, err := r.ListPage(ctx, gvr, ns, sel, page, cont)
		if err != nil {
			if i > 0 {
				if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusGone {
					return true, nil
				}
			}
			return false, err
		}
		for _, it := range l.Items {
			each(it)
		}
		if cont = l.Continue; cont == "" {
			return false, nil
		}
	}
	return true, nil
}

func capText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxText {
		s = strings.ToValidUTF8(s[:maxText], "") + "…"
	}
	return s
}

// sortFindings puts the worst first, then by kind and object; the list is cut to MaxFindings.
func sortFindings(fs []Finding) []Finding {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if rank(a.Severity) != rank(b.Severity) {
			return rank(a.Severity) > rank(b.Severity)
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return objKey(a.Object) < objKey(b.Object)
	})
	if len(fs) > MaxFindings {
		fs = fs[:MaxFindings]
	}
	return fs
}

func objKey(o *Object) string {
	if o == nil {
		return ""
	}
	return o.Namespace + "/" + o.Name
}

// Worse returns the worse of two severities.
func Worse(a, b string) string { return worse(a, b) }

// WithK9W returns a copy of r with the findings about k9w itself (for an
// administrator), its severity raised to theirs. r itself is shared and stays
// as it is.
func WithK9W(r *Report, findings []Finding) *Report {
	if r == nil || len(findings) == 0 {
		return r
	}
	sec := &Section{Status: StatusOK, Severity: SevOK, Findings: findings}
	for _, f := range findings {
		sec.Severity = worse(sec.Severity, f.Severity)
	}
	cp := *r
	cp.K9W = sec
	cp.Severity = worse(cp.Severity, sec.Severity)
	return &cp
}
