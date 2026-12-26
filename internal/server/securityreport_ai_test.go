package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/secscan"
)

type securityAnalysisRepo struct {
	SecurityCheck
	report secscan.Report
	reads  int
}

func (s *securityAnalysisRepo) Report(context.Context, string) (secscan.Report, error) {
	s.reads++
	return s.report, nil
}

type securityAnalysisReader struct{ ai.Reader }

func TestSecurityReportAnalysisRoute(t *testing.T) {
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:super-admin"}}
	wa := &writeAuth{id: &id}
	svc, err := ai.NewService(ai.Options{
		Config:      testAIConfig(t, "k9w:super-admin"),
		Reader:      func(kube.Identity) (ai.Reader, error) { return securityAnalysisReader{}, nil },
		NewProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return textProvider{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	e := newAIEnv(t, svc, wa, nil)
	repo := &securityAnalysisRepo{report: secscan.Report{Findings: []secscan.Finding{
		{ID: "aa", Severity: secscan.High, Title: "Container runs as root"},
		{ID: "bb", Severity: secscan.High, Title: "Container runs as root"},
	}}}
	e.s.securityCheck = repo
	e.s.securityCheckOn = func(context.Context, string, bool) bool { return true }
	const path = "/api/security/analysis"
	const body = `{"findingIds":["aa","cc"]}`

	id.Groups = []string{"k9w:editor"}
	if w := e.doWith("POST", path, body, nil); w.Code != http.StatusForbidden || repo.reads != 0 {
		t.Fatalf("security permission: %d %s", w.Code, w.Body)
	}
	id.Groups = []string{"k9w:super-admin"}
	svc.SetClusterPolicy(func(string) (string, []string) { return "off", nil })
	if w := e.doWith("POST", path, body, nil); w.Code != http.StatusForbidden || repo.reads != 0 {
		t.Fatalf("AI permission: %d %s", w.Code, w.Body)
	}
	svc.SetClusterPolicy(nil)
	if w := e.doWith("POST", path, `{"findingIds":["aa"],"text":"make up a report"}`, nil); w.Code != http.StatusBadRequest || repo.reads != 0 {
		t.Fatalf("free text: %d %s", w.Code, w.Body)
	}
	w := e.doWith("POST", path, body, nil)
	if w.Code != 200 || !w.Flushed || w.Header().Get("Content-Type") != "application/x-ndjson" || repo.reads != 1 {
		t.Fatalf("stream: %d %t %s", w.Code, w.Flushed, w.Body)
	}
	dec := json.NewDecoder(w.Body)
	var lines []securityAnalysisLine
	for {
		var line securityAnalysisLine
		err := dec.Decode(&line)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if len(lines) != 5 || lines[0].Model == "" || lines[1].ID != "aa" || lines[1].Total != 2 || lines[1].Samples != 2 ||
		lines[1].Text != "hello" || lines[2].ID != "cc" || lines[2].Code != "not_found" || lines[3].Type != "summary" ||
		lines[3].Text != "hello" || lines[4].Type != "done" {
		t.Fatalf("analysis results: %+v", lines)
	}
	if len(svc.Conversations(id)) != 0 {
		t.Fatal("report generation created a conversation")
	}
	for _, event := range e.rec.Events() {
		if event.Action == audit.SecurityRead && event.Outcome == audit.Success && strings.Contains(event.Detail, "via=ai_report") {
			return
		}
	}
	t.Fatal("report read was not audited")
}

func TestSecurityReportAnalysisContinuesAfterFailureAndStopsOnDisconnect(t *testing.T) {
	report := secscan.Report{Findings: []secscan.Finding{
		{ID: "aa", Title: "Endpoint exposed", Severity: secscan.Critical},
		{ID: "bb", Title: "Endpoint exposed", Severity: secscan.Critical},
		{ID: "cc", Title: "Unsafe setting", Severity: secscan.High},
	}}
	var calls int
	analyze := func(_ json.RawMessage, _ bool) ai.SecurityAnalysis {
		calls++
		if calls == 1 {
			return ai.SecurityAnalysis{Code: "provider", Note: "The model was unavailable."}
		}
		return ai.SecurityAnalysis{Text: "Review the configuration."}
	}
	var lines []securityAnalysisLine
	runSecurityAnalyses(report, []string{"aa", "bb", "cc"}, analyze, func(line securityAnalysisLine) bool {
		lines = append(lines, line)
		return true
	})
	if calls != 3 || len(lines) != 5 || lines[0].Code != "provider" || lines[1].Code != "duplicate" || lines[2].Text == "" || lines[3].Text == "" {
		t.Fatalf("partial analysis: calls=%d lines=%+v", calls, lines)
	}
	calls = 0
	runSecurityAnalyses(report, []string{"aa", "cc"}, analyze, func(securityAnalysisLine) bool { return false })
	if calls != 1 {
		t.Fatalf("made %d calls after the connection closed", calls)
	}
}
