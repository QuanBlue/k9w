package am

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/config"
)

func TestConfigErrorText(t *testing.T) {
	if got := (&ConfigError{Line: 4, Message: "bad"}).Error(); got != "line 4: bad" {
		t.Errorf("with a line: %q", got)
	}
	if got := (&ConfigError{Message: "bad"}).Error(); got != "bad" {
		t.Errorf("without a line: %q", got)
	}
}

func TestParseConfigShapeRefusals(t *testing.T) {
	const ok = "route: {receiver: r}\nreceivers:\n- name: r\n"
	cases := []struct{ name, yaml, want string }{
		{"empty", "  \n", "the configuration is empty"},
		{"a list", "- a\n", "must be a mapping"},
		{"url template", ok + "  webhook_configs:\n  - url: 'https://h.example/{{ .Status }}'\n", "cannot be a template"},
		{"global not a mapping", "global: 5\n" + ok, "global must be a mapping"},
		{"receiver key", ok + "  foo: 1\n", "receiver key foo is not used"},
		{"receivers not a list", "route: {receiver: r}\nreceivers: {name: r}\n", "cannot unmarshal"},
		{"receiver not a mapping", "route: {receiver: r}\nreceivers: [r]\n", "cannot unmarshal"},
		{"webhooks not a list", ok + "  webhook_configs: 5\n", "cannot unmarshal"},
		{"webhook not a mapping", ok + "  webhook_configs: [5]\n", "cannot unmarshal"},
		{"http_config not a mapping", ok + "  webhook_configs:\n  - url: https://h.example/\n    http_config: 5\n", "cannot unmarshal"},
	}
	for _, c := range cases {
		_, err := ParseConfig(c.yaml, nil, Checks{})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestParseConfigCutsALongUpstreamMessage(t *testing.T) {
	_, err := ParseConfig("route:\n  receiver: r\n  "+strings.Repeat("k", 600)+": 1\nreceivers: [{name: r}]\n", nil, Checks{})
	var ce *ConfigError
	if !errors.As(err, &ce) || !strings.HasSuffix(ce.Message, "…") || len(ce.Message) != 400+len("…") {
		t.Fatalf("%d bytes: %v", len(ce.Message), err)
	}
}

func TestParseConfigBindingLimits(t *testing.T) {
	const ok = "route: {receiver: r}\nreceivers:\n- name: r\n"
	chs := make([]string, maxChannelsPerReceiver+1)
	for i := range chs {
		chs[i] = fmt.Sprint("c", i)
	}
	big := strings.Repeat("x", MaxTemplateBytes+1)
	cases := []struct {
		name, want string
		b          Binding
	}{
		{"too many channels", "at most 32 channels", Binding{Channels: chs}},
		{"empty id", `unknown channel ""`, Binding{Channels: []string{""}}},
		{"large title", "larger than 8 KiB", Binding{Template: &TemplateOverride{Title: big}}},
		{"large text", "larger than 8 KiB", Binding{Template: &TemplateOverride{Text: big}}},
	}
	for _, c := range cases {
		_, err := ParseConfig(ok, Bindings{"r": c.b}, Checks{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A long unknown id is cut in the message.
	long := strings.Repeat("a", 200)
	_, err := ParseConfig(ok, Bindings{"r": {Channels: []string{long}}}, Checks{Channel: func(string) bool { return false }})
	if err == nil || !strings.Contains(err.Error(), strings.Repeat("a", 64)) || strings.Contains(err.Error(), strings.Repeat("a", 65)) {
		t.Errorf("long id: %v", err)
	}
}

func TestNormBindings(t *testing.T) {
	got := NormBindings(Bindings{
		"a": {Channels: []string{" x ", "x", "", "y"}, Template: &TemplateOverride{}},
		"b": {Template: &TemplateOverride{Title: "t"}},
	})
	if !slices.Equal(got["a"].Channels, []string{"x", "y"}) || got["a"].Template != nil {
		t.Errorf("a: %+v", got["a"])
	}
	if got["b"].Channels == nil || len(got["b"].Channels) != 0 || got["b"].Template == nil {
		t.Errorf("b: %+v", got["b"])
	}
}

func TestMaxRepeatLooksAtChildRoutes(t *testing.T) {
	cfg, err := config.Load("route:\n  receiver: r\n  repeat_interval: 1h\n  routes:\n  - routes:\n    - repeat_interval: 9h\nreceivers: [{name: r}]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := MaxRepeat(cfg); got != 9*time.Hour {
		t.Fatalf("MaxRepeat = %v", got)
	}
}

func TestDefaultConfigPanicsOnTimingUpstreamRefuses(t *testing.T) {
	defer func() {
		if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "the default configuration does not load") {
			t.Fatalf("recovered %v", r)
		}
	}()
	DefaultConfig(Timing{GroupWait: -time.Second, GroupInterval: time.Minute, RepeatInterval: time.Hour})
}

func TestParseConfigTakesAPlainHTTPConfig(t *testing.T) {
	cfg, err := ParseConfig("route: {receiver: r}\nreceivers:\n- name: r\n  webhook_configs:\n  - url: https://h.example/\n    http_config: {follow_redirects: false}\n", nil, Checks{})
	if err != nil || cfg.Receivers[0].WebhookConfigs[0].HTTPConfig.FollowRedirects {
		t.Fatalf("%v", err)
	}
}
