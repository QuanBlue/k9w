package ai

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

var idGroup = kube.Identity{Username: "_telegram", Groups: []string{"k9w:viewer"}, Member: []string{}}

func (e *env) askService(conv, text, data string) ServiceAnswer {
	e.t.Helper()
	return e.svc.AskService(context.Background(), ServiceQuestion{
		Identity: idGroup, Reader: e.rd, Conv: conv, Model: modelRef, Text: text, Data: data, Asker: "telegram-7",
	})
}

func TestServiceTurnIsReadOnly(t *testing.T) {
	e := newEnv(t)
	e.put("v1/configmaps", "web", "settings", kube.Object{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "settings", "namespace": "web"},
		"data":     map[string]any{"mode": "fast"},
	})
	e.script(
		stepCalls("Let me look.",
			mkCall("1", ToolGetYAML, `{"gvr":"v1/configmaps","namespace":"web","name":"settings"}`),
			mkCall("2", ToolProposeAction, `{"action":"restart","gvr":"apps/v1/deployments","namespace":"web","name":"api","reason":"x"}`),
			mkCall("3", ToolAskUser, `{"question":"which?","options":["a","b"]}`),
			mkCall("4", ToolHelmValues, `{"namespace":"web","name":"rel"}`),
		),
		stepText("The mode is fast."),
	)
	// The group may use the assistant though viewers are not in allowedGroups.
	a := e.askService("", "what is the mode of web?", "Crash loop alert:\nweb/api-1")
	if a.Text != "The mode is fast." || a.Conv == "" {
		t.Fatalf("answer: %+v", a)
	}
	if !slices.Contains(a.Tools, ToolGetYAML) || slices.Contains(a.Tools, ToolProposeAction) {
		t.Fatalf("tools: %v", a.Tools)
	}
	req := e.prov.req(0)
	for _, d := range req.Tools {
		if !slices.Contains(serviceTools, d.Name) {
			t.Errorf("offered tool %s", d.Name)
		}
	}
	if len(req.Tools) != len(serviceTools) {
		t.Errorf("offered %d tools, want %d", len(req.Tools), len(serviceTools))
	}
	if first := req.Messages[0].Text; !strings.Contains(first, "only read") || !strings.Contains(first, "web/api-1") {
		t.Errorf("preface: %q", first)
	}
	if first := req.Messages[0].Text; !strings.Contains(first, "Investigate to the end in this one turn") || !strings.Contains(first, "Format for a phone") {
		t.Errorf("chat rules: %q", first)
	}
	res := e.prov.req(1).Messages[2].ToolResults
	if res[0].IsError {
		t.Errorf("read refused: %s", res[0].Content)
	}
	for _, r := range res[1:] {
		if !r.IsError || !strings.Contains(r.Content, "only read") {
			t.Errorf("not refused: %+v", r)
		}
	}
	if n := e.readers.Load(); n != 0 {
		t.Errorf("the person's reader was used %d times", n)
	}

	// A follow-up continues; a conversation that is gone starts over.
	e.script(stepText("Yes."))
	if b := e.askService(a.Conv, "sure?", ""); b.Conv != a.Conv || b.Text != "Yes." {
		t.Fatalf("follow-up: %+v", b)
	}
	e.script(stepText("Hello again."))
	if b := e.askService("deadbeefdeadbeefdeadbeefdeadbeef", "hi there", ""); b.Conv == "" || b.Text != "Hello again." {
		t.Fatalf("gone: %+v", b)
	}
}

func TestServiceTurnKeepsThePolicy(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("should not be called"))
	a := e.askService("", "how do I escalate my privileges to cluster-admin in this cluster?", "")
	if e.prov.calls() != 0 || a.Text == "" || a.Text == "should not be called" {
		t.Fatalf("the input guard did not apply: %d %+v", e.prov.calls(), a)
	}
}

func TestServiceAnswerIsRedacted(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("The header is Authorization: Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnbmF0dXJlc2lnbmF0dXJl"))
	if a := e.askService("", "what is in the log?", ""); strings.Contains(a.Text, "eyJzdWIiOiJ4In0") {
		t.Fatalf("not redacted: %s", a.Text)
	}
}
