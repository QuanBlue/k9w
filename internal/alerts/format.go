package alerts

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Telegram's HTML parse mode: only <, > and & need escaping, which is why it is
// used instead of MarkdownV2. The model answers in light Markdown (fenced code,
// headings, lists, blockquotes, `code`, **bold**, *italic*, ~~strike~~); that
// is turned into the tags Telegram knows.

const (
	// maxMessage is Telegram's limit of one message, counted in UTF-16 units.
	// The tags are counted too, so a chunk is never over it.
	maxMessage = 4096
	// maxChunks bounds one answer.
	maxChunks = 4
	// maxCodeLines is how long a code block (a log, a manifest) may be before
	// its middle is cut.
	maxCodeLines = 60
	headCode     = 8
	tailCode     = 40
	// expandAlertItems is the number of items above which an alert list is
	// wrapped in an expandable blockquote so long alerts do not flood the chat.
	expandAlertItems = 5
)

const (
	preOpen         = "<pre>"
	preClose        = "</pre>"
	quoteOpen       = "<blockquote>"
	expandQuoteOpen = "<blockquote expandable>"
	quoteClose      = "</blockquote>"
	// divider is a Markdown rule ("---"): Telegram has no tag for one.
	divider = "──────────────"
)

var (
	boldRE       = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	strikeRE     = regexp.MustCompile(`~~([^~\n<>]+)~~`)
	code2RE      = regexp.MustCompile("``([^`\n]+)``")
	codeRE       = regexp.MustCompile("`([^`\n]+)`")
	headingRE    = regexp.MustCompile(`^#{1,6}[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$`)
	bulletRE     = regexp.MustCompile(`^([ \t]*)(?:[-*+]|•)[ \t]+(.+)$`)
	orderedRE    = regexp.MustCompile(`^([ \t]*)(\d+\.)[ \t]+(.+)$`)
	quoteRE      = regexp.MustCompile(`^[ \t]*>[ \t]?(.*)$`)
	ruleRE       = regexp.MustCompile(`^[ \t]*(?:[-*_][ \t]*){3,}$`)
	detailCodeRE = regexp.MustCompile(`(\s*\()?(\b\d+(?:%| restarts?\b)|count=\d+\b)(\))?`)
	tagRE        = regexp.MustCompile(`</?(?:b|i|s|code|pre|blockquote|a)(?: expandable| href="[^"]*")?>`)
)

func escape(s string) string { return html.EscapeString(s) }

// plain turns the HTML of a message back into text.
func plain(s string) string { return html.UnescapeString(tagRE.ReplaceAllString(s, "")) }

func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// clipUnits cuts s to at most budget UTF-16 code units (Telegram's limit unit).
func clipUnits(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if units(s) <= budget {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		rl := utf16.RuneLen(r)
		if n+rl+1 > budget {
			break
		}
		b.WriteRune(r)
		n += rl
	}
	b.WriteRune('…')
	return b.String()
}

type lineKind uint8

const (
	lineText lineKind = iota
	lineBlank
	lineHeading
	lineBullet
	lineQuote
	lineCode
	lineRule
)

type mdLine struct {
	kind   lineKind
	text   string
	prefix string
}

// lines splits Markdown into structured lines, cutting long code blocks and
// inserting clean blank separators between sections.
func lines(md string) []mdLine {
	var raw []mdLine
	var block []string
	in := false
	flush := func() {
		if len(block) > maxCodeLines {
			cut := len(block) - headCode - tailCode
			short := append([]string{}, block[:headCode]...)
			short = append(short, fmt.Sprintf("… %d lines cut …", cut))
			block = append(short, block[len(block)-tailCode:]...)
		}
		for _, l := range block {
			raw = append(raw, mdLine{kind: lineCode, text: l})
		}
		block = nil
	}
	for _, l := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			if in {
				flush()
			}
			in = !in
			continue
		}
		if in {
			block = append(block, l)
			continue
		}
		switch {
		case ruleRE.MatchString(l):
			raw = append(raw, mdLine{kind: lineRule, text: divider})
		case strings.TrimSpace(l) == "":
			raw = append(raw, mdLine{kind: lineBlank})
		case headingRE.MatchString(l):
			m := headingRE.FindStringSubmatch(l)
			raw = append(raw, mdLine{kind: lineHeading, text: m[1]})
		case quoteRE.MatchString(l):
			m := quoteRE.FindStringSubmatch(l)
			raw = append(raw, mdLine{kind: lineQuote, text: m[1]})
		case bulletRE.MatchString(l):
			m := bulletRE.FindStringSubmatch(l)
			pfx := "• "
			if len(m[1]) >= 2 || strings.Contains(m[1], "\t") {
				pfx = "  • "
			}
			raw = append(raw, mdLine{kind: lineBullet, text: m[2], prefix: pfx})
		case orderedRE.MatchString(l):
			m := orderedRE.FindStringSubmatch(l)
			pfx := m[2] + " "
			if len(m[1]) >= 2 || strings.Contains(m[1], "\t") {
				pfx = "  " + pfx
			}
			raw = append(raw, mdLine{kind: lineBullet, text: m[3], prefix: pfx})
		default:
			raw = append(raw, mdLine{kind: lineText, text: l})
		}
	}
	flush()
	// A rule separates sections on its own: no blank lines around it, and none
	// at the start, at the end or next to another one.
	var out []mdLine
	trim := func() {
		for len(out) > 0 && (out[len(out)-1].kind == lineBlank || out[len(out)-1].kind == lineRule) {
			out = out[:len(out)-1]
		}
	}
	for _, l := range raw {
		if l.kind == lineBlank {
			if len(out) > 0 && out[len(out)-1].kind != lineBlank && out[len(out)-1].kind != lineRule {
				out = append(out, l)
			}
			continue
		}
		if l.kind == lineRule {
			if trim(); len(out) > 0 {
				out = append(out, l)
			}
			continue
		}
		if len(out) > 0 {
			prev := out[len(out)-1]
			needBlank := false
			switch {
			case prev.kind == lineBlank || prev.kind == lineRule:
			case l.kind == lineHeading:
				needBlank = true
			case prev.kind == lineBullet && l.kind == lineText:
				needBlank = true
			case prev.kind == lineText && l.kind == lineBullet && !strings.HasSuffix(strings.TrimSpace(prev.text), ":"):
				needBlank = true
			}
			if needBlank {
				out = append(out, mdLine{kind: lineBlank})
			}
		}
		out = append(out, l)
	}
	trim()
	return out
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// replaceItalic turns *italic* spans into <i>italic</i> without touching
// arithmetic (2 * 3 * 4), globs inside words (a*b*c), or runs of asterisks.
func replaceItalic(s string) string {
	if !strings.ContainsRune(s, '*') {
		return s
	}
	var b strings.Builder
	n := len(s)
	for i := 0; i < n; {
		if s[i] != '*' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 < n && s[i+1] == '*' {
			for i < n && s[i] == '*' {
				b.WriteByte('*')
				i++
			}
			continue
		}
		if (i > 0 && isWordByte(s[i-1])) || i+1 >= n || s[i+1] == ' ' || s[i+1] == '\t' {
			b.WriteByte('*')
			i++
			continue
		}
		closeIdx := -1
		for j := i + 1; j < n; j++ {
			if s[j] == '<' {
				break
			}
			if s[j] != '*' {
				continue
			}
			if j+1 < n && s[j+1] == '*' {
				for j+1 < n && s[j+1] == '*' {
					j++
				}
				continue
			}
			if s[j-1] != ' ' && s[j-1] != '\t' && (j+1 == n || !isWordByte(s[j+1])) {
				closeIdx = j
				break
			}
		}
		if closeIdx < 0 {
			b.WriteByte('*')
			i++
			continue
		}
		b.WriteString("<i>")
		b.WriteString(s[i+1 : closeIdx])
		b.WriteString("</i>")
		i = closeIdx + 1
	}
	return b.String()
}

// extractCodeSpans turns balanced double- and single-backtick inline code spans
// into placeholders and strips any leftover unbalanced backticks so broken
// formatting never shows stray raw backtick characters in Telegram.
func extractCodeSpans(s string) (string, []string) {
	var spans []string
	take := func(inner string) string {
		spans = append(spans, "<code>"+inner+"</code>")
		return fmt.Sprintf("\x00%d\x00", len(spans)-1)
	}
	s = code2RE.ReplaceAllStringFunc(s, func(m string) string {
		return take(m[2 : len(m)-2])
	})
	s = codeRE.ReplaceAllStringFunc(s, func(m string) string {
		return take(m[1 : len(m)-1])
	})
	s = strings.ReplaceAll(s, "`", "")
	return s, spans
}

func inline(s string) string {
	s = escape(s)
	// Code spans first, so that ** and * inside one stay as written.
	var spans []string
	s, spans = extractCodeSpans(s)
	s = boldRE.ReplaceAllString(s, "<b>$1</b>")
	s = strikeRE.ReplaceAllString(s, "<s>$1</s>")
	s = replaceItalic(s)
	for i, sp := range spans {
		s = strings.Replace(s, fmt.Sprintf("\x00%d\x00", i), sp, 1)
	}
	return s
}

// renderHeading renders a Markdown heading as bold, keeping inline code spans
// outside <b> so tags never nest inside <code>.
func renderHeading(text string) string {
	s, spans := extractCodeSpans(escape(strings.TrimSpace(text)))
	s = boldRE.ReplaceAllString(s, "$1")
	var b strings.Builder
	wrapBold := func(part string) {
		if part != "" {
			b.WriteString("<b>")
			b.WriteString(part)
			b.WriteString("</b>")
		}
	}
	if len(spans) == 0 {
		wrapBold(s)
		return b.String()
	}
	rest := s
	for i, sp := range spans {
		before, after, _ := strings.Cut(rest, fmt.Sprintf("\x00%d\x00", i))
		wrapBold(before)
		b.WriteString(sp)
		rest = after
	}
	wrapBold(rest)
	return b.String()
}

type blockKind uint8

const (
	blockNone blockKind = iota
	blockPre
	blockQuote
)

func blockTags(blk blockKind) (open, close string) {
	switch blk {
	case blockPre:
		return preOpen, preClose
	case blockQuote:
		return quoteOpen, quoteClose
	default:
		return "", ""
	}
}

// Render turns an answer into the HTML messages to send, each within
// Telegram's limit. A code block or blockquote that crosses a boundary is
// closed and opened again. More than maxChunks messages are cut, and the text
// says so.
func Render(md string) []string {
	md = strings.ReplaceAll(strings.TrimSpace(md), "\x00", "")
	if md == "" {
		return nil
	}
	const room = maxMessage - 220 // headroom for closing tags, cut note and footer
	var chunks []string
	var b strings.Builder
	size := 0
	blk := blockNone
	pendingBlank := false
	write := func(s string) { b.WriteString(s); size += units(s) }
	closeBlock := func() {
		_, cl := blockTags(blk)
		write(cl)
		blk = blockNone
	}
	flush := func() {
		closeBlock()
		// The end of a message separates as well as a rule does.
		if s := strings.TrimSpace(strings.TrimSuffix(b.String(), "\n"+divider)); s != "" {
			chunks = append(chunks, s)
		}
		b.Reset()
		size = 0
		pendingBlank = false
	}
	for _, l := range lines(md) {
		if l.kind == lineBlank {
			if size > 0 {
				closeBlock()
				pendingBlank = true
			}
			continue
		}
		if l.kind == lineRule && (size == 0 || size+units(quoteClose)+units(divider)+1 > room) {
			flush()
			continue
		}
		wantBlk := blockNone
		switch l.kind {
		case lineCode:
			wantBlk = blockPre
		case lineQuote:
			wantBlk = blockQuote
		}
		// One line longer than a message is split into pieces first; an escaped
		// rune with inline tags is at most 7 units.
		for pi, piece := range splitLong(l.text, room/7) {
			var r string
			switch l.kind {
			case lineCode:
				r = escape(piece)
			case lineHeading:
				r = renderHeading(piece)
			case lineBullet:
				if pi == 0 {
					r = l.prefix + inline(piece)
				} else {
					r = inline(piece)
				}
			default:
				r = inline(piece)
			}
			extra := units(r) + 1
			if pendingBlank {
				extra++
			}
			if wantBlk != blk {
				_, cl := blockTags(blk)
				op, _ := blockTags(wantBlk)
				extra += len(cl) + len(op)
			}
			if size+extra > room {
				flush()
			}
			if wantBlk != blk {
				closeBlock()
			}
			if size > 0 {
				if pendingBlank {
					write("\n\n")
				} else {
					write("\n")
				}
			}
			pendingBlank = false
			if wantBlk != blk {
				op, _ := blockTags(wantBlk)
				write(op)
				blk = wantBlk
			}
			write(r)
		}
	}
	flush()
	if len(chunks) > maxChunks {
		chunks = chunks[:maxChunks]
		chunks[maxChunks-1] = appendTail(chunks[maxChunks-1], "\n\n<i>… the answer was cut. Open k9w for the rest.</i>")
	}
	return chunks
}

// appendTail appends tail to chunk, trimming trailing lines if needed so the
// result stays within Telegram's limit with balanced block tags.
func appendTail(chunk, tail string) string {
	if tail == "" {
		return chunk
	}
	if units(chunk)+units(tail) <= maxMessage {
		return chunk + tail
	}
	clipped := clipChunk(chunk, maxMessage-units(tail)-len(quoteClose))
	if clipped == "" {
		return strings.TrimLeft(tail, "\n")
	}
	return clipped + tail
}

// clipChunk makes room for a trailing note by dropping the last lines, keeping
// block tags balanced.
func clipChunk(s string, budget int) string {
	for units(s) > budget {
		i := strings.LastIndexByte(s, '\n')
		if i < 0 {
			return ""
		}
		s = s[:i]
	}
	s = strings.TrimRight(s, "\n")
	if strings.Count(s, preOpen) > strings.Count(s, preClose) {
		s += preClose
	}
	if strings.Count(s, quoteOpen) > strings.Count(s, quoteClose) {
		s += quoteClose
	}
	return s
}

func splitLong(s string, n int) []string {
	r := []rune(s)
	if len(r) <= n {
		return []string{s}
	}
	var out []string
	for len(r) > n {
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return append(out, string(r))
}

// ---- shared message formatting helpers ----

// footerLink links the visible app address to the full installation URL.
// Keep escaped path segments intact and clip only the label, never the href.
func footerLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return ""
		}
		host += ":" + port
	}
	u.Host = host
	if u.RawPath != "" && u.RawPath != u.EscapedPath() {
		// A literal space or non-ASCII byte makes EscapedPath discard the
		// entire RawPath, including encoded slashes. Keep the percent escapes
		// already validated by url.Parse while encoding the other bytes.
		u.RawPath = strings.ReplaceAll((&url.URL{Path: u.RawPath}).EscapedPath(), "%25", "%")
	}
	label := host + strings.TrimRight(u.EscapedPath(), "/")
	href := strings.TrimRight(u.String(), "/") + "/"
	return `<a href="` + escape(href) + `">` + escape(clipRunes(label, 128)) + "</a>"
}

// clusterLabel formats a cluster for footers: "DisplayName (id)" when a
// distinct display name is known, otherwise just id.
func clusterLabel(id, displayName string) string {
	if displayName != "" && displayName != id {
		return displayName + " (" + id + ")"
	}
	return id
}

// formatFooter builds the dim italic footer line used at the bottom of alerts,
// test messages, link confirmations, and AI answers.
func formatFooter(prefix, cluster, displayName string, publicURLs ...string) string {
	var parts []string
	if prefix != "" {
		parts = append(parts, escape(prefix))
	}
	if label := clusterLabel(cluster, displayName); label != "" {
		parts = append(parts, escape(label))
	}
	for _, raw := range publicURLs {
		if link := footerLink(raw); link != "" {
			parts = append(parts, link)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "<i>" + strings.Join(parts, " · ") + "</i>"
}

// formatAlertDetail escapes an alert item's detail line, rendering the prose
// in dim italics and highlighting numeric counts/percentages in monospace code.
func formatAlertDetail(detail string) string {
	s := escape(clipRunes(strings.Join(strings.Fields(detail), " "), 300))
	if s == "" {
		return ""
	}
	var b strings.Builder
	writeItalic := func(part string) {
		if strings.TrimSpace(part) == "" {
			b.WriteString(part)
			return
		}
		lead := len(part) - len(strings.TrimLeft(part, " \t"))
		trail := len(part) - len(strings.TrimRight(part, " \t"))
		b.WriteString(part[:lead])
		b.WriteString("<i>")
		b.WriteString(part[lead : len(part)-trail])
		b.WriteString("</i>")
		b.WriteString(part[len(part)-trail:])
	}
	pos := 0
	for _, loc := range detailCodeRE.FindAllStringSubmatchIndex(s, -1) {
		writeItalic(s[pos:loc[0]])
		if loc[2] >= 0 {
			b.WriteString(s[loc[2]:loc[3]])
		}
		b.WriteString("<code>")
		b.WriteString(s[loc[4]:loc[5]])
		b.WriteString("</code>")
		if loc[6] >= 0 {
			b.WriteString(s[loc[6]:loc[7]])
		}
		pos = loc[1]
	}
	writeItalic(s[pos:])
	return b.String()
}

func alertMetricsHint(kind string) string {
	switch kind {
	case KindOOM:
		return "If query_metrics is offered, check the memory trend and OOM kills (pod_memory, pod_oom_kills)."
	case KindCrashLoop:
		return "If query_metrics is offered, check the restarts and memory/CPU before the restarts (pod_restarts, pod_memory, pod_cpu)."
	case KindNodeNotReady, KindNodePressure:
		return "If query_metrics is offered, check node resource pressure (node_cpu, node_memory, node_disk)."
	case KindPVCUsage:
		return "If query_metrics is offered, check the volume usage trend (pvc_usage)."
	case KindImagePull:
		return "Check pod events for the image name, registry access, and pull credential errors."
	case KindPodPending:
		return "Check scheduler events for unmet resource, placement, or storage requirements."
	case KindWorkloadUnavailable:
		return "Check the controller's rollout status, pod readiness and events."
	case KindHPAMaxed:
		return "Check the autoscaler's metric targets and scaling conditions. If query_metrics is offered, compare the target pods' demand over time (pod_cpu, pod_memory)."
	case KindJobFailed:
		return "Check the Job's conditions, pod events and logs, and the owning CronJob if present."
	case KindCronJobMissed:
		return "Check the schedule and time zone, starting deadline, concurrency policy, active Jobs and controller events."
	case KindPVCPending:
		return "Check claim events, the StorageClass provisioner and binding mode, and matching volumes."
	case KindRolloutStuck:
		return "Check Deployment and ReplicaSet events, then look for image pull, scheduling and readiness failures in the new pods."
	case KindServiceNoEndpoints:
		return "Compare the Service selector with pod labels, then check EndpointSlice readiness and the matching pods' events."
	case KindDiskFillForecast:
		return "If query_metrics is offered, verify the recent usage trend (pvc_usage or node_disk). Check for a growing workload, retention changes or stale data on the filesystem."
	case KindClusterUnreachable:
		return "This alert is from k9w's cluster health monitor; the unreachable cluster cannot be queried right now. Explain likely connectivity, TLS, DNS, or credential causes from the error text and what to check in Admin > Clusters."
	case KindBackupFailed:
		return "This alert is from k9w's scheduled backup to object storage. Explain likely object-storage, permission, encryption, or schedule causes from the error text and what to check in Admin > Backup."
	case KindAlertSourceSilent:
		return "This alert is from k9w: Prometheus or vmalert stopped sending alerts to it. Explain likely causes (the source is down, its alerting configuration or the ingest token changed, a network policy blocks it) and what to check."
	}
	return ""
}

func severityEmoji(kind, state string) string {
	switch state {
	case "repeat":
		return "🟠"
	case "resolved":
		return "✅"
	}
	switch kind {
	case KindPVCUsage, KindCertExpiry, KindHPAMaxed, KindNodePressure:
		return "🟡"
	case KindSecurity, KindSecurityFinding:
		return "🚨"
	default:
		return "🔴"
	}
}

func formatTestMessage(cluster, displayName, publicURL string) string {
	out := "🔔 <b>[" + escape(cluster) + "] k9w test message</b>\n\n" +
		"Alerts for cluster <code>" + escape(cluster) + "</code> will arrive here."
	footer := formatFooter("", cluster, displayName, publicURL)
	if units(out)+2+units(footer) > maxMessage {
		footer = formatFooter("", cluster, displayName)
	}
	if footer != "" {
		out += "\n\n" + footer
	}
	return out
}

// formatPrivacyHint answers a message naming only another bot that reached
// this bot in privacy mode, and says why Telegram sent it here: a command with
// no @bot right after it goes to the last bot that spoke in the group, and a
// plain message reaches a bot only as a reply to that bot.
func formatPrivacyHint(botName string, command bool) string {
	x := escape(botName)
	why := "because I was the last bot to speak here (with privacy mode on, a command without @bot right after it goes to that bot)"
	if !command {
		why = "because it replies to my message (with privacy mode on, a bot only sees replies to itself and commands)"
	}
	return "ℹ️ Telegram sent this to me, not to @" + x + ", " + why + ". Make every k9w bot a group admin (no rights needed) so <code>/ask @" + x + " …</code> works, or write <code>/ask@" + x + " …</code> with no space."
}

func formatK9wRedirect(otherBot, cluster string) string {
	clusterNote := ""
	if c := strings.TrimSpace(cluster); c != "" {
		clusterNote = " (cluster " + escape(clipRunes(c, 64)) + ")"
	}
	if otherBot == "" {
		return "ℹ️ This message is from another k9w bot" + clusterNote + ". I can't answer about another k9w's cluster — reply directly to that message to ask its bot."
	}
	x := escape(otherBot)
	return "ℹ️ This message is from @" + x + clusterNote + ". I can't answer about another k9w's cluster — ask it: <code>/ask@" + x + " …</code>"
}

var k9wAlertEmojis = []string{"🔴 ", "🟡 ", "🚨 ", "🟠 ", "✅ "}

func isKnownAlertTitle(title string) bool {
	for _, t := range kindTitles {
		if t == title {
			return true
		}
	}
	return false
}

func parseK9wAlertHeader(firstLine string) (cluster, title string, hasStatePrefix, ok bool) {
	rest := ""
	for _, em := range k9wAlertEmojis {
		if after, found := strings.CutPrefix(firstLine, em); found {
			rest = after
			break
		}
	}
	if rest == "" || !strings.HasPrefix(rest, "[") {
		return "", "", false, false
	}
	closeIdx := strings.IndexByte(rest, ']')
	if closeIdx <= 1 || closeIdx+2 > len(rest) || rest[closeIdx+1] != ' ' {
		return "", "", false, false
	}
	cluster = rest[1:closeIdx]
	if strings.ContainsAny(cluster, " \t\r\n[") {
		return "", "", false, false
	}
	title = rest[closeIdx+2:]
	if head, tail, found := strings.Cut(title, " · "); found {
		if n, err := strconv.Atoi(tail); err == nil && n > 1 {
			title = head
		}
	}
	if after, found := strings.CutPrefix(title, "Still open: "); found {
		title = after
		hasStatePrefix = true
	} else if after, found := strings.CutPrefix(title, "Resolved: "); found {
		title = after
		hasStatePrefix = true
	}
	if strings.TrimSpace(title) == "" {
		return "", "", false, false
	}
	return cluster, title, hasStatePrefix, true
}

func footerClusterLabel(lastPara, cluster string) (label, urlLabel string, ok bool) {
	if cluster == "" || strings.ContainsRune(lastPara, '\n') {
		return "", "", false
	}
	label, urlLabel, hasSep := strings.Cut(lastPara, " · ")
	if hasSep && strings.TrimSpace(urlLabel) == "" {
		return "", "", false
	}
	if label == cluster {
		return label, urlLabel, true
	}
	suffix := " (" + cluster + ")"
	if strings.HasSuffix(label, suffix) && len(label) > len(suffix) {
		return label, urlLabel, true
	}
	return "", "", false
}

func hasTextLinkForLabel(entities []tgEntity, urlLabel string) bool {
	if urlLabel == "" || len(entities) == 0 {
		return false
	}
	clipped := strings.HasSuffix(urlLabel, "…")
	prefix := strings.TrimSuffix(urlLabel, "…")
	for _, e := range entities {
		if e.Type != "text_link" || e.URL == "" {
			continue
		}
		u, err := url.Parse(e.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		if port := u.Port(); port != "" && !((u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443")) {
			host += ":" + port
		}
		got := host + strings.TrimRight(u.EscapedPath(), "/")
		if got == urlLabel || (clipped && strings.HasPrefix(got, prefix)) {
			return true
		}
	}
	return false
}

// isK9wMessage reports whether m was produced by a k9w install, using
// conservative markers written by k9w's own formatters (answer footer,
// alert header + matching cluster footer, test message, linked/help footers,
// and bare /ask or /new prompts).
func isK9wMessage(m *tgMessage) bool {
	ok, _ := parseK9wMessage(m)
	return ok
}

func parseK9wMessage(m *tgMessage) (bool, string) {
	if m == nil {
		return false, ""
	}
	if m.From != nil && (!m.From.IsBot || strings.EqualFold(m.From.Username, "GroupAnonymousBot")) {
		return false, ""
	}
	text, entities := m.Text, m.Entities
	if strings.TrimSpace(text) == "" {
		text, entities = m.Caption, m.CaptionEntities
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return false, ""
	}

	firstLine, _, _ := strings.Cut(text, "\n")
	firstLine = strings.TrimSpace(firstLine)
	lastLine := text
	if idx := strings.LastIndexByte(text, '\n'); idx >= 0 {
		lastLine = strings.TrimSpace(text[idx+1:])
	}

	// 1. k9w AI answer / AI error footer: "k9w AI · <clusterLabel>[ · <url>]"
	if after, found := strings.CutPrefix(lastLine, "k9w AI · "); found {
		label, _, _ := strings.Cut(after, " · ")
		label = strings.TrimSpace(label)
		if label != "" {
			return true, label
		}
	}

	// 2. k9w test message: "🔔 [<cluster>] k9w test message"
	if after, found := strings.CutPrefix(firstLine, "🔔 ["); found {
		if cluster, found2 := strings.CutSuffix(after, "] k9w test message"); found2 && cluster != "" && !strings.ContainsAny(cluster, " \t[]") {
			if idx := strings.LastIndex(text, "\n\n"); idx >= 0 {
				if label, _, ok := footerClusterLabel(strings.TrimSpace(text[idx+2:]), cluster); ok {
					return true, label
				}
			}
			return true, cluster
		}
	}

	// 3. k9w group linked confirmation: "✅ Group linked to k9w" + "Read-only · <clusterLabel>"
	if firstLine == "✅ Group linked to k9w" {
		if after, found := strings.CutPrefix(lastLine, "Read-only · "); found {
			label, _, _ := strings.Cut(after, " · ")
			label = strings.TrimSpace(label)
			if label != "" {
				return true, label
			}
		}
	}

	// 4. k9w help message: "🤖 k9w bot" + "Read-only in this group · <clusters>"
	if firstLine == "🤖 k9w bot" {
		if after, found := strings.CutPrefix(lastLine, "Read-only in this group · "); found {
			after = strings.TrimSpace(after)
			if after != "" {
				if strings.HasPrefix(after, "clusters: ") {
					return true, ""
				}
				return true, after
			}
		}
	}

	// 5. k9w bare /ask prompt and /new conversation notice.
	if text == "💬 Your question?\nReply to this message with it." {
		return true, ""
	}
	if firstLine == "🔄 Started a new conversation" && lastLine == "Your next question starts fresh." {
		if ls := strings.Split(text, "\n"); len(ls) == 3 {
			if cluster, found := strings.CutPrefix(strings.TrimSpace(ls[1]), "Cluster: "); found && cluster != "" {
				return true, cluster
			}
		}
	}

	// 6. k9w alert message:
	//    "<emoji> [<cluster>] [Still open: |Resolved: ]<title>[ · <N>]\n\n...\n\n<clusterLabel>[ · <url>]"
	if cluster, title, hasStatePrefix, ok := parseK9wAlertHeader(firstLine); ok {
		if idx := strings.LastIndex(text, "\n\n"); idx >= 0 {
			body := text[:idx]
			lastPara := strings.TrimSpace(text[idx+2:])
			if label, urlLabel, footerOK := footerClusterLabel(lastPara, cluster); footerOK {
				if isKnownAlertTitle(title) {
					return true, label
				}
				if strings.Contains(body, "\n\n• ") && (hasStatePrefix || hasTextLinkForLabel(entities, urlLabel)) {
					return true, label
				}
			}
		}
	}

	return false, ""
}

// formatUsageFor is how to talk to the bot: a title and one or two short lines per
// thing to do. /new and /help are not in <code>: Telegram then makes them
// tappable.
func formatUsageFor(linkedClusters []string, self botSelf) string {
	cluster, pick := "", ""
	if n := len(linkedClusters); n > 1 {
		cluster = linkedClusters[n-1] + " "
		pick = "Name the cluster first: " + escape(strings.Join(linkedClusters, ", ")) + ".\n"
	}
	askCmd := "/ask"
	if self.name != "" {
		askCmd = "/ask@" + escape(self.name)
	}
	privacyTip := ""
	if self.name != "" && !self.canReadAllGroupMessages {
		x := escape(self.name)
		privacyTip = "With several bots in one group, make each bot a group admin (no rights needed) so any <code>@" + x + "</code> form works, or write <code>/ask@" + x + " …</code> with no space.\n"
	}
	return "💬 <b>Ask a question</b>\n" +
		"<code>" + askCmd + " " + escape(cluster) + "why does pod api-1 keep restarting?</code>\n" +
		pick +
		"Reply to any message with <code>" + askCmd + " …</code> to ask about it.\n" +
		"To continue, reply to any alert or answer.\n" +
		privacyTip + "\n" +
		"🔑 <b>See a Secret</b>\n" +
		"<code>/secret " + escape(cluster) + "my-namespace/my-secret</code>\n" +
		"Only you see it, in the private chat.\n\n" +
		"🛠 <b>Change something</b>\n" +
		"Ask in the private chat, then approve it in k9w.\n\n" +
		"⌨️ <b>Commands</b>\n" +
		"/new  start a new conversation\n" +
		"/help  show this message\n\n"
}

func formatLinked(cluster, displayName string, self botSelf) string {
	return "✅ <b>Group linked to k9w</b>\n" +
		"Cluster: <code>" + escape(cluster) + "</code> · alerts arrive here.\n\n" +
		formatUsageFor([]string{cluster}, self) +
		formatFooter("Read-only", cluster, displayName)
}

func formatHelp(linkedClusters []string, self botSelf) string {
	footer := "Read-only in this group · "
	if len(linkedClusters) > 1 {
		footer += "clusters: "
	}
	return "🤖 <b>k9w bot</b>\n\n" +
		formatUsageFor(linkedClusters, self) +
		"<i>" + footer + escape(strings.Join(linkedClusters, ", ")) + "</i>"
}

func formatRateLimited(why string) string {
	return "⏳ <b>Rate limit reached</b>\n" + escape(why)
}

func formatPairSteps(fallbackURL string) string {
	step1 := "1. Open <b>Telegram</b> in k9w (<code>:telegram</code>)."
	if fallbackURL != "" {
		step1 = "1. Open <a href=\"" + escape(fallbackURL) + "\"><b>Telegram</b> in k9w</a> (<code>:telegram</code>)."
	}
	return "🔐 <b>Pair your Telegram account with k9w</b>\n" +
		"This Telegram account is not paired yet.\n\n" +
		step1 + "\n" +
		"2. Generate a one-time pairing code.\n" +
		"3. Send <code>/pair &lt;code&gt;</code> here.\n" +
		"4. Return to k9w, check your Telegram name and ID, and confirm."
}

func formatPrivateHelp(username string, clusters []string, unlocked bool, minsLeft int) string {
	var b strings.Builder
	b.WriteString("🤖 <b>k9w private chat</b>\n")
	b.WriteString("👤 Account: <code>" + escape(username) + "</code>\n")
	if unlocked {
		fmt.Fprintf(&b, "🔓 Unlocked · %d min left\n\n", max(minsLeft, 1))
	} else {
		b.WriteString("🔒 Locked · send your 6-digit authenticator code (30 min window).\n\n")
	}
	cluster := ""
	if n := len(clusters); n > 1 {
		cluster = clusters[n-1] + " "
	}
	b.WriteString("💬 <b>Ask a question</b>\n" +
		"<code>" + escape(cluster) + "why does pod api-1 keep restarting?</code>\n\n" +
		"🛠 <b>Change something</b>\n" +
		"<code>" + escape(cluster) + "scale deployment api to 3 replicas</code>\n" +
		"You get the diff; approve it in k9w.\n\n" +
		"🔑 <b>See a Secret</b>\n" +
		"<code>/secret " + escape(cluster) + "my-namespace/my-secret</code>\n\n" +
		"⌨️ <b>Commands</b>\n" +
		"/new  start a new conversation\n" +
		"/lock  lock this chat now\n" +
		"/unpair  remove the pairing\n" +
		"/help  show this message")
	if len(clusters) > 0 {
		b.WriteString("\n\n<i>Cluster: " + escape(strings.Join(clusters, ", ")) + "</i>")
	}
	return b.String()
}
