package diag

import (
	"context"
	"encoding/json"
	"time"
)

type nodeJSON struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"conditions"`
	} `json:"status"`
}

// nodeProblems are the conditions that are a problem when True.
var nodeProblems = []string{"DiskPressure", "MemoryPressure", "PIDPressure", "NetworkUnavailable"}

// classifyNode returns the findings of one node: NotReady (critical), a
// pressure condition (warning), and being cordoned (information).
func classifyNode(n nodeJSON) []Finding {
	obj := &Object{Kind: "Node", Name: n.Metadata.Name}
	var out []Finding
	ready, known := false, false
	reason := ""
	for _, c := range n.Status.Conditions {
		if c.Type == "Ready" {
			known = true
			ready = c.Status == "True"
			reason = capText(c.Reason + " " + c.Message)
		}
	}
	if !ready {
		msg := "not ready"
		if !known {
			msg = "has no Ready condition"
		} else if reason != "" {
			msg = "not ready: " + reason
		}
		out = append(out, Finding{Severity: SevCrit, Kind: "NotReady", Message: msg, Object: obj})
	}
	for _, c := range n.Status.Conditions {
		for _, p := range nodeProblems {
			if c.Type == p && c.Status == "True" {
				msg := p
				if m := capText(c.Message); m != "" {
					msg = m
				}
				out = append(out, Finding{Severity: SevWarn, Kind: p, Message: msg, Object: obj})
			}
		}
	}
	if n.Spec.Unschedulable {
		out = append(out, Finding{Severity: SevInfo, Kind: "Cordoned", Message: "cordoned: no new pods are scheduled here", Object: obj})
	}
	return out
}

func checkNodes(ctx context.Context, r Reader, _ time.Time) (Section, error) {
	var nodes []nodeJSON
	trunc, err := listAll(ctx, r, nodesGVR, "", sel0, NodePage, NodePages, func(raw json.RawMessage) {
		var n nodeJSON
		if json.Unmarshal(raw, &n) == nil {
			nodes = append(nodes, n)
		}
	})
	if err != nil {
		return Section{}, err
	}
	return summariseNodes(nodes, trunc), nil
}

func summariseNodes(nodes []nodeJSON, trunc bool) Section {
	s := Section{Status: StatusOK, Severity: SevOK, Truncated: trunc, Counts: map[string]int{"total": len(nodes), "notReady": 0, "pressure": 0, "cordoned": 0}}
	var fs []Finding
	for _, n := range nodes {
		under := false
		for _, f := range classifyNode(n) {
			fs = append(fs, f)
			s.Severity = worse(s.Severity, f.Severity)
			switch f.Kind {
			case "NotReady":
				s.Counts["notReady"]++
			case "Cordoned":
				s.Counts["cordoned"]++
			default:
				under = true
			}
		}
		if under {
			s.Counts["pressure"]++
		}
	}
	s.Findings = sortFindings(fs)
	return s
}
