package am

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"
)

func TestTemplateRefusals(t *testing.T) {
	cases := map[string]string{
		`{{ range len .Alerts }}x{{ end }}`:                        "range may only loop",
		`{{ range 5 }}x{{ end }}`:                                  "range may only loop",
		`{{ template "x" . }}`:                                     "template calls are not supported",
		`{{ if .Status }}{{ range 5 }}{{ end }}{{ end }}`:          "range may only loop",
		`{{ with .Status }}{{ range 5 }}{{ end }}{{ end }}`:        "range may only loop",
		`{{ with .Status }}a{{ else }}{{ template "x" }}{{ end }}`: "template calls",
		`{{ range .Alerts }}{{ template "x" }}{{ end }}`:           "template calls",
	}
	for text, want := range cases {
		if _, err := parseTemplate(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
}

func TestExecuteReturnsTheTemplateError(t *testing.T) {
	out, err := Execute(`{{ index .Alerts 5 }}`, Data("r", nil, sampleData(1), t0, ""), 100, time.Second)
	if err == nil || errors.Is(err, ErrTemplateTooLong) || !strings.Contains(err.Error(), "out of range") || out != "" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestDataTakesTheStatusAtNow(t *testing.T) {
	a := alert.New(model.Alert{Labels: model.LabelSet{"alertname": "A"}, StartsAt: t0, EndsAt: t0.Add(time.Hour)}, t0, false)
	b := alert.New(model.Alert{Labels: model.LabelSet{"alertname": "B"}, StartsAt: t0, EndsAt: t0.Add(time.Minute)}, t0, false)
	d := Data("r", nil, []*alert.Alert{a, b}, t0.Add(30*time.Minute), "https://k9w.example")
	if d.Status != "firing" || d.Alerts[0].Status != "firing" || d.Alerts[1].Status != "resolved" || d.Receiver != "r" || d.ExternalURL != "https://k9w.example" {
		t.Fatalf("%+v", d)
	}
	if d := Data("r", nil, []*alert.Alert{a, b}, t0.Add(2*time.Hour), ""); d.Status != "resolved" {
		t.Fatalf("all resolved: %s", d.Status)
	}
}
