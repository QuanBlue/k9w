package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/kube"
)

// fakeReader is a Reader whose behaviour each test sets with function fields.
type fakeReader struct {
	resources      func(ctx context.Context) ([]kube.APIResource, error)
	lookup         func(ctx context.Context, g kube.GVR) (kube.APIResource, bool, error)
	listTable      func(ctx context.Context, g kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error)
	getObject      func(ctx context.Context, g kube.GVR, ns, name string) (kube.Object, error)
	describe       func(ctx context.Context, g kube.GVR, ns, name string) (string, error)
	logs           func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error)
	podMet         func(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error)
	nodeMet        func(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error)
	helmList       func(ctx context.Context, ns string) ([]kube.HelmInfo, string, error)
	helmHist       func(ctx context.Context, ns, name string) ([]kube.HelmInfo, error)
	helmGet        func(ctx context.Context, ns, name string, rev int) (*kube.HelmRelease, error)
	rollbackAccess func(ctx context.Context, ns, cur, tgt string) ([]kube.Access, error)
	canList        func(ctx context.Context, g kube.GVR, ns string) error
}

func (f *fakeReader) CanList(ctx context.Context, g kube.GVR, ns string) error {
	if f.canList == nil {
		return nil
	}
	return f.canList(ctx, g, ns)
}

var errNoFake = errors.New("fake: not set")

func (f *fakeReader) Resources(ctx context.Context) ([]kube.APIResource, error) {
	if f.resources == nil {
		return nil, errNoFake
	}
	return f.resources(ctx)
}

func (f *fakeReader) Lookup(ctx context.Context, g kube.GVR) (kube.APIResource, bool, error) {
	if f.lookup == nil {
		return kube.APIResource{Group: g.Group, Version: g.Version, Resource: g.Resource, Namespaced: g.Resource != "nodes"}, true, nil
	}
	return f.lookup(ctx, g)
}

func (f *fakeReader) ListTable(ctx context.Context, g kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	if f.listTable == nil {
		return nil, errNoFake
	}
	return f.listTable(ctx, g, ns, sel, cont)
}

func (f *fakeReader) GetObject(ctx context.Context, g kube.GVR, ns, name string) (kube.Object, error) {
	if f.getObject == nil {
		return nil, errNoFake
	}
	return f.getObject(ctx, g, ns, name)
}

func (f *fakeReader) Describe(ctx context.Context, g kube.GVR, ns, name string) (string, error) {
	if f.describe == nil {
		return "", errNoFake
	}
	return f.describe(ctx, g, ns, name)
}

func (f *fakeReader) Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
	if f.logs == nil {
		return nil, errNoFake
	}
	return f.logs(ctx, ns, pod, o)
}

func (f *fakeReader) PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	if f.podMet == nil {
		return nil, errNoFake
	}
	return f.podMet(ctx, ns, sel)
}

func (f *fakeReader) NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error) {
	if f.nodeMet == nil {
		return nil, errNoFake
	}
	return f.nodeMet(ctx, sel)
}

func (f *fakeReader) HelmReleases(ctx context.Context, ns string) ([]kube.HelmInfo, string, error) {
	if f.helmList == nil {
		return nil, "", errNoFake
	}
	return f.helmList(ctx, ns)
}

func (f *fakeReader) HelmHistory(ctx context.Context, ns, name string) ([]kube.HelmInfo, error) {
	if f.helmHist == nil {
		return nil, errNoFake
	}
	return f.helmHist(ctx, ns, name)
}

func (f *fakeReader) RollbackAccess(ctx context.Context, ns, cur, tgt string) ([]kube.Access, error) {
	if f.rollbackAccess == nil {
		return nil, nil
	}
	return f.rollbackAccess(ctx, ns, cur, tgt)
}

func (f *fakeReader) HelmGet(ctx context.Context, ns, name string, rev int) (*kube.HelmRelease, error) {
	if f.helmGet == nil {
		return nil, errNoFake
	}
	return f.helmGet(ctx, ns, name, rev)
}

func call(name, input string) ToolCall {
	return ToolCall{ID: "c1", Name: name, Input: json.RawMessage(input)}
}

func run(t *testing.T, f *fakeReader, redact bool, name, input string) (ToolResult, ToolEvent) {
	t.Helper()
	tb := NewToolbox(f, redact)
	tb.EnableHelmValues(nil)
	res, ev := tb.Run(context.Background(), call(name, input))
	if res.CallID != "c1" || ev.Call != "c1" || ev.Name != name {
		t.Fatalf("ids not carried: %+v %+v", res, ev)
	}
	if res.IsError != (ev.State == "error") || (ev.State != "ok" && ev.State != "error") {
		t.Fatalf("event state %q does not match IsError %v", ev.State, res.IsError)
	}
	return res, ev
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func table(cols []string, rows ...[]any) *kube.Table {
	t := &kube.Table{Kind: "Table"}
	for _, c := range cols {
		t.Columns = append(t.Columns, kube.Column{Name: c})
	}
	for _, r := range rows {
		var row kube.Row
		for _, c := range r {
			row.Cells = append(row.Cells, raw(c))
		}
		if len(r) > 0 {
			row.Object.Metadata.Name, _ = r[0].(string)
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func status(code int, reason string) error {
	return fmt.Errorf("get https://x?token=SECRET: %w", &kube.StatusError{Code: code, Reason: reason, Message: "m"})
}

// ---- definitions ----

func TestToolDefs(t *testing.T) {
	a, _ := json.Marshal(ToolDefsWith(true))
	b, _ := json.Marshal(ToolDefsWith(true))
	if !bytes.Equal(a, b) {
		t.Fatal("ToolDefs is not deterministic")
	}
	defs := ToolDefsWith(true)
	want := []string{ToolListKinds, ToolList, ToolGetYAML, ToolDescribe, ToolEvents, ToolLogs, ToolUsage,
		ToolHelmList, ToolHelmHistory, ToolHelmValues, ToolHelmManifest, ToolAskUser, ToolProposeAction}
	if len(defs) != len(want) {
		t.Fatalf("got %d tools", len(defs))
	}
	for i, d := range defs {
		if d.Name != want[i] {
			t.Errorf("tool %d is %q, want %q", i, d.Name, want[i])
		}
		if len(d.Description) < 40 {
			t.Errorf("%s: description too short", d.Name)
		}
		var s struct {
			Type       string                    `json:"type"`
			Properties map[string]map[string]any `json:"properties"`
			Required   []string                  `json:"required"`
			Extra      *bool                     `json:"additionalProperties"`
		}
		if err := json.Unmarshal(d.Schema, &s); err != nil {
			t.Fatalf("%s: schema is not JSON: %v", d.Name, err)
		}
		if s.Type != "object" || s.Extra == nil || *s.Extra {
			t.Errorf("%s: schema must be an object with additionalProperties false", d.Name)
		}
		if len(s.Required) != len(s.Properties) {
			t.Errorf("%s: %d required for %d properties", d.Name, len(s.Required), len(s.Properties))
		}
		for _, r := range s.Required {
			if _, ok := s.Properties[r]; !ok {
				t.Errorf("%s: required %q is not a property", d.Name, r)
			}
		}
		for n, p := range s.Properties {
			if p["description"] == nil || p["type"] == nil {
				t.Errorf("%s.%s: needs type and description", d.Name, n)
			}
		}
		if IsInteractive(d.Name) != (i >= 11) {
			t.Errorf("IsInteractive(%s) wrong", d.Name)
		}
	}
	if !strings.Contains(defs[12].Description, "does NOT execute") {
		t.Error("propose_action must say it does not execute")
	}
}

// ---- happy paths ----

func TestListKinds(t *testing.T) {
	f := &fakeReader{resources: func(context.Context) ([]kube.APIResource, error) {
		return []kube.APIResource{
			{Group: "apps", Version: "v1", Resource: "deployments", Kind: "Deployment", Namespaced: true, ShortNames: []string{"deploy"}},
			{Version: "v1", Resource: "nodes", Kind: "Node", ShortNames: []string{"no"}},
		}, nil
	}}
	res, ev := run(t, f, true, ToolListKinds, `{}`)
	want := "apps/v1/deployments  Deployment  namespaced  deploy\nv1/nodes  Node  cluster  no\n"
	if res.Content != want || ev.Note != "2 kinds" || ev.Target == "" {
		t.Errorf("got %q %+v", res.Content, ev)
	}
}

func TestList(t *testing.T) {
	var gotNS string
	var gotSel kube.Selectors
	f := &fakeReader{listTable: func(_ context.Context, g kube.GVR, ns string, sel kube.Selectors, _ string) (*kube.Table, error) {
		gotNS, gotSel = ns, sel
		tb := table([]string{"Name", "Ready", "Status"}, []any{"api-1", "1/1", "Running"}, []any{"db", "0/1", nil})
		tb.Rows[0].Object.Metadata.Namespace = "default"
		tb.Rows[1].Object.Metadata.Namespace = "prod"
		tb.Columns = append(tb.Columns, kube.Column{Name: "IP", Priority: 1})
		for i := range tb.Rows {
			tb.Rows[i].Cells = append(tb.Rows[i].Cells, raw("10.0.0.1"))
		}
		return tb, nil
	}}
	res, ev := run(t, f, true, ToolList, `{"gvr":"v1/pods","namespace":"","label_selector":"app=api","field_selector":""}`)
	want := "NAMESPACE  NAME   READY  STATUS\ndefault    api-1  1/1    Running\nprod       db     0/1\n"
	if res.Content != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Content, want)
	}
	if ev.Note != "2 rows" || ev.Target != "pods in all namespaces" || gotNS != "" || gotSel.Label != "app=api" {
		t.Errorf("%+v %q %+v", ev, gotNS, gotSel)
	}
	res, ev = run(t, f, true, ToolList, `{"gvr":"v1/pods","namespace":"default","label_selector":"","field_selector":""}`)
	if strings.Contains(res.Content, "NAMESPACE") || ev.Target != "pods in default" || gotNS != "default" {
		t.Errorf("namespaced list: %q %+v", res.Content, ev)
	}
}

func TestListClusterScopedIgnoresNamespace(t *testing.T) {
	var gotNS = "unset"
	f := &fakeReader{
		lookup: func(context.Context, kube.GVR) (kube.APIResource, bool, error) {
			return kube.APIResource{Resource: "nodes"}, true, nil
		},
		listTable: func(_ context.Context, _ kube.GVR, ns string, _ kube.Selectors, _ string) (*kube.Table, error) {
			gotNS = ns
			return table([]string{"Name"}, []any{"n1"}), nil
		},
	}
	res, _ := run(t, f, true, ToolList, `{"gvr":"v1/nodes","namespace":"default","label_selector":"","field_selector":""}`)
	if gotNS != "" || res.Content != "NAME\nn1\n" {
		t.Errorf("ns %q content %q", gotNS, res.Content)
	}
}

func TestListEmpty(t *testing.T) {
	f := &fakeReader{listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		return table([]string{"Name"}), nil
	}}
	res, ev := run(t, f, true, ToolList, `{"gvr":"v1/pods","namespace":"x","label_selector":"","field_selector":""}`)
	if res.IsError || ev.Note != "0 rows" || !strings.Contains(res.Content, "No resources") {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestListTruncationAndPaging(t *testing.T) {
	pages := 0
	f := &fakeReader{listTable: func(_ context.Context, _ kube.GVR, _ string, _ kube.Selectors, cont string) (*kube.Table, error) {
		pages++
		var rows [][]any
		for i := 0; i < 120; i++ {
			rows = append(rows, []any{fmt.Sprintf("p%d-%d", pages, i)})
		}
		tb := table([]string{"Name"}, rows...)
		tb.Metadata.Continue = fmt.Sprintf("next%d", pages)
		if pages == 3 {
			tb.Metadata.Continue = ""
		}
		if pages > 1 && cont != fmt.Sprintf("next%d", pages-1) {
			t.Errorf("page %d got cont %q", pages, cont)
		}
		return tb, nil
	}}
	res, ev := run(t, f, true, ToolList, `{"gvr":"v1/pods","namespace":"d","label_selector":"","field_selector":""}`)
	if pages != 2 || ev.Note != "200 rows" {
		t.Errorf("pages %d note %q", pages, ev.Note)
	}
	if !strings.HasSuffix(res.Content, "... truncated at 200 rows; narrow with a selector or namespace\n") {
		t.Errorf("no truncation line: %q", res.Content[len(res.Content)-80:])
	}
	if got := strings.Count(res.Content, "\n"); got != 1+200+1 {
		t.Errorf("lines %d", got)
	}

	// Exactly the limit on the last page: nothing is cut.
	pages = 0
	f.listTable = func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		var rows [][]any
		for i := 0; i < MaxListRows; i++ {
			rows = append(rows, []any{fmt.Sprint(i)})
		}
		return table([]string{"Name"}, rows...), nil
	}
	res, _ = run(t, f, true, ToolList, `{"gvr":"v1/pods","namespace":"d","label_selector":"","field_selector":""}`)
	if strings.Contains(res.Content, "truncated") {
		t.Error("exact limit must not say truncated")
	}
}

func TestEvents(t *testing.T) {
	var gotSel kube.Selectors
	var gotNS string
	f := &fakeReader{listTable: func(_ context.Context, g kube.GVR, ns string, sel kube.Selectors, _ string) (*kube.Table, error) {
		if g.String() != "v1/events" {
			t.Errorf("gvr %v", g)
		}
		gotSel, gotNS = sel, ns
		var rows [][]any
		for i := 0; i < 150; i++ {
			rows = append(rows, []any{fmt.Sprintf("%dm", i+1), "Warning", "BackOff", fmt.Sprintf("pod/e%d", i), "msg"})
		}
		return table([]string{"Last Seen", "Type", "Reason", "Object", "Message"}, rows...), nil
	}}
	res, ev := run(t, f, true, ToolEvents, `{"namespace":"default","involved_name":"api","involved_kind":"Pod","only_warnings":true}`)
	if gotSel.Field != "involvedObject.name=api,involvedObject.kind=Pod,type=Warning" || gotNS != "default" {
		t.Errorf("selector %+v ns %q", gotSel, gotNS)
	}
	lines := strings.Split(strings.TrimSpace(res.Content), "\n")
	// header + 100 rows + footer
	if len(lines) != 102 || ev.Note != "100 events" {
		t.Fatalf("%d lines, note %q", len(lines), ev.Note)
	}
	if !strings.HasPrefix(lines[1], "100m") || !strings.HasPrefix(lines[100], "1m") {
		t.Errorf("order: %q ... %q", lines[1], lines[100])
	}
	if !strings.Contains(lines[101], "newest 100 of 150 events") {
		t.Errorf("footer %q", lines[101])
	}

	gotSel = kube.Selectors{}
	run(t, f, true, ToolEvents, `{"namespace":"","involved_name":"","involved_kind":"","only_warnings":false}`)
	if gotSel.Field != "" {
		t.Errorf("selector %+v", gotSel)
	}
}

func TestGetYAMLMasksSecretEvenWithoutRedact(t *testing.T) {
	f := &fakeReader{getObject: func(_ context.Context, _ kube.GVR, ns, name string) (kube.Object, error) {
		return kube.Object{
			"apiVersion": "v1", "kind": "Secret",
			"metadata": map[string]any{"name": name, "namespace": ns, "managedFields": []any{"x"},
				"annotations": map[string]any{"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"p":"aHVudGVyMg=="}}`}},
			"data": map[string]any{"password": "aHVudGVyMg=="},
		}, nil
	}}
	for _, redact := range []bool{false, true} {
		res, ev := run(t, f, redact, ToolGetYAML, `{"gvr":"v1/secrets","namespace":"default","name":"db"}`)
		if res.IsError || strings.Contains(res.Content, "aHVudGVyMg") || strings.Contains(res.Content, "managedFields") ||
			!strings.Contains(res.Content, "password: '********'") && !strings.Contains(res.Content, "password: ********") {
			t.Errorf("redact=%v: %q", redact, res.Content)
		}
		if ev.Target != "yaml secret default/db" {
			t.Errorf("target %q", ev.Target)
		}
	}
}

func TestGetYAMLRedactsPodEnvOnlyWhenOn(t *testing.T) {
	f := &fakeReader{getObject: func(context.Context, kube.GVR, string, string) (kube.Object, error) {
		return kube.Object{"metadata": map[string]any{"name": "api", "namespace": "d"},
			"spec": map[string]any{"containers": []any{map[string]any{"name": "a", "env": []any{
				map[string]any{"name": "DB_PASSWORD", "value": "hunter2"},
				map[string]any{"name": "NOTE", "value": "postgres://u:pw123@h/db"},
			}}}}}, nil
	}}
	res, _ := run(t, f, true, ToolGetYAML, `{"gvr":"v1/pods","namespace":"d","name":"api"}`)
	if strings.Contains(res.Content, "hunter2") || strings.Contains(res.Content, "pw123") {
		t.Errorf("not redacted: %s", res.Content)
	}
	res, _ = run(t, f, false, ToolGetYAML, `{"gvr":"v1/pods","namespace":"d","name":"api"}`)
	if !strings.Contains(res.Content, "hunter2") {
		t.Errorf("redact off must leave env: %s", res.Content)
	}
}

func TestDescribe(t *testing.T) {
	f := &fakeReader{describe: func(_ context.Context, g kube.GVR, ns, name string) (string, error) {
		return "Name: " + name + "\nAuthorization: Bearer abcdefghijklmnopqrstuvwxyz\nEvents: none\n", nil
	}}
	res, ev := run(t, f, true, ToolDescribe, `{"gvr":"v1/pods","namespace":"d","name":"api"}`)
	if strings.Contains(res.Content, "abcdefghij") || !strings.Contains(res.Content, "Name: api") || ev.Note != "3 lines" || ev.Target != "describe pod d/api" {
		t.Errorf("%q %+v", res.Content, ev)
	}
	res, _ = run(t, f, false, ToolDescribe, `{"gvr":"v1/pods","namespace":"d","name":"api"}`)
	if !strings.Contains(res.Content, "abcdefghij") {
		t.Error("redact off should keep text")
	}
}

func TestLogs(t *testing.T) {
	var got kube.LogOptions
	var gotNS, gotPod string
	f := &fakeReader{logs: func(_ context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		gotNS, gotPod, got = ns, pod, o
		return io.NopCloser(strings.NewReader("2024-01-01T00:00:00Z start\n2024-01-01T00:00:01Z token=abc123 done\n")), nil
	}}
	res, ev := run(t, f, true, ToolLogs, `{"namespace":"d","pod":"api-7d9","container":"app","previous":true,"tail_lines":0,"since_seconds":30}`)
	if got.Follow || !got.Timestamps || !got.Previous || got.Container != "app" || got.SinceSeconds != 30 || got.TailLines == nil || *got.TailLines != DefaultLogLines || gotNS != "d" || gotPod != "api-7d9" {
		t.Errorf("options %+v", got)
	}
	if strings.Contains(res.Content, "abc123") || !strings.Contains(res.Content, "start") || ev.Note != "2 lines" || ev.Target != "logs api-7d9/app" {
		t.Errorf("%q %+v", res.Content, ev)
	}

	run(t, f, true, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":99999,"since_seconds":0}`)
	if *got.TailLines != MaxLogLines {
		t.Errorf("tail %d", *got.TailLines)
	}
	run(t, f, true, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":50,"since_seconds":0}`)
	if *got.TailLines != 50 {
		t.Errorf("tail %d", *got.TailLines)
	}
}

func TestLogsCaps(t *testing.T) {
	long := strings.Repeat("é", 6000) // 12000 bytes
	big := strings.Repeat("x", 100) + "\n"
	f := &fakeReader{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader(long+"\nshort\n"), strings.NewReader(strings.Repeat(big, 2000)))), nil
	}}
	res, _ := run(t, f, false, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if len(res.Content) > MaxToolResultBytes || !utf8.ValidString(res.Content) {
		t.Errorf("len %d valid %v", len(res.Content), utf8.ValidString(res.Content))
	}
	first := strings.SplitN(res.Content, "\n", 2)[0]
	if !strings.HasPrefix(first, "... earlier lines omitted (") {
		t.Errorf("notice not at the top: %q", first)
	}

	// A long line that is kept is cut to its own cap.
	g := &fakeReader{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("a\n" + long + "\nshort\n")), nil
	}}
	res, _ = run(t, g, false, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if !strings.Contains(res.Content, "...[line cut]\nshort\n") || strings.Contains(res.Content, "omitted") {
		t.Errorf("long line not cut: %.80q", res.Content)
	}
}

func TestLogsKeepNewest(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&sb, "line %05d %s\n", i, strings.Repeat("x", 80))
	}
	sb.WriteString("the real last line\n")
	f := &fakeReader{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(sb.String())), nil
	}}
	res, ev := run(t, f, false, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if len(res.Content) > MaxToolResultBytes {
		t.Errorf("len %d", len(res.Content))
	}
	if !strings.HasPrefix(res.Content, "... earlier lines omitted (") || !strings.HasSuffix(res.Content, "the real last line\n") {
		t.Errorf("head %.60q tail %.40q", res.Content, res.Content[max(0, len(res.Content)-40):])
	}
	if strings.Contains(res.Content, "line 00000 ") || ev.Note == "5001 lines" {
		t.Errorf("oldest line kept or all lines counted: %q", ev.Note)
	}
}

// countingReader serves n bytes of log lines and counts what was read.
type countingReader struct {
	n, read int
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.read >= c.n {
		return 0, io.EOF
	}
	k := min(len(p), c.n-c.read)
	for i := 0; i < k; i++ {
		if (c.read+i)%100 == 99 {
			p[i] = '\n'
		} else {
			p[i] = 'x'
		}
	}
	c.read += k
	return k, nil
}

func TestLogsReadIsBounded(t *testing.T) {
	cr := &countingReader{n: 5 << 20}
	f := &fakeReader{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(cr), nil
	}}
	res, _ := run(t, f, false, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if cr.read > maxLogReadBytes+1 {
		t.Errorf("read %d bytes of a 5 MiB stream, cap %d", cr.read, maxLogReadBytes)
	}
	if len(res.Content) > MaxToolResultBytes || !strings.HasPrefix(res.Content, "... earlier lines omitted (") {
		t.Errorf("len %d head %.40q", len(res.Content), res.Content)
	}
}

func TestLogsGoneReadsPrevious(t *testing.T) {
	var asked []bool
	f := &fakeReader{logs: func(_ context.Context, _, _ string, o kube.LogOptions) (io.ReadCloser, error) {
		asked = append(asked, o.Previous)
		if o.Previous {
			return io.NopCloser(strings.NewReader("2024-01-01T00:00:00Z about to exit\n")), nil
		}
		return io.NopCloser(strings.NewReader("unable to retrieve container logs for containerd://f42c\n")), nil
	}}
	res, _ := run(t, f, true, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if !strings.Contains(res.Content, "about to exit") || len(asked) != 2 || asked[0] || !asked[1] {
		t.Errorf("%q asked %v", res.Content, asked)
	}

	// Without a previous container the kubelet's line is what the model gets.
	asked = nil
	f.logs = func(_ context.Context, _, _ string, o kube.LogOptions) (io.ReadCloser, error) {
		asked = append(asked, o.Previous)
		if o.Previous {
			return nil, errors.New("previous terminated container not found")
		}
		return io.NopCloser(strings.NewReader("unable to retrieve container logs for containerd://f42c")), nil
	}
	res, _ = run(t, f, true, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if res.IsError || !strings.Contains(res.Content, "unable to retrieve") || len(asked) != 2 {
		t.Errorf("%+v asked %v", res, asked)
	}

	// A log that only mentions the line among others is a log.
	asked = nil
	f.logs = func(_ context.Context, _, _ string, o kube.LogOptions) (io.ReadCloser, error) {
		asked = append(asked, o.Previous)
		return io.NopCloser(strings.NewReader("a\nunable to retrieve container logs for x\n")), nil
	}
	run(t, f, true, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if len(asked) != 1 {
		t.Errorf("asked %v", asked)
	}
}

func TestLogsEmpty(t *testing.T) {
	f := &fakeReader{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("")), nil
	}}
	res, ev := run(t, f, true, ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`)
	if res.IsError || ev.Note != "0 lines" {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestUsage(t *testing.T) {
	f := &fakeReader{
		podMet: func(_ context.Context, ns string, _ kube.Selectors) (map[string]kube.Usage, error) {
			return map[string]kube.Usage{"d/a": {CPU: 10, Mem: 100 << 20}, "d/b": {CPU: 250, Mem: 300 << 20}, "d/c": {CPU: 5, Mem: 100 << 20}}, nil
		},
		nodeMet: func(context.Context, kube.Selectors) (map[string]kube.Usage, error) {
			return map[string]kube.Usage{"n1": {CPU: 1000, Mem: 2048 << 20}}, nil
		},
	}
	res, ev := run(t, f, true, ToolUsage, `{"kind":"pods","namespace":""}`)
	want := "NAME  CPU(m)  MEMORY(Mi)\nd/b   250     300\nd/a   10      100\nd/c   5       100\n"
	if res.Content != want || ev.Note != "3 rows" || ev.Target != "pod usage in all namespaces" {
		t.Errorf("%q %+v", res.Content, ev)
	}
	res, _ = run(t, f, true, ToolUsage, `{"kind":"nodes","namespace":"ignored!!"}`)
	if res.IsError || !strings.Contains(res.Content, "n1    1000") {
		t.Errorf("%+v", res)
	}
}

func helmInfo(ns, name string, rev int) kube.HelmInfo {
	return kube.HelmInfo{Namespace: ns, Name: name, Revision: rev, Status: "deployed", Chart: "web-1.0.0", AppVersion: "2", Description: "Upgrade complete", Updated: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func TestHelmListAndHistory(t *testing.T) {
	f := &fakeReader{
		helmList: func(_ context.Context, ns string) ([]kube.HelmInfo, string, error) {
			return []kube.HelmInfo{helmInfo("b", "z", 1), helmInfo("a", "web", 3)}, "1", nil
		},
		helmHist: func(_ context.Context, ns, name string) ([]kube.HelmInfo, error) {
			return []kube.HelmInfo{helmInfo(ns, name, 1), helmInfo(ns, name, 2)}, nil
		},
	}
	res, ev := run(t, f, true, ToolHelmList, `{"namespace":""}`)
	lines := strings.Split(strings.TrimSpace(res.Content), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "NAMESPACE") || !strings.HasPrefix(lines[1], "a") || ev.Note != "2 releases" || ev.Target != "helm releases in all namespaces" {
		t.Errorf("%q %+v", res.Content, ev)
	}
	res, ev = run(t, f, true, ToolHelmHistory, `{"namespace":"a","name":"web"}`)
	if !strings.Contains(res.Content, "2024-01-02T03:04:05Z") || ev.Note != "2 revisions" {
		t.Errorf("%q %+v", res.Content, ev)
	}
}

func TestHelmManifestMasksSecrets(t *testing.T) {
	manifest := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\ndata:\n  password: aHVudGVyMg==\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\ndata:\n  token: abc123\n"
	f := &fakeReader{helmGet: func(_ context.Context, ns, name string, rev int) (*kube.HelmRelease, error) {
		return &kube.HelmRelease{Manifest: manifest}, nil
	}}
	for _, redact := range []bool{false, true} {
		res, _ := run(t, f, redact, ToolHelmManifest, `{"namespace":"d","name":"web","revision":0}`)
		if strings.Contains(res.Content, "aHVudGVyMg") {
			t.Errorf("redact=%v secret shown: %s", redact, res.Content)
		}
		if redact == strings.Contains(res.Content, "abc123") {
			t.Errorf("redact=%v configmap token: %s", redact, res.Content)
		}
	}
}

func TestHelmValuesAlwaysRedacted(t *testing.T) {
	f := &fakeReader{helmGet: func(_ context.Context, ns, name string, rev int) (*kube.HelmRelease, error) {
		return &kube.HelmRelease{}, nil
	}}
	// An empty release renders {}, which is fine; the redaction path is
	// covered by TestRedactObjectHelmValues. Here: the flag does not matter.
	for _, redact := range []bool{false, true} {
		res, ev := run(t, f, redact, ToolHelmValues, `{"namespace":"d","name":"web","revision":2,"all":false}`)
		if res.IsError || ev.Target != "helm values d/web" {
			t.Errorf("%+v %+v", res, ev)
		}
	}
}

// ---- errors ----

func TestBadInput(t *testing.T) {
	f := &fakeReader{}
	long := strings.Repeat("a", 1025)
	cases := []struct{ tool, input, field string }{
		{ToolList, `{"gvr":"nope","namespace":"","label_selector":"","field_selector":""}`, "gvr"},
		{ToolList, `{"gvr":"v1/watch","namespace":"","label_selector":"","field_selector":""}`, "gvr"},
		{ToolList, `{"gvr":"v1/pods","namespace":"Bad_NS","label_selector":"","field_selector":""}`, "namespace"},
		{ToolList, `{"gvr":"v1/pods","namespace":"","label_selector":"` + long + `","field_selector":""}`, "label_selector"},
		{ToolList, `{"gvr":"v1/pods","namespace":"","label_selector":"","field_selector":"a\nb"}`, "field_selector"},
		{ToolGetYAML, `{"gvr":"v1/pods","namespace":"d","name":"a/b"}`, "name"},
		{ToolGetYAML, `{"gvr":"v1/pods","namespace":"d","name":""}`, "name"},
		{ToolGetYAML, `{"gvr":"v1/pods","namespace":"","name":"a"}`, "namespace"},
		{ToolDescribe, `{"gvr":"","namespace":"d","name":"a"}`, "gvr"},
		{ToolDescribe, `{"gvr":"v1/pods","namespace":"d","name":"../x"}`, "name"},
		{ToolEvents, `{"namespace":"X!","involved_name":"","involved_kind":"","only_warnings":false}`, "namespace"},
		{ToolEvents, `{"namespace":"d","involved_name":"a,type=Normal","involved_kind":"","only_warnings":false}`, "involved_name"},
		{ToolEvents, `{"namespace":"d","involved_name":"","involved_kind":"Pod,x","only_warnings":false}`, "involved_kind"},
		{ToolLogs, `{"namespace":"","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`, "namespace"},
		{ToolLogs, `{"namespace":"d","pod":"","container":"","previous":false,"tail_lines":0,"since_seconds":0}`, "pod"},
		{ToolLogs, `{"namespace":"d","pod":"P_1","container":"","previous":false,"tail_lines":0,"since_seconds":0}`, "pod"},
		{ToolLogs, `{"namespace":"d","pod":"p","container":"C!","previous":false,"tail_lines":0,"since_seconds":0}`, "container"},
		{ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":-1,"since_seconds":0}`, "tail_lines"},
		{ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":1.5,"since_seconds":0}`, "tail_lines"},
		{ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":-5}`, "since_seconds"},
		{ToolUsage, `{"kind":"deployments","namespace":""}`, "kind"},
		{ToolUsage, `{"kind":"pods","namespace":"BAD"}`, "namespace"},
		{ToolHelmList, `{"namespace":"BAD"}`, "namespace"},
		{ToolHelmHistory, `{"namespace":"","name":"web"}`, "namespace"},
		{ToolHelmHistory, `{"namespace":"d","name":"Web_1"}`, "name"},
		{ToolHelmValues, `{"namespace":"d","name":"web","revision":-1,"all":false}`, "revision"},
		{ToolHelmManifest, `{"namespace":"d","name":"","revision":0}`, "name"},
	}
	for _, c := range cases {
		res, ev := run(t, f, true, c.tool, c.input)
		if !res.IsError || !strings.Contains(res.Content, c.field) || ev.Note != "bad input" {
			t.Errorf("%s %s: got %+v %+v", c.tool, c.input, res, ev)
		}
		if strings.Contains(res.Content, errNoFake.Error()) {
			t.Errorf("%s: reached the fake reader", c.tool)
		}
	}
}

func TestKubernetesErrors(t *testing.T) {
	cases := []struct {
		err      error
		contains string
		note     string
	}{
		{status(403, "Forbidden"), "forbidden: this user may not get secrets in namespace x (403)", "forbidden"},
		{&kube.StatusError{Code: 403, Reason: "Forbidden", Message: "SECRET internal API detail"}, "forbidden: this user may not get secrets in namespace x (403)", "forbidden"},
		{&GuardError{Message: "Secrets are never read in the Telegram group, whoever asks."}, "Secrets are never read in the Telegram group, whoever asks.", "refused"},
		{status(404, "NotFound"), "not found (404)", "not found"},
		{status(401, "Unauthorized"), "unauthorized (401)", "unauthorized"},
		{status(500, "InternalError"), "kubernetes API error 500 InternalError", "error 500"},
		{errors.New("dial tcp 10.0.0.1:443: token=SECRET refused"), "cannot reach the Kubernetes API server", "unreachable"},
		{context.DeadlineExceeded, "did not answer in time", "timeout"},
	}
	for _, c := range cases {
		f := &fakeReader{getObject: func(context.Context, kube.GVR, string, string) (kube.Object, error) { return nil, c.err }}
		res, ev := run(t, f, true, ToolGetYAML, `{"gvr":"v1/secrets","namespace":"x","name":"db"}`)
		if !res.IsError || res.Content != "" && !strings.Contains(res.Content, c.contains) || ev.Note != c.note {
			t.Errorf("%v: %+v %+v", c.err, res, ev)
		}
		if strings.Contains(res.Content, "SECRET") || strings.Contains(res.Content, "https://") {
			t.Errorf("leaks the error chain: %q", res.Content)
		}
	}
	if got := (&GuardError{Message: "policy"}).Error(); got != "policy" {
		t.Fatalf("GuardError.Error() = %q", got)
	}
}

func TestErrorsPerTool(t *testing.T) {
	forbidden := status(403, "Forbidden")
	f := &fakeReader{
		resources: func(context.Context) ([]kube.APIResource, error) { return nil, forbidden },
		listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
			return nil, forbidden
		},
		describe: func(context.Context, kube.GVR, string, string) (string, error) { return "", status(404, "NotFound") },
		logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
			return nil, &kube.StatusError{Code: 400, Message: "container \"x\" is waiting to start: ContainerCreating"}
		},
		podMet: func(context.Context, string, kube.Selectors) (map[string]kube.Usage, error) {
			return nil, status(404, "NotFound")
		},
		helmList: func(context.Context, string) ([]kube.HelmInfo, string, error) { return nil, "", forbidden },
		helmHist: func(context.Context, string, string) ([]kube.HelmInfo, error) { return nil, nil },
		helmGet:  func(context.Context, string, string, int) (*kube.HelmRelease, error) { return nil, forbidden },
	}
	cases := []struct{ tool, input, contains string }{
		{ToolListKinds, `{}`, "forbidden"},
		{ToolList, `{"gvr":"v1/pods","namespace":"","label_selector":"","field_selector":""}`, "may not list pods in all namespaces"},
		{ToolEvents, `{"namespace":"d","involved_name":"","involved_kind":"","only_warnings":false}`, "may not list events in namespace d"},
		{ToolDescribe, `{"gvr":"v1/pods","namespace":"d","name":"a"}`, "not found (404)"},
		{ToolLogs, `{"namespace":"d","pod":"p","container":"","previous":false,"tail_lines":0,"since_seconds":0}`, "ContainerCreating"},
		{ToolUsage, `{"kind":"pods","namespace":"d"}`, "not found"},
		{ToolHelmList, `{"namespace":"d"}`, "may not read Helm releases"},
		{ToolHelmHistory, `{"namespace":"d","name":"web"}`, "not found"},
		{ToolHelmValues, `{"namespace":"d","name":"web","revision":0,"all":true}`, "may not read Helm releases"},
		{ToolHelmManifest, `{"namespace":"d","name":"web","revision":0}`, "may not read Helm releases"},
	}
	for _, c := range cases {
		res, ev := run(t, f, true, c.tool, c.input)
		if !res.IsError || !strings.Contains(res.Content, c.contains) {
			t.Errorf("%s: %+v %+v", c.tool, res, ev)
		}
	}
}

func TestUnknownResource(t *testing.T) {
	f := &fakeReader{lookup: func(context.Context, kube.GVR) (kube.APIResource, bool, error) {
		return kube.APIResource{}, false, nil
	}}
	for _, tool := range []string{ToolList, ToolGetYAML, ToolDescribe} {
		res, _ := run(t, f, true, tool, `{"gvr":"v1/widgets","namespace":"d","name":"a","label_selector":"","field_selector":""}`)
		if !res.IsError || res.Content != "unknown resource; call list_kinds" {
			t.Errorf("%s: %+v", tool, res)
		}
	}
}

func TestResultSizeCap(t *testing.T) {
	f := &fakeReader{describe: func(context.Context, kube.GVR, string, string) (string, error) {
		return strings.Repeat("héllo wörld\n", 20000), nil
	}}
	res, ev := run(t, f, true, ToolDescribe, `{"gvr":"v1/pods","namespace":"d","name":"a"}`)
	if len(res.Content) > MaxToolResultBytes || !utf8.ValidString(res.Content) {
		t.Errorf("len %d valid %v", len(res.Content), utf8.ValidString(res.Content))
	}
	last := res.Content[strings.LastIndex(res.Content, "\n")+1:]
	if !strings.HasPrefix(last, "... truncated (") || !strings.HasSuffix(last, " bytes omitted)") || !strings.HasSuffix(ev.Note, "truncated") {
		t.Errorf("trailer %q note %q", last, ev.Note)
	}
}

func TestTimeout(t *testing.T) {
	f := &fakeReader{describe: func(ctx context.Context, _ kube.GVR, _, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}}
	tb := NewToolbox(f, true)
	tb.timeout = 20 * time.Millisecond
	res, ev := tb.Run(context.Background(), call(ToolDescribe, `{"gvr":"v1/pods","namespace":"d","name":"a"}`))
	if !res.IsError || ev.Note != "timeout" {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestUnknownAndInteractiveTools(t *testing.T) {
	f := &fakeReader{}
	res, ev := run(t, f, true, "rm_rf", `{}`)
	if !res.IsError || res.Content != "unknown tool" || ev.State != "error" {
		t.Errorf("%+v %+v", res, ev)
	}
	for _, n := range []string{ToolAskUser, ToolProposeAction} {
		res, _ := run(t, f, true, n, `{}`)
		if !res.IsError {
			t.Errorf("%s ran as a read tool", n)
		}
	}
}

func TestDescribeEvent(t *testing.T) {
	tb := NewToolbox(&fakeReader{}, true)
	cases := []struct{ name, in, want string }{
		{ToolList, `{"gvr":"apps/v1/deployments","namespace":""}`, "deployments in all namespaces"},
		{ToolGetYAML, `{"gvr":"apps/v1/deployments","namespace":"default","name":"api"}`, "yaml deployment default/api"},
		{ToolLogs, `{"pod":"api-7d9","container":"app"}`, "logs api-7d9/app"},
		{ToolHelmValues, `{"namespace":"default","name":"web"}`, "helm values default/web"},
		{ToolList, `garbage`, "in all namespaces"},
	}
	for _, c := range cases {
		ev := tb.Describe(call(c.name, c.in))
		if ev.Target != strings.TrimSpace(c.want) || ev.State != "start" || ev.Call != "c1" {
			t.Errorf("%s: %+v want target %q", c.name, ev, c.want)
		}
	}
}

func TestRunNeverPanics(t *testing.T) {
	f := &fakeReader{}
	inputs := []string{"", "null", "{}", "[]", `"x"`, "42", "true", "{", `{"gvr":5}`, `{"gvr":null,"namespace":null}`,
		`{"tail_lines":"many"}`, `{"options":"x"}`, `{"revision":1e999}`, "\x00\xff", strings.Repeat("[", 5000), `{"gvr":"v1/pods","namespace":["a"]}`}
	var names []string
	for _, d := range ToolDefsWith(true) {
		names = append(names, d.Name)
	}
	names = append(names, "", "nope")
	for _, n := range names {
		for _, in := range inputs {
			var ci json.RawMessage
			if in != "" {
				ci = json.RawMessage(in)
			}
			c := ToolCall{ID: "x", Name: n, Input: ci}
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s %q panicked: %v", n, in, r)
					}
				}()
				if _, ev := NewToolbox(f, true).Run(context.Background(), c); ev.State == "start" {
					t.Errorf("%s %q: state still start", n, in)
				}
				NewToolbox(f, true).Describe(c)
				if IsInteractive(n) {
					ParseAction(c)
					ParseQuestion(c)
				}
			}()
		}
	}
	// Run with a nil input and nil-returning fakes must not panic either.
	nilf := &fakeReader{
		listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
			return &kube.Table{}, nil
		},
		getObject: func(context.Context, kube.GVR, string, string) (kube.Object, error) { return nil, nil },
		helmGet:   func(context.Context, string, string, int) (*kube.HelmRelease, error) { return &kube.HelmRelease{}, nil },
		logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("")), nil
		},
	}
	NewToolbox(nilf, true).Run(context.Background(), call(ToolGetYAML, `{"gvr":"v1/pods","namespace":"d","name":"a"}`))
	NewToolbox(nilf, true).Run(context.Background(), call(ToolList, `{"gvr":"v1/pods","namespace":"d","label_selector":"","field_selector":""}`))
	NewToolbox(nilf, true).Run(context.Background(), call(ToolHelmValues, `{"namespace":"d","name":"web","revision":0,"all":true}`))
}

// ---- ask_user, propose_action ----

func TestParseQuestion(t *testing.T) {
	q, err := ParseQuestion(call(ToolAskUser, `{"question":"  Which env? ","options":[" prod ","staging"]}`))
	if err != nil || q.ID != "c1" || q.Text != "Which env?" || len(q.Options) != 2 || q.Options[0] != "prod" {
		t.Errorf("%+v %v", q, err)
	}
	q, err = ParseQuestion(call(ToolAskUser, `{"question":"x","options":null}`))
	if err != nil || len(q.Options) != 0 || q.Options == nil {
		t.Errorf("null options: %+v %v", q, err)
	}
	long := strings.Repeat("é", 700)
	q, err = ParseQuestion(call(ToolAskUser, `{"question":"`+long+`","options":["`+strings.Repeat("ü", 100)+`"]}`))
	if err != nil || utf8.RuneCountInString(q.Text) != 600 || utf8.RuneCountInString(q.Options[0]) != 80 {
		t.Errorf("limits: %d %v", utf8.RuneCountInString(q.Text), err)
	}
	for _, in := range []string{`{"question":"","options":[]}`, `{"question":"  ","options":[]}`, `{"question":"x","options":["1","2","3","4","5"]}`,
		`{"question":"x","options":[" "]}`, `{"question":"x","options":[1]}`, `[]`, `x`, ``} {
		if _, err := ParseQuestion(call(ToolAskUser, in)); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	if q, err := ParseQuestion(call(ToolAskUser, `{"question":"x","options":["1","2","3","4"]}`)); err != nil || len(q.Options) != 4 {
		t.Errorf("4 options: %v", err)
	}
}

func TestParseAction(t *testing.T) {
	ok := []struct {
		in   string
		kind string
		chk  func(Action) bool
	}{
		{`{"kind":"scale","gvr":"apps/v1/deployments","namespace":"d","name":"api","replicas":3,"yaml":"","revision":0,"reason":" r ","risk":"k","undo":"u"}`, "scale",
			func(a Action) bool {
				return a.Replicas != nil && *a.Replicas == 3 && a.GVR == "apps/v1/deployments" && a.Reason == "r"
			}},
		{`{"kind":"scale","gvr":"apps/v1/deployments","namespace":"d","name":"api","replicas":0,"reason":"","risk":"","undo":""}`, "scale",
			func(a Action) bool { return a.Replicas != nil && *a.Replicas == 0 }},
		{`{"kind":"restart","gvr":"apps/v1/deployments","namespace":"d","name":"api","replicas":7,"reason":"r","risk":"r","undo":"u"}`, "restart",
			func(a Action) bool { return a.Replicas == nil && a.YAML == "" }},
		{`{"kind":"delete","gvr":"v1/pods","namespace":"d","name":"p","reason":"r","risk":"r","undo":"u"}`, "delete", func(Action) bool { return true }},
		{`{"kind":"apply","gvr":"v1/configmaps","namespace":"d","name":"c","yaml":"a: b\n","reason":"r","risk":"r","undo":"u"}`, "apply",
			func(a Action) bool { return a.YAML == "a: b\n" }},
		{`{"kind":"helm_rollback","gvr":"garbage ignored","namespace":"d","name":"web","revision":2,"reason":"r","risk":"r","undo":"u"}`, "helm_rollback",
			func(a Action) bool { return a.Revision == 2 && a.GVR == "" }},
		{`{"kind":"delete","gvr":"v1/nodes","namespace":"","name":"n1","reason":"r","risk":"r","undo":"u"}`, "delete", func(Action) bool { return true }},
	}
	for _, c := range ok {
		a, err := ParseAction(call(ToolProposeAction, c.in))
		if err != nil || a.Kind != c.kind || !c.chk(a) {
			t.Errorf("%s: %+v %v", c.in, a, err)
		}
	}
	long := strings.Repeat("ß", 700)
	a, err := ParseAction(call(ToolProposeAction, `{"kind":"delete","gvr":"v1/pods","namespace":"d","name":"p","reason":"`+long+`","risk":"`+long+`","undo":"`+long+`"}`))
	if err != nil || utf8.RuneCountInString(a.Reason) != 600 || utf8.RuneCountInString(a.Risk) != 600 || utf8.RuneCountInString(a.Undo) != 600 {
		t.Errorf("rune cut: %v", err)
	}
	bigYAML := strings.Repeat("a", 256<<10+1)
	bad := []string{
		`{"kind":"explode","gvr":"v1/pods","namespace":"d","name":"p"}`,
		`{"kind":"","gvr":"v1/pods","namespace":"d","name":"p"}`,
		`{"kind":"delete","gvr":"nope","namespace":"d","name":"p"}`,
		`{"kind":"delete","gvr":"v1/pods","namespace":"D!","name":"p"}`,
		`{"kind":"delete","gvr":"v1/pods","namespace":"d","name":"a/b"}`,
		`{"kind":"delete","gvr":"v1/pods","namespace":"d","name":""}`,
		`{"kind":"scale","gvr":"apps/v1/deployments","namespace":"d","name":"a","replicas":-1}`,
		`{"kind":"scale","gvr":"apps/v1/deployments","namespace":"d","name":"a","replicas":10001}`,
		`{"kind":"scale","gvr":"apps/v1/deployments","namespace":"d","name":"a","replicas":1.5}`,
		`{"kind":"apply","gvr":"v1/configmaps","namespace":"d","name":"a","yaml":"  "}`,
		`{"kind":"apply","gvr":"v1/configmaps","namespace":"d","name":"a","yaml":"` + bigYAML + `"}`,
		`{"kind":"helm_rollback","namespace":"d","name":"web","revision":0}`,
		`{"kind":"helm_rollback","namespace":"d","name":"Web_X","revision":1}`,
		`{"kind":"helm_rollback","namespace":"","name":"web","revision":1}`,
		`[]`, `null`, `x`, ``,
	}
	for _, in := range bad {
		if _, err := ParseAction(call(ToolProposeAction, in)); err == nil {
			t.Errorf("accepted %.80s", in)
		}
	}
	if _, err := ParseAction(call(ToolProposeAction, `{"kind":"scale","gvr":"apps/v1/deployments","namespace":"d","name":"a","replicas":10000}`)); err != nil {
		t.Errorf("10000 replicas: %v", err)
	}
}

func TestPluralNotes(t *testing.T) {
	for n, want := range map[int]string{0: "0 rows", 1: "1 row", 2: "2 rows"} {
		if got := plural(n, "row"); got != want {
			t.Errorf("plural(%d) = %q, want %q", n, got, want)
		}
	}
}
