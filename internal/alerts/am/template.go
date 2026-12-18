package am

import (
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/prometheus/alertmanager/alert"
	amtemplate "github.com/prometheus/alertmanager/template"
	"github.com/prometheus/common/model"
)

// A receiver's own message is Alertmanager template text executed on
// upstream's template data with upstream's functions (template.DefaultFuncs),
// bounded in time and size. The result is plain text: the channel escapes it.

// TemplateTimeout bounds one execution.
const TemplateTimeout = 2 * time.Second

// ErrTemplateTooLong: the output passed the cap given to Execute.
var ErrTemplateTooLong = errors.New("the message is longer than the channel allows")

// errStop ends an execution whose output is already too long.
type limitWriter struct {
	b   strings.Builder
	max int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.b.Len()+len(p) > w.max {
		return 0, ErrTemplateTooLong
	}
	return w.b.Write(p)
}

func parse(text string) (*template.Template, error) {
	return template.New("").Option("missingkey=zero").Funcs(template.FuncMap(amtemplate.DefaultFuncs)).Parse(text)
}

// Execute runs text on data within timeout; the output may not pass maxLen
// bytes.
func Execute(text string, data *amtemplate.Data, maxLen int, timeout time.Duration) (string, error) {
	t, err := parse(text)
	if err != nil {
		return "", err
	}
	type result struct {
		s   string
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: fmt.Errorf("the template failed: %v", r)}
			}
		}()
		w := &limitWriter{max: maxLen}
		err := t.Execute(w, data)
		done <- result{s: w.b.String(), err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		if r.err != nil {
			if errors.Is(r.err, ErrTemplateTooLong) {
				return "", ErrTemplateTooLong
			}
			return "", r.err
		}
		return r.s, nil
	case <-timer.C:
		// text/template cannot be stopped; the goroutine ends with its output cap.
		return "", fmt.Errorf("the template ran longer than %s", timeout)
	}
}

// CheckTemplate parses a template and runs it once on sample data.
func CheckTemplate(t *TemplateOverride) error {
	sample := Data("default", model.LabelSet{"alertname": "Example"}, []*alert.Alert{alert.New(model.Alert{
		Labels:      model.LabelSet{"alertname": "Example", "severity": "warning", "namespace": "default"},
		Annotations: model.LabelSet{"summary": "An example alert"},
		StartsAt:    time.Unix(0, 0).UTC(),
	}, time.Unix(0, 0).UTC(), false)}, time.Unix(60, 0).UTC(), "")
	for _, s := range []string{t.Title, t.Text} {
		if s == "" {
			continue
		}
		if _, err := Execute(s, sample, 64<<10, TemplateTimeout); err != nil {
			return err
		}
	}
	return nil
}

var dataTemplate, _ = amtemplate.New()

// Data is upstream's template data for alerts of a group, their status taken
// at now rather than from the wall clock.
func Data(receiver string, groupLabels model.LabelSet, alerts []*alert.Alert, now time.Time, externalURL string) *amtemplate.Data {
	d := dataTemplate.Data(receiver, groupLabels, nil, "", alerts...)
	firing := false
	for i, a := range alerts {
		st := string(model.AlertFiring)
		if a.ResolvedAt(now) {
			st = string(model.AlertResolved)
		} else {
			firing = true
		}
		d.Alerts[i].Status = st
	}
	d.Status = string(model.AlertResolved)
	if firing {
		d.Status = string(model.AlertFiring)
	}
	// The receiver name is not a regular expression in k9w's messages.
	d.Receiver = receiver
	d.ExternalURL = externalURL
	amtemplate.MarkRouteLabelsRendered(d)
	return d
}
