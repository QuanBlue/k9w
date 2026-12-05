package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestC4AIB_SingularAndTextHelpers(t *testing.T) {
	for in, want := range map[string]string{"networkpolicies": "networkpolicy", "ingresses": "ingress", "pods": "pod", "endpoints": "endpoint", "sheep": "sheep"} {
		if got := singular(in); got != want {
			t.Errorf("singular(%q) = %q, want %q", in, got, want)
		}
	}
	if lineCount("") != 0 || lineCount("\n\n") != 0 || lineCount("a\nb\n") != 2 {
		t.Error("lineCount")
	}
	// Cuts never split a rune: the byte at the cut is a continuation byte.
	if got := clip(strings.Repeat("é", 100), 5); got != "éé" || !utf8.ValidString(got) {
		t.Errorf("clip: %q", got)
	}
	cut := cutLine("a" + strings.Repeat("é", 3000))
	if !strings.HasSuffix(cut, " ...[line cut]") || !utf8.ValidString(cut) || len(cut) > maxLogLineBytes+len(" ...[line cut]") {
		t.Errorf("cutLine: %d bytes valid=%v", len(cut), utf8.ValidString(cut))
	}
	capped := capResult("a" + strings.Repeat("é", MaxToolResultBytes))
	if !utf8.ValidString(capped) || !strings.Contains(capped, "bytes omitted") || len(capped) > MaxToolResultBytes {
		t.Errorf("capResult: valid=%v len=%d", utf8.ValidString(capped), len(capped))
	}
	if alignRows(nil) != "" {
		t.Error("alignRows of nothing")
	}
}

func TestC4AIB_CellTextAndRenderTable(t *testing.T) {
	long := strings.Repeat("x", 200)
	for name, c := range map[string]struct {
		raw  json.RawMessage
		want string
	}{
		"not JSON":  {json.RawMessage("not  json"), "not json"},
		"number":    {raw(5), "5"},
		"object":    {raw(map[string]any{"a": 1}), `{"a":1}`},
		"null":      {json.RawMessage("null"), ""},
		"too long":  {raw(long), strings.Repeat("x", maxCellRunes-3) + "..."},
		"multiline": {raw("a\n  b"), "a b"},
	} {
		if got := cellText(c.raw); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// A row with fewer cells than columns gets empty cells.
	tb := table([]string{"Name", "Status"}, []any{"a", "Ready"}, []any{"b"})
	got := renderTable(tb.Columns, tb.Rows, false)
	if lines := strings.Split(strings.TrimRight(got, "\n"), "\n"); len(lines) != 3 || lines[2] != "b" {
		t.Errorf("%q", got)
	}
}

func TestC4AIB_FetchRowsStopsWhereItShould(t *testing.T) {
	ctx := context.Background()
	// A page that fills the limit while more exist ends the read.
	rd := &fakeReader{listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		tb := table([]string{"Name"}, []any{"a"}, []any{"b"}, []any{"c"})
		tb.Metadata.Continue = "more"
		return tb, nil
	}}
	_, rows, trunc, err := NewToolbox(rd, false).fetchRows(ctx, podsGVR, "ns", kube.Selectors{}, 3)
	if err != nil || len(rows) != 3 || !trunc {
		t.Errorf("limit: %d %v %v", len(rows), trunc, err)
	}
	// A server that never stops paging is cut at maxPages.
	pages := 0
	rd.listTable = func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		pages++
		tb := table([]string{"Name"}, []any{"a"})
		tb.Metadata.Continue = "more"
		return tb, nil
	}
	_, rows, trunc, err = NewToolbox(rd, false).fetchRows(ctx, podsGVR, "ns", kube.Selectors{}, 1000)
	if err != nil || pages != maxPages || len(rows) != maxPages || !trunc {
		t.Errorf("pages %d rows %d %v %v", pages, len(rows), trunc, err)
	}
}

func TestC4AIB_ResolveRefusesABadNamespace(t *testing.T) {
	res, ev := run(t, &fakeReader{}, false, ToolList, `{"gvr":"v1/pods","namespace":"Not A Namespace"}`)
	if !res.IsError || ev.Note != "bad input" || !strings.Contains(res.Content, "namespace is not a valid namespace name") {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestC4AIB_RunContainsAPanic(t *testing.T) {
	f := &fakeReader{resources: func(context.Context) ([]kube.APIResource, error) { panic("reader bug") }}
	res, ev := NewToolbox(f, true).Run(context.Background(), call(ToolListKinds, `{}`))
	if !res.IsError || res.Content != "internal error while running the tool" || ev.State != "error" || ev.Note != "internal error" || res.CallID != "c1" {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestC4AIB_Events(t *testing.T) {
	cols := []string{"Last Seen", "Type", "Message"}
	// No events.
	f := &fakeReader{listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		return table(cols), nil
	}}
	if res, ev := run(t, f, false, ToolEvents, `{"namespace":"default"}`); res.IsError || res.Content != "No events found.\n" || ev.Note != "0 events" {
		t.Errorf("%+v %+v", res, ev)
	}
	// More than the fetch limit exists: the count says so with a plus. A row
	// with no cells sorts as the oldest.
	f.listTable = func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		rows := [][]any{{}}
		for i := range maxEventFetch + 500 {
			rows = append(rows, []any{fmt.Sprintf("%ds", i%50+1), "Warning", fmt.Sprintf("m%d", i)})
		}
		return table(cols, rows...), nil
	}
	res, _ := run(t, f, false, ToolEvents, `{"namespace":"default"}`)
	if res.IsError || !strings.Contains(res.Content, fmt.Sprintf("... showing the newest %d of %d+ events", MaxEventRows, maxEventFetch)) {
		t.Errorf("%s", res.Content[max(0, len(res.Content)-200):])
	}
}

func TestC4AIB_NewestEventsAndParseAge(t *testing.T) {
	plain := table([]string{"Type", "Message"}, []any{"a", "1"}, []any{"b", "2"}, []any{"c", "3"})
	if got := newestEvents(plain.Columns, plain.Rows, 5); len(got) != 3 {
		t.Errorf("rows within the limit stay: %d", len(got))
	}
	if got := newestEvents(plain.Columns, plain.Rows, 2); len(got) != 2 || cellText(got[0].Cells[0]) != "b" {
		t.Errorf("without Last Seen the last rows are kept: %v", got)
	}
	if parseAge("") <= parseAge("1y") || parseAge("99999999999d") <= parseAge("1y") {
		t.Error("unknown ages sort as the oldest")
	}
	if got := parseAge("2d3h"); got.Hours() != 51 {
		t.Errorf("2d3h = %v", got)
	}
}

func TestC4AIB_GetYAMLThatCannotBeRendered(t *testing.T) {
	f := &fakeReader{getObject: func(context.Context, kube.GVR, string, string) (kube.Object, error) {
		return kube.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "cm"}, "bad": make(chan int)}, nil
	}}
	res, ev := run(t, f, true, ToolGetYAML, `{"gvr":"v1/configmaps","namespace":"default","name":"cm"}`)
	if !res.IsError || res.Content != "the object could not be rendered as YAML" || ev.Note != "error" {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestC4AIB_LogsReadFailureWithoutData(t *testing.T) {
	f := &fakeReader{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(errReader{errors.New("stream broken")}), nil
	}}
	res, ev := run(t, f, false, ToolLogs, `{"namespace":"default","pod":"web-1"}`)
	if !res.IsError || ev.Note != "unreachable" {
		t.Errorf("%+v %+v", res, ev)
	}
}

func TestC4AIB_UsageAndHelmTablesAreCapped(t *testing.T) {
	f := &fakeReader{
		podMet: func(context.Context, string, kube.Selectors) (map[string]kube.Usage, error) {
			m := map[string]kube.Usage{}
			for i := range MaxListRows + 50 {
				m[fmt.Sprintf("pod-%03d", i)] = kube.Usage{CPU: 1, Mem: int64(i) << 20}
			}
			return m, nil
		},
		helmList: func(context.Context, string) ([]kube.HelmInfo, string, error) {
			var out []kube.HelmInfo
			for i := range MaxListRows + 50 {
				out = append(out, helmInfo("ns", fmt.Sprintf("rel-%03d", i), 1))
			}
			return out, "", nil
		},
	}
	for _, c := range []struct{ tool, in string }{{ToolUsage, `{"kind":"pods","namespace":"ns"}`}, {ToolHelmList, `{"namespace":"ns"}`}} {
		res, _ := run(t, f, false, c.tool, c.in)
		if res.IsError || !strings.Contains(res.Content, fmt.Sprintf("... truncated at %d rows", MaxListRows)) || strings.Count(res.Content, "\n") != MaxListRows+2 {
			t.Errorf("%s: %d lines", c.tool, strings.Count(res.Content, "\n"))
		}
	}
}

func TestC4AIB_EmptyUsageAndHelmAnswers(t *testing.T) {
	f := &fakeReader{
		podMet:   func(context.Context, string, kube.Selectors) (map[string]kube.Usage, error) { return nil, nil },
		helmList: func(context.Context, string) ([]kube.HelmInfo, string, error) { return nil, "", nil },
		helmHist: func(context.Context, string, string) ([]kube.HelmInfo, error) { return nil, status(500, "Internal") },
	}
	if res, ev := run(t, f, false, ToolUsage, `{"kind":"pods","namespace":"ns"}`); res.Content != "No metrics found.\n" || ev.Note != "0 rows" {
		t.Errorf("%+v %+v", res, ev)
	}
	if res, ev := run(t, f, false, ToolHelmList, `{"namespace":"ns"}`); res.Content != "No Helm releases found.\n" || ev.Note != "0 releases" {
		t.Errorf("%+v %+v", res, ev)
	}
	if res, _ := run(t, f, false, ToolHelmHistory, `{"namespace":"ns","name":"rel"}`); !res.IsError || !strings.Contains(res.Content, "kubernetes API error 500") {
		t.Errorf("%+v", res)
	}
	// Releases of one namespace are listed by name.
	f.helmList = func(context.Context, string) ([]kube.HelmInfo, string, error) {
		return []kube.HelmInfo{helmInfo("ns", "zeta", 1), helmInfo("ns", "alpha", 1)}, "", nil
	}
	res, _ := run(t, f, false, ToolHelmList, `{"namespace":"ns"}`)
	if a, z := strings.Index(res.Content, "alpha"), strings.Index(res.Content, "zeta"); a < 0 || z < a {
		t.Errorf("%s", res.Content)
	}
}

func TestC4AIB_MaskSecretValuesKeepsWhatIsNotSecret(t *testing.T) {
	v := maskSecretValues(map[string]any{
		"password": "<none>", // a placeholder is no secret
		"token":    []any{"a", "b"},
		"list":     []any{"secret: hunter22hunter", map[string]any{"user": "bob"}},
	}).(map[string]any)
	if v["password"] != "<none>" || v["token"] != Redacted {
		t.Errorf("%v", v)
	}
	l := v["list"].([]any)
	if l[0] != "secret: "+Redacted || l[1].(map[string]any)["user"] != "bob" {
		t.Errorf("%v", l)
	}
}

// ---- redact.go, recon.go, prompt.go ----

func TestC4AIB_RedactEdges(t *testing.T) {
	// An env pair with a harmless name is left alone.
	if in := `{"name":"HOME","value":"/root"}`; Redact(in) != in {
		t.Errorf("%q", Redact(in))
	}
	// A quote that never closes: the value is read as a bare run.
	if got := Redact(`password="abcdef`); got != "password="+Redacted {
		t.Errorf("%q", got)
	}
	if looksSecretKey("kubernetes.io/token") || looksSecretKey("k8s.io/password") {
		t.Error("annotation keys of Kubernetes are no credentials")
	}
	if isSecretValue(`"null`) || !isSecretValue(`"abc`) {
		t.Error("an unbalanced quote is stripped before the check")
	}
}

func TestC4AIB_ClassifyReadOfABadGVR(t *testing.T) {
	if rc := classifyRead(ToolList, args{GVR: "not a gvr"}); rc != (readClass{}) {
		t.Errorf("%+v", rc)
	}
}

func TestC4AIB_ContextNoteShapes(t *testing.T) {
	for _, c := range []struct {
		ctx  ViewContext
		want string
	}{
		{ViewContext{GVR: "v1/nodes", Name: "n1"}, "[The person is looking at v1/nodes n1.]\n\n"},
		{ViewContext{View: "list", GVR: "v1/pods"}, "[The person is looking at the list view of v1/pods in all namespaces.]\n\n"},
	} {
		if got := contextNote(&c.ctx); got != c.want {
			t.Errorf("%q", got)
		}
	}
}
