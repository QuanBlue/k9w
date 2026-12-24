package ai

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// A chat-app turn gets the metrics tool when a source is configured.
func TestServiceChatOffersTheMetricsTool(t *testing.T) {
	prov := &fakeProv{t: t, steps: []provStep{stepText("fine")}}
	svc, err := NewService(Options{
		Config: &Config{
			Providers: []ProviderConfig{{ID: "p", Type: "openai", BaseURL: "http://127.0.0.1", Models: []ModelConfig{{ID: "m"}}}},
			Metrics:   MetricsConfig{Prometheus: &PrometheusConfig{URL: "http://127.0.0.1:9090", Auth: PrometheusAuth{Type: PromAuthNone}}},
		},
		Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		NewProvider: func(*ProviderConfig) (Provider, error) { return prov, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ans := svc.AskService(context.Background(), ServiceQuestion{Identity: idAlice, Reader: &fakeReader{}, Model: "p/m", Text: "load?", NodeMetrics: true})
	if ans.Text != "fine" {
		t.Fatalf("answer: %+v", ans)
	}
	if !slices.ContainsFunc(prov.req(0).Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Fatalf("tools: %+v", prov.req(0).Tools)
	}
}

// The menu that replaces a plain question is dropped when the conversation has
// no room for the nudge, and ends the turn at the limit when it has none for
// the answer to it.
func TestAskAsMenuAtTheConversationLimit(t *testing.T) {
	menu := mkCall("q1", ToolAskUser, `{"question":"Which one?","options":["a","b"]}`)
	t.Run("no room for the nudge", func(t *testing.T) {
		e := newEnv(t)
		full := func(context.Context, Request, func(string)) (*Response, error) {
			e.svc.mu.Lock()
			defer e.svc.mu.Unlock()
			for _, c := range e.svc.convs {
				c.size = maxConvBytes
			}
			return stepCalls("", menu)(context.Background(), Request{}, nil)
		}
		e.script(stepText("Which one?"), full)
		wantShape(t, e.ask(idAlice, "", "hi"), "conv text done:answer")
	})
	t.Run("no room for the menu", func(t *testing.T) {
		e := newEnv(t)
		e.script(stepText("Which one?"), stepCalls(strings.Repeat("x", maxConvBytes), menu))
		evs := e.ask(idAlice, "", "hi")
		last := evs[len(evs)-1]
		if last.Ev != EvDone || last.End != EndLimit || last.Note != noteSizeLimit {
			t.Fatalf("done: %+v", last)
		}
	})
}

type hidingReader struct{ Reader }

func (hidingReader) HidesObject(gvr, ns, name string) bool {
	return ns == "k9w" && (gvr == "pods" && name == "k9w-0" || gvr == "persistentvolumeclaims" && name == "k9w-data")
}

func TestMetricSeriesOfHiddenObjectsAreDropped(t *testing.T) {
	series := []promSeries{
		{Labels: map[string]string{"pod": "k9w-0"}},
		{Labels: map[string]string{"namespace": "k9w", "persistentvolumeclaim": "k9w-data"}},
		{Labels: map[string]string{"namespace": "other", "pod": "k9w-0"}},
		{Labels: map[string]string{"pod": "web-0"}},
	}
	tb := &Toolbox{r: hidingReader{}}
	got := tb.filterMetricSeries("k9w", series)
	if len(got) != 2 || got[0].Labels["namespace"] != "other" || got[1].Labels["pod"] != "web-0" {
		t.Fatalf("%+v", got)
	}
}

func TestMetricsUnavailableReasonIsScrubbed(t *testing.T) {
	got := scrubMetricsReason("key s3cr3t-value refused by https://prom.example/api", "s3cr3t-value")
	if strings.Contains(got, "s3cr3t") || !strings.Contains(got, Redacted) || !strings.Contains(got, "https://prom.example/api") {
		t.Fatalf("%q", got)
	}
	if line := metricsUnavailableLine(""); !strings.Contains(line, "unavailable") || strings.Contains(line, "(") {
		t.Fatalf("%q", line)
	}
}

func TestPromSourceStatusAlsoServesThePlainSource(t *testing.T) {
	s := &Service{}
	s.SetPromSourceStatus(func(c string) (*PromEndpoint, string) { return &PromEndpoint{c: &promClient{}}, c })
	if f := s.promFor.Load(); f == nil || (*f)("prod") == nil {
		t.Fatal("no plain source")
	}
	s.SetPromSourceStatus(nil)
	if s.promFor.Load() != nil || s.promStatusFor.Load() != nil {
		t.Fatal("source not removed")
	}
}

func TestSmallHelpers(t *testing.T) {
	if !hasDebugLabel([]any{map[string]any{"labels": map[string]any{kube.DebugLabel: "x"}}}) || hasDebugLabel([]any{"a"}) {
		t.Error("debug label in a list")
	}
	s := &Service{opt: Options{UserLanguage: func(context.Context, string) string { return "" }}}
	if s.LanguageOf(context.Background(), "") != "" || s.LanguageOf(context.Background(), "ann") != "" {
		t.Error("language without a choice")
	}
	if got := (&turn{s: s, said: "why"}).asked(); got != "why" {
		t.Errorf("asked without a conversation: %q", got)
	}
	// Parents skip blank lines; a list item without a name gets no comment.
	doc := []string{"spec:", "  containers:", "  - image: a", "", "    args: x", "  - image: b", "    env:", "    - value: v"}
	if got := strings.Join(parentsOf(doc, 4), "|"); got != "spec:|  containers:|  - image: a" {
		t.Errorf("parents %q", got)
	}
	if got := itemName([]string{"- image: a", "other: 1", "  name: z"}, 0, true); got != "" {
		t.Errorf("item name %q", got)
	}
	data := map[string][]byte{entryPromSecret: []byte("k"), bindEntry(entryPromSecret): []byte("b")}
	got := clearAllConsoleKeys(data)
	if len(data) != 0 || len(got) != 1 || !got[0].Metrics {
		t.Errorf("cleared %+v, left %v", got, data)
	}
}

// A console change that the file's own fields do not allow is refused even
// before any state was built.
func TestFileFieldsAreCheckedWithoutAState(t *testing.T) {
	var eff ConfigDoc
	eff.Limits.CompactAt = 5
	ov := DiffConfig(eff, ConfigDoc{})
	a := &Admin{file: &Config{FileFields: ov.Fields()}, filePath: "/etc/ai.json"}
	err := a.checkFileFields(ov, eff, nil)
	if !errors.Is(err, ErrFileField) || !strings.Contains(err.Error(), "/etc/ai.json") {
		t.Fatalf("got %v (fields %v)", err, ov.Fields())
	}
}

func TestDecodeOverrideKeepsAWholeDocumentsQuestionLog(t *testing.T) {
	ov := fullDocOverride(ConfigDoc{QuestionLog: "off"})
	if ov.QuestionLog == nil || *ov.QuestionLog != "off" {
		t.Fatalf("%+v", ov.QuestionLog)
	}
}
