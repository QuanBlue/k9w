package alerts

import (
	"net/url"
	"slices"
	"strings"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// Messages about alerts from outside k9w (Prometheus, vmalert): their
// labels and annotations are untrusted text, so everything is escaped and
// clipped, and only http(s) links are kept.

// externalLabels are the labels shown with an external alert, in this order.
var externalLabels = []model.LabelName{"namespace", "pod", "deployment", "statefulset", "daemonset", "job", "node", "service", "instance"}

// externalTarget names one external alert: its summary, else its alertname.
func externalTarget(a *alert.Alert) string {
	t := strings.Join(strings.Fields(string(a.Annotations[am.AnnotationSummary])), " ")
	if t == "" {
		t = string(a.Labels[am.LabelAlertname])
	}
	return clipRunes(t, 150)
}

// httpURL returns u if it is an absolute http(s) address.
func httpURL(u string) string {
	p, err := url.Parse(strings.TrimSpace(u))
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" || len(u) > 1000 {
		return ""
	}
	return p.String()
}

// externalItem renders one external alert of a message.
func externalItem(it alertItem, state string) string {
	a := it.ext
	var b strings.Builder
	b.WriteString("• <b>")
	b.WriteString(escape(it.target))
	b.WriteString("</b>")
	var ls []string
	for _, n := range externalLabels {
		if v := a.Labels[n]; v != "" {
			ls = append(ls, string(n)+"="+clipRunes(string(v), 80))
		}
	}
	if len(ls) > 0 {
		b.WriteString("\n  <code>")
		b.WriteString(escape(strings.Join(ls, " ")))
		b.WriteString("</code>")
	}
	if d := formatAlertDetail(it.detail); d != "" && state != "resolved" {
		b.WriteString("\n  ")
		b.WriteString(d)
	}
	var links []string
	if u := httpURL(string(a.Annotations["runbook_url"])); u != "" {
		links = append(links, `<a href="`+escape(u)+`">runbook</a>`)
	}
	if u := httpURL(a.GeneratorURL); u != "" {
		links = append(links, `<a href="`+escape(u)+`">source</a>`)
	}
	if len(links) > 0 {
		b.WriteString("\n  ")
		b.WriteString(strings.Join(links, " · "))
	}
	return b.String()
}

// externalEmoji is the mark of a message by the highest severity in it.
func externalEmoji(items []alertItem, state string) string {
	switch state {
	case "repeat":
		return "🟠"
	case "resolved":
		return "✅"
	}
	sev := []string{}
	for _, it := range items {
		if it.ext != nil {
			sev = append(sev, string(it.ext.Labels[am.LabelSeverity]))
		}
	}
	switch {
	case slices.Contains(sev, SeverityCritical):
		return "🔴"
	case slices.Contains(sev, SeverityWarning):
		return "🟡"
	}
	return "🔵"
}
