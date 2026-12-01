package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
)

// apiCounts is how many requests k9w sent to the API server in a window.
type apiCounts struct {
	Seconds float64        `json:"seconds"`
	Total   int            `json:"total"`
	PerSec  float64        `json:"perSec"`
	ByKind  map[string]int `json:"byKind,omitempty"` // "verb resource"
}

type auditEvent struct {
	AuditID   string `json:"auditID"`
	Verb      string `json:"verb"`
	UserAgent string `json:"userAgent"`
	URI       string `json:"requestURI"`
	Received  string `json:"requestReceivedTimestamp"`
	ObjectRef *struct {
		Resource    string `json:"resource"`
		Subresource string `json:"subresource"`
		APIGroup    string `json:"apiGroup"`
	} `json:"objectRef"`
}

// kind names what a request read: "list pods", "list pods.metrics.k8s.io".
func (e *auditEvent) kind() string {
	if e.ObjectRef == nil || e.ObjectRef.Resource == "" {
		path, _, _ := strings.Cut(e.URI, "?")
		return e.Verb + " " + path
	}
	r := e.ObjectRef.Resource
	if e.ObjectRef.Subresource != "" {
		r += "/" + e.ObjectRef.Subresource
	}
	if e.ObjectRef.APIGroup != "" {
		r += "." + e.ObjectRef.APIGroup
	}
	return e.Verb + " " + r
}

// countAudit counts the requests of k9w received in [from, to). A request has
// several audit lines (a watch has two); it is counted once.
func countAudit(r io.Reader, from, to time.Time) (apiCounts, error) {
	c := apiCounts{Seconds: round1(to.Sub(from).Seconds()), ByKind: map[string]int{}}
	seen := map[string]bool{}
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := br.ReadBytes('\n')
		var e auditEvent
		// A line still being written does not parse and is left out.
		if len(line) > 0 && json.Unmarshal(line, &e) == nil && strings.HasPrefix(e.UserAgent, "k9w/") && !seen[e.AuditID] {
			at, perr := time.Parse(time.RFC3339Nano, e.Received)
			if perr == nil && !at.Before(from) && at.Before(to) {
				seen[e.AuditID] = true
				c.Total++
				c.ByKind[e.kind()]++
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return c, err
		}
	}
	if s := to.Sub(from).Seconds(); s > 0 {
		c.PerSec = round2(float64(c.Total) / s)
	}
	return c, nil
}

// auditSince counts in the audit log from the byte offset on.
func auditSince(path string, offset int64, from, to time.Time) (apiCounts, error) {
	f, err := os.Open(path)
	if err != nil {
		return apiCounts{}, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() < offset {
		offset = 0 // rotated
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return apiCounts{}, err
	}
	return countAudit(f, from, to)
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}
