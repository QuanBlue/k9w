package alerts

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
)

// A change asked for in the private chat (ADR 0023): the assistant prepares a
// proposal in the person's own conversation, the bot sends what it changes, and
// the person approves it in k9w, through every gate of any other write.

const (
	maxDiffShown = 30
	maxDiffUnits = 2200
)

var actionTitles = map[string]string{
	ai.ActionScale:        "Scale",
	ai.ActionRestart:      "Restart",
	ai.ActionDelete:       "Delete",
	ai.ActionApply:        "Edit",
	ai.ActionHelmRollback: "Helm rollback",
	ai.ActionConnect:      "Test connection",
}

// resourceOf is the resource of a GVR string ("apps/v1/deployments").
func resourceOf(gvr string) string { return gvr[strings.LastIndexByte(gvr, '/')+1:] }

// proposalURL opens the conversation of a proposal in k9w; "" without a public
// URL a phone can open.
func (s *Service) proposalURL(cluster, conv string) string {
	u := s.linkFor(cluster)
	if u == "" || conv == "" {
		return ""
	}
	return strings.TrimRight(u, "/") + "/#ai=" + url.QueryEscape(conv)
}

func formatProposal(c *ai.Card, cluster, displayName string, linked bool, now time.Time) string {
	title := actionTitles[c.Kind]
	if title == "" {
		title = "Change"
	}
	var b strings.Builder
	b.WriteString("🛠 <b>Proposed change</b> (not applied yet)\n\n")
	target := "<code>" + escape(resourceOf(c.GVR)+"/"+c.Name) + "</code>"
	if c.Kind == ai.ActionHelmRollback {
		target = "<code>" + escape(c.Name) + "</code>"
	}
	b.WriteString("<b>" + title + "</b> " + target + "\n")
	if c.Namespace != "" {
		b.WriteString("Namespace: <code>" + escape(c.Namespace) + "</code>\n")
	}
	switch {
	case c.ReplicasFrom != nil && c.ReplicasTo != nil:
		fmt.Fprintf(&b, "Replicas: <code>%d → %d</code>\n", *c.ReplicasFrom, *c.ReplicasTo)
	case c.Kind == ai.ActionHelmRollback:
		fmt.Fprintf(&b, "Revision: <code>%d → %d</code>\n", c.RevisionFrom, c.RevisionTo)
	case c.Kind == ai.ActionConnect:
		tlsNote := ""
		if c.TLS {
			tlsNote = " (TLS)"
		}
		fmt.Fprintf(&b, "Container: <code>%s</code>\nTarget: <code>%s:%d%s</code>\n", escape(c.Container), escape(c.Host), c.Port, tlsNote)
	case c.Kind == ai.ActionApply:
		b.WriteString(formatDiff(c))
	}
	for _, w := range append([]string{c.Impact}, c.Warnings...) {
		if w != "" {
			b.WriteString("\n⚠️ " + escape(clipRunes(w, 300)) + "\n")
		}
	}
	switch {
	case !c.Executable:
		b.WriteString("\n⛔ <b>k9w cannot apply it:</b> " + escape(clipRunes(c.Blocked, 300)))
	case linked:
		b.WriteString("\n👉 Review the diff in k9w and approve or reject it there" + expiresIn(c.Expires, now) + ".")
	default:
		b.WriteString("\n👉 Open k9w, then the assistant's history (<code>/history</code>), to approve or reject it" + expiresIn(c.Expires, now) + ".")
	}
	if footer := formatFooter("", cluster, displayName); footer != "" {
		b.WriteString("\n\n" + footer)
	}
	return b.String()
}

func expiresIn(expires string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil || !t.After(now) {
		return ""
	}
	return fmt.Sprintf(" within %d minutes", waitMinutes(t.Sub(now)))
}

func formatDiff(c *ai.Card) string {
	lines, more, hidden := c.ShortDiff(maxDiffShown)
	size := 0
	for i, l := range lines {
		lines[i] = clipRunes(l, 160)
		if size += units(lines[i]) + 1; size > maxDiffUnits {
			more += len(lines) - i
			lines = lines[:i]
			break
		}
	}
	out := ""
	if len(lines) > 0 {
		out = "\n<pre><code class=\"language-diff\">" + escape(strings.Join(lines, "\n")) + "</code></pre>\n"
	}
	if more > 0 {
		out += fmt.Sprintf("<i>%d more lines in k9w</i>\n", more)
	}
	if hidden {
		out += "\n<i>It changes values that look like credentials: see them in k9w.</i>\n"
	}
	return out
}

func (s *Service) sendProposal(ctx context.Context, m messenger, q ask, conv string, card *ai.Card) (string, error) {
	link := s.proposalURL(q.cluster, conv)
	var buttons []button
	if link != "" {
		text := "Review in k9w"
		if !card.Executable {
			text = "Open in k9w"
		}
		buttons = []button{{Text: text, URL: link}}
	}
	replyTo := ""
	if m.Kind() == ChannelMattermost {
		replyTo = q.replyTo
	}
	body := m.FromHTML(formatProposal(card, q.cluster, s.clusterInfo(q.cluster).DisplayName, link != "", s.now()))
	return m.Send(ctx, q.chat, body, replyTo, buttons)
}
