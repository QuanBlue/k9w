package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/secscan"
)

const (
	maxSecurityAnalysisGroups = 8
	maxSecurityAnalysisSample = 4
	securityAnalysisCall      = 40 * time.Second
	securityAnalysisTimeout   = (maxSecurityAnalysisGroups+1)*securityAnalysisCall + 20*time.Second
)

type securityProblemKey struct {
	title    string
	severity secscan.Severity
}

func securityProblemOf(f secscan.Finding) securityProblemKey {
	return securityProblemKey{title: f.Title, severity: f.Severity}
}

type securityAnalysisLine struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Model   string `json:"model,omitempty"`
	Samples int    `json:"samples,omitempty"`
	Total   int    `json:"total,omitempty"`
	ai.SecurityAnalysis
}

func readSecurityAnalysisIDs(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return nil, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<10))
	dec.DisallowUnknownFields()
	var body struct {
		IDs []string `json:"findingIds"`
	}
	err := dec.Decode(&body)
	if err == nil {
		_, err = dec.Token()
		if errors.Is(err, io.EOF) && len(body.IDs) > 0 && len(body.IDs) <= maxSecurityAnalysisGroups {
			for _, id := range body.IDs {
				if !validHexID(id) {
					writeError(w, http.StatusBadRequest, "bad_request", "use stored security finding IDs")
					return nil, false
				}
			}
			return body.IDs, true
		}
	}
	writeError(w, http.StatusBadRequest, "bad_request", "send one to eight security finding IDs")
	return nil, false
}

// securityReportAnalysis streams completed sections. The browser supplies only
// the IDs of representative findings in its report. The server loads all data
// itself, and a failed section can never overwrite the scanner's report.
func (s *Server) securityReportAnalysis(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.ai == nil {
		aiDisabled(w)
		return
	}
	info, err := s.ai.Info(id)
	if err != nil {
		s.securityAudit(r, id, audit.SecurityRead, audit.Denied, "via=ai_report")
		aiDisabled(w)
		return
	}
	i := slices.IndexFunc(info.Models, func(m ai.ModelInfo) bool { return !m.Unavailable })
	if i < 0 {
		writeError(w, http.StatusServiceUnavailable, "no_key", "No assistant model is available on this cluster.")
		return
	}
	model := info.Models[i]
	ids, ok := readSecurityAnalysisIDs(w, r)
	if !ok {
		return
	}
	ctx, cluster := r.Context(), securityClusterID(id.Cluster)
	report, err := s.visibleSecurityReport(ctx, id)
	if err != nil {
		s.securityAudit(r, id, audit.SecurityRead, audit.Failure, "via=ai_report")
		securityError(w, err)
		return
	}
	s.securityAudit(r, id, audit.SecurityRead, audit.Success, fmt.Sprintf("via=ai_report findings=%d", len(report.Findings)))

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(securityAnalysisTimeout + 5*time.Second))
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	enc := json.NewEncoder(w)
	send := func(line securityAnalysisLine) bool {
		return ctx.Err() == nil && enc.Encode(line) == nil && rc.Flush() == nil
	}
	if !send(securityAnalysisLine{Type: "start", Model: cmp.Or(model.Label, model.Ref)}) {
		return
	}
	analyze := func(data json.RawMessage, summary bool) ai.SecurityAnalysis {
		if !s.canReadSecurity(id, cluster) || !s.securityCheckOnFor(ctx, cluster, true) {
			return ai.SecurityAnalysis{Code: "forbidden", Note: "The security report is no longer available."}
		}
		call, cancel := context.WithTimeout(ctx, securityAnalysisCall)
		defer cancel()
		result := s.ai.AnalyzeSecurity(call, id, s.sourceIP(r), model.Ref, data, summary)
		if errors.Is(call.Err(), context.DeadlineExceeded) {
			return ai.SecurityAnalysis{Code: "timeout", Note: "The analysis took too long."}
		}
		return result
	}
	runSecurityAnalyses(report, ids, analyze, send)
}

type securitySummaryProblem struct {
	Title    string           `json:"title"`
	Severity secscan.Severity `json:"severity"`
	Category secscan.Category `json:"category"`
	Findings int              `json:"findings"`
	Accepted int              `json:"accepted"`
	Exposure secscan.Exposure `json:"exposure"`
}

func runSecurityAnalyses(report secscan.Report, ids []string, analyze func(json.RawMessage, bool) ai.SecurityAnalysis, send func(securityAnalysisLine) bool) {
	byID := make(map[string]secscan.Finding, len(report.Findings))
	groups := make(map[securityProblemKey][]secscan.Finding)
	for _, f := range report.Findings {
		byID[f.ID] = f
		key := securityProblemOf(f)
		groups[key] = append(groups[key], f)
	}
	// The caller nominates the snapshot IDs, but cannot set their priorities.
	priority := func(id string) int {
		switch byID[id].Severity {
		case secscan.Critical:
			return 0
		case secscan.High:
			return 1
		case secscan.Medium:
			return 2
		case secscan.Low:
			return 3
		default:
			return 4
		}
	}
	ids = slices.Clone(ids)
	slices.SortStableFunc(ids, func(a, b string) int { return cmp.Compare(priority(a), priority(b)) })
	seen := make(map[securityProblemKey]bool)
	var facts []securitySummaryProblem
	var stopped *ai.SecurityAnalysis
	for _, id := range ids {
		line := securityAnalysisLine{Type: "problem", ID: id}
		f, ok := byID[id]
		switch {
		case !ok:
			line.Code, line.Note = "not_found", "This finding is no longer in the current security report."
		case seen[securityProblemOf(f)]:
			line.Code, line.Note = "duplicate", "This problem was already requested."
		case stopped != nil:
			line.SecurityAnalysis = *stopped
		default:
			key := securityProblemOf(f)
			seen[key] = true
			group := groups[key]
			line.Total = len(group)
			accepted := 0
			for _, member := range group {
				if member.Accepted != nil {
					accepted++
				}
			}
			title := []rune(f.Title)
			if len(title) > 180 {
				title = append(title[:180], '…')
			}
			facts = append(facts, securitySummaryProblem{string(title), f.Severity, f.Category, len(group), accepted, f.Exposure})

			data, n := securityAnalysisData(f, group, report.Advice, accepted)
			line.Samples = n
			line.SecurityAnalysis = analyze(data, false)
			// Further attempts cannot help after a policy or usage refusal.
			switch line.Code {
			case "rate_limited", "forbidden", "no_key", "blocked":
				result := line.SecurityAnalysis
				stopped = &result
			}
		}
		if !send(line) {
			return
		}
	}
	summary := securityAnalysisLine{Type: "summary"}
	switch {
	case stopped != nil:
		summary.SecurityAnalysis = *stopped
	case len(facts) == 0:
		summary.Code, summary.Note = "not_found", "No requested problems were available for analysis."
	default:
		data, _ := json.Marshal(struct {
			Problems     []securitySummaryProblem `json:"problems"`
			ProblemCount int                      `json:"visibleProblemCount"`
			State        string                   `json:"scanState"`
			Gaps         int                      `json:"scanGaps"`
			Truncated    int                      `json:"omittedFindings"`
		}{facts, len(groups), report.State, len(report.Gaps), report.Truncated})
		summary.SecurityAnalysis = analyze(data, true)
	}
	if send(summary) {
		send(securityAnalysisLine{Type: "done"})
	}
}

func securityAnalysisData(first secscan.Finding, group []secscan.Finding, advice map[string]secscan.Advice, accepted int) (json.RawMessage, int) {
	body := struct {
		Total    int              `json:"findingCount"`
		Accepted int              `json:"acceptedCount"`
		Examples []securityAIData `json:"examples"`
	}{Total: len(group), Accepted: accepted}
	add := func(f secscan.Finding) (json.RawMessage, bool) {
		body.Examples = append(body.Examples, securityFindingData(f, advice))
		raw, err := json.Marshal(body)
		if err != nil || len(raw) > ai.MaxSecurityReportData {
			body.Examples = body.Examples[:len(body.Examples)-1]
			return nil, false
		}
		return raw, true
	}
	data, _ := add(first)
	for _, f := range group {
		if len(body.Examples) >= maxSecurityAnalysisSample {
			break
		}
		if f.ID == first.ID {
			continue
		}
		if next, ok := add(f); ok {
			data = next
		}
	}
	return data, len(body.Examples)
}
