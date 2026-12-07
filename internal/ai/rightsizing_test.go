package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

type rsReader struct {
	Reader
	err error
}

func (r *rsReader) GetObject(_ context.Context, _ kube.GVR, _, name string) (kube.Object, error) {
	if r.err != nil {
		return nil, r.err
	}
	return kube.Object{"metadata": map[string]any{"name": name}}, nil
}

func TestRightSizingTool(t *testing.T) {
	reader := &rsReader{}
	tb := NewToolbox(reader, true)
	run := func(in string) ToolResult {
		res, _ := tb.Run(context.Background(), ToolCall{ID: "1", Name: ToolRightSizing, Input: json.RawMessage(in)})
		return res
	}
	const in = `{"kind":"deployment","namespace":"shop","name":"web"}`
	if r := run(in); !r.IsError {
		t.Fatalf("not enabled: %+v", r)
	}
	var asked []string
	tb.EnableRightSizing(func(_ context.Context, gvr kube.GVR, obj kube.Object) (string, error) {
		asked = append(asked, gvr.Resource)
		return "suggest 115m", nil
	})
	if r := run(in); r.IsError || r.Content != "suggest 115m" {
		t.Fatalf("%+v", r)
	}
	for _, bad := range []string{`{"kind":"pod","namespace":"shop","name":"web"}`, `{"kind":"deployment","namespace":"","name":"web"}`, `{"kind":"deployment","namespace":"shop","name":"../x"}`} {
		if r := run(bad); !r.IsError {
			t.Errorf("%s: %+v", bad, r)
		}
	}
	// What the person may not read gets no suggestion: the data is not asked.
	reader.err = &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "no"}
	if r := run(in); !r.IsError || len(asked) != 1 {
		t.Fatalf("%+v %v", r, asked)
	}
	reader.err = nil
	tb.EnableRightSizing(func(context.Context, kube.GVR, kube.Object) (string, error) { return "", errors.New("secret url") })
	if r := run(in); !r.IsError || strings.Contains(r.Content, "secret") {
		t.Fatalf("%+v", r)
	}

	defs := withRightSizing(ToolDefs())
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	if got := strings.Join(names, " "); !strings.Contains(got, ToolRightSizing+" "+ToolAskUser) {
		t.Fatalf("tools %s", got)
	}
}

func TestPromInstantQuery(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"a":"b"},"value":[1,"2.5"]},{"metric":{},"value":[1,"NaN"]},{"metric":{},"value":[1,3]}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" || r.URL.Query().Get("query") != "up" {
			t.Errorf("%s", r.URL)
		}
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := &promClient{base: srv.URL, hc: srv.Client(), timeout: time.Second}
	v, perr := c.query(context.Background(), "up")
	if perr != nil || len(v) != 1 || v[0].Value != 2.5 || v[0].Labels["a"] != "b" {
		t.Fatalf("%+v %v", v, perr)
	}
	body = `{"status":"success","data":{"resultType":"matrix","result":[]}}`
	if _, perr := c.query(context.Background(), "up"); perr == nil || perr.Kind != "protocol" {
		t.Fatal(perr)
	}
}
