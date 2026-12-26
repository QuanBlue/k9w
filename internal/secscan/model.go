// Package secscan checks a cluster for what an attacker could use: endpoints
// that answer without a login, images with known vulnerabilities, unsafe
// workload settings and too wide rights (docs/plans/security-check.md, ADR 0033).
//
// Two rules hold for the whole package. Nothing read from a workload is kept:
// a Finding has names, paths, statuses and fixed texts, never a value or a
// part of an answer. And what could not be checked is a Gap, never silence.
package secscan

import (
	"context"
	"net/url"
	"time"
)

// Severity orders findings.
type Severity string

// Severities, worst first.
const (
	Critical Severity = "critical"
	High     Severity = "high"
	Medium   Severity = "medium"
	Low      Severity = "low"
)

// Category groups findings on the page.
type Category string

// Categories.
const (
	CategoryEndpoint Category = "endpoint"
	CategoryImage    Category = "image"
	CategoryConfig   Category = "config"
	CategoryAccess   Category = "access"
)

// Exposure says from where a workload can be reached, derived from the
// configuration of the cluster and never tested from outside.
type Exposure string

// Exposures, widest first. ExposureNone is for objects without a network side.
const (
	ExposurePublic   Exposure = "public"
	ExposurePossible Exposure = "possible"
	ExposureCluster  Exposure = "cluster"
	ExposureNone     Exposure = ""
)

// Bounds.
const (
	// MaxFindings bounds the findings kept for one cluster, worst first.
	MaxFindings = 3000
	// MaxCVEs bounds the vulnerabilities listed in one image finding.
	MaxCVEs = 50
	// MaxAcceptDays bounds how long a risk can be accepted.
	MaxAcceptDays = 180
)

// ObjectRef names a Kubernetes object.
type ObjectRef struct {
	Group     string `json:"group,omitempty"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Finding is one thing to fix.
type Finding struct {
	// ID is stable between scans: a hash of the rule, the object and the
	// detail that tells two findings of one rule apart.
	ID       string   `json:"id"`
	Rule     string   `json:"rule"`
	Category Category `json:"category"`
	Severity Severity `json:"severity"`
	Exposure Exposure `json:"exposure,omitempty"`
	// Confirmed: a probe or a scanner saw it, it is not only read from settings.
	Confirmed bool      `json:"confirmed"`
	Object    ObjectRef `json:"object"`
	Container string    `json:"container,omitempty"`
	Title     string    `json:"title"`
	// Evidence are short lines of fixed text with names and paths.
	Evidence []string  `json:"evidence,omitempty"`
	Endpoint *Endpoint `json:"endpoint,omitempty"`
	Image    *Image    `json:"image,omitempty"`
	// Rotate are the Secrets and ConfigMaps whose content the workload could
	// have leaked through an open endpoint.
	Rotate    []ObjectRef `json:"rotate,omitempty"`
	FirstSeen time.Time   `json:"firstSeen"`
	LastSeen  time.Time   `json:"lastSeen"`
	Accepted  *Acceptance `json:"accepted,omitempty"`
}

// Endpoint is the network side of an endpoint finding.
type Endpoint struct {
	Service string `json:"service"`
	Port    int    `json:"port"`
	// Path was requested inside the cluster; PublicPath is the same endpoint as
	// the route shows it outside.
	Path       string `json:"path"`
	PublicPath string `json:"publicPath,omitempty"`
	Status     int    `json:"status"`
	// Fingerprint is the name of what the answer matched.
	Fingerprint string `json:"fingerprint"`
	// Via is the chain from the edge to the Service, outermost first.
	Via []ObjectRef `json:"via,omitempty"`
}

// Image is the image side of an image finding.
type Image struct {
	Ref     string         `json:"ref"`
	Digest  string         `json:"digest,omitempty"`
	Source  string         `json:"source"` // "trivy-operator" or "scanner"
	Scanned time.Time      `json:"scanned"`
	Counts  map[string]int `json:"counts"` // per Severity
	Fixable int            `json:"fixable"`
	CVEs    []CVE          `json:"cves,omitempty"` // worst first, at most MaxCVEs
	UsedBy  []ObjectRef    `json:"usedBy,omitempty"`
}

// CVE is one known vulnerability of an image.
type CVE struct {
	ID        string   `json:"id"`
	Package   string   `json:"package"`
	Installed string   `json:"installed,omitempty"`
	Fixed     string   `json:"fixed,omitempty"`
	Severity  Severity `json:"severity"`
	CVSS      float64  `json:"cvss,omitempty"`
	// EPSS is the estimated chance of exploitation in the next 30 days (0 to 1);
	// nil when it is not known.
	EPSS *float64 `json:"epss,omitempty"`
	// KEV: CISA lists it as exploited in the wild.
	KEV bool `json:"kev,omitempty"`
}

// Acceptance is a risk an administrator decided to live with for a while.
type Acceptance struct {
	By     string    `json:"by"`
	At     time.Time `json:"at"`
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
}

// Gap is a part that was not checked, with the reason in fixed text.
type Gap struct {
	Category Category   `json:"category"`
	Code     string     `json:"code"`
	Text     string     `json:"text"`
	Object   *ObjectRef `json:"object,omitempty"`
	Count    int        `json:"count,omitempty"`
}

// Advice is the text of a rule, written by us.
type Advice struct {
	Rule   string `json:"rule"`
	Risk   string `json:"risk"`
	Fix    string `json:"fix"`
	Sample string `json:"sample,omitempty"`
	Verify string `json:"verify,omitempty"`
}

// Report is what GET /api/security answers.
type Report struct {
	State    string            `json:"state"` // "never", "running", "ok" or "failed"
	Error    string            `json:"error,omitempty"`
	Started  *time.Time        `json:"started,omitempty"`
	Finished *time.Time        `json:"finished,omitempty"`
	Next     *time.Time        `json:"next,omitempty"`
	Findings []Finding         `json:"findings"`
	Resolved []Finding         `json:"resolved,omitempty"` // gone in the last 7 days
	Gaps     []Gap             `json:"gaps"`
	Checked  map[string]int    `json:"checked"` // workloads, services, routes, probes, images
	Advice   map[string]Advice `json:"advice"`  // the rules of Findings only
	// Truncated is how many findings were left out over MaxFindings.
	Truncated int `json:"truncated,omitempty"`
	// Progress is set while a scan runs.
	Progress *Progress `json:"progress,omitempty"`
	// Took is how many seconds the last finished scan needed.
	Took int `json:"took,omitempty"`
	// CanScan: the reader may scan and accept risks.
	CanScan bool `json:"canScan"`
}

// Reader gets one API path of a cluster (for example "/api/v1/services") with
// k9w's own account. An error of the API server keeps its status
// (apierrors.IsForbidden, IsNotFound work).
type Reader interface {
	Get(ctx context.Context, path string, query url.Values) ([]byte, error)
}

// Target is one address to probe. Path is from the fixed list, below a prefix.
type Target struct {
	Namespace, Service string
	Port               int
	TLS                bool
	// Addrs are the ready endpoint addresses the API server listed.
	Addrs []string
	Path  string
}

// Observation is all that is kept of an answer.
type Observation struct {
	Status int
	// Fingerprint is empty when nothing known was recognised.
	Fingerprint string
	// Links are the actuator endpoints named by an actuator index, limited to
	// the known names.
	Links []string
}

// Prober sends the fixed GET requests. ErrNotProbed means that this cluster
// cannot be probed (a Gap), another error that this target did not answer.
type Prober interface {
	Probe(ctx context.Context, t Target) (Observation, error)
}

// ImageReport is the scan result of one image.
type ImageReport struct {
	Digest  string
	Source  string
	Scanned time.Time
	Built   time.Time
	CVEs    []CVE
	// Error is a fixed text when the image could not be scanned.
	Error string
}

// ImageSource gives the scan results of images, by the reference as the pod has
// it. An image without a result is missing from the map.
type ImageSource interface {
	Images(ctx context.Context, cluster string, refs []string) (map[string]ImageReport, []Gap, error)
}

// Input is what one scan of one cluster needs. Prober and Images may be nil:
// the result then has a Gap for them.
type Input struct {
	Cluster string
	Reader  Reader
	Prober  Prober
	Images  ImageSource
	// SkipNamespaces are never probed (k9w's own is always one of them).
	SkipNamespaces []string
	Now            time.Time
}

// Result is one finished scan. The caller sets FirstSeen, Accepted and Resolved
// from what is stored.
type Result struct {
	Findings  []Finding
	Gaps      []Gap
	Checked   map[string]int
	ImageRefs []string // every image in use, for the scanner's list
	Truncated int
	// Answered has the endpointKey of every path this scan got a clear answer
	// for. Without a finding, such an endpoint is closed, whatever the Gaps say
	// about the rest of its workload or route.
	Answered map[string]bool
}
