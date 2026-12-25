package am

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"text/template"
	"text/template/parse"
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

// maxRangeDepth bounds nested range actions.
const maxRangeDepth = 2

func parseTemplate(text string) (*template.Template, error) {
	t, err := template.New("").Option("missingkey=zero").Funcs(templateFuncs()).Parse(text)
	if err != nil {
		return nil, err
	}
	if len(t.Templates()) > 1 {
		return nil, errors.New("define and block are not supported")
	}
	if err := checkTree(t.Tree.Root, 0); err != nil {
		return nil, err
	}
	return t, nil
}

// rangesOverData says whether a range loops over a field of the data
// (.Alerts, $.Alerts, $a.Labels.SortedPairs): never over a number, a
// variable or what a function returns, which the data does not bound.
func rangesOverData(p *parse.PipeNode) bool {
	if p == nil || len(p.Cmds) != 1 || len(p.Cmds[0].Args) != 1 {
		return false
	}
	switch a := p.Cmds[0].Args[0].(type) {
	case *parse.FieldNode:
		return true
	case *parse.VariableNode:
		return len(a.Ident) > 1
	}
	return false
}

// checkTree refuses what could run for long without writing anything: an
// execution cannot be stopped once started. The output and the values of the
// functions are capped (templateFuncs).
// Loops over the data are bounded by the alerts of a group; a loop over a
// number, a recursive template, or deeply nested loops are not.
func checkTree(n parse.Node, depth int) error {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, c := range n.Nodes {
			if err := checkTree(c, depth); err != nil {
				return err
			}
		}
	case *parse.TemplateNode:
		return errors.New("template calls are not supported")
	case *parse.RangeNode:
		if depth+1 > maxRangeDepth {
			return fmt.Errorf("at most %d nested range actions", maxRangeDepth)
		}
		if !rangesOverData(n.Pipe) {
			return errors.New("range may only loop over a field of the data, such as .Alerts or .Labels.SortedPairs")
		}
		if err := checkTree(n.List, depth+1); err != nil {
			return err
		}
		return checkTree(n.ElseList, depth)
	case *parse.IfNode:
		if err := checkTree(n.List, depth); err != nil {
			return err
		}
		return checkTree(n.ElseList, depth)
	case *parse.WithNode:
		if err := checkTree(n.List, depth); err != nil {
			return err
		}
		return checkTree(n.ElseList, depth)
	}
	return nil
}

// Execute runs text on data within timeout; the output may not pass maxLen
// bytes.
func Execute(text string, data *amtemplate.Data, maxLen int, timeout time.Duration) (string, error) {
	t, err := parseTemplate(text)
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
		// text/template cannot be stopped: the goroutine runs on until the
		// template ends or its output passes the cap. parseTemplate refuses the
		// templates that could loop for long without output.
		return "", fmt.Errorf("the template ran longer than %s", timeout)
	}
}

// CheckTemplate parses a template and runs it once on sample data.
func CheckTemplate(t *TemplateOverride) error {
	sample := sampleTemplateData()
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

func sampleTemplateData() *amtemplate.Data {
	return Data("default", model.LabelSet{"alertname": "Example"}, []*alert.Alert{alert.New(model.Alert{
		Labels:      model.LabelSet{"alertname": "Example", "severity": "warning", "namespace": "default"},
		Annotations: model.LabelSet{"summary": "An example alert"},
		StartsAt:    time.Unix(0, 0).UTC(),
	}, time.Unix(0, 0).UTC(), false)}, time.Unix(60, 0).UTC(), "")
}

// dataTemplate builds upstream's template data; Data sets the external URL
// itself, but upstream reads it (nil without one).
var dataTemplate = func() *amtemplate.Template {
	t, err := amtemplate.New()
	if err != nil {
		panic("am: " + err.Error())
	}
	t.ExternalURL = &url.URL{}
	return t
}()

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
