package alerts

import (
	"context"
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Delivery channels supported by k9w alerts.
const (
	ChannelTelegram   = "telegram"
	ChannelMattermost = "mattermost"
	ChannelBoth       = "both"
)

const (
	// mmMaxPostChars is Mattermost's post length limit in characters.
	mmMaxPostChars     = 16383
	mmDeliveryFailNote = "Could not deliver the answer. Check k9w logs or try again."
	// mmBlockedFailNote is shown when something in front of the server refused
	// the answer (a bare HTTP 403), which web firewalls do for Secret-like text.
	mmBlockedFailNote = "Could not deliver the answer: a proxy or web firewall in front of the chat server refused the message (HTTP 403). " +
		"This often happens when the answer contains Secret or credential-like text. Open it in k9w, or ask the chat server admin to allow the bot's posts."
)

// mmBlockedByProxy reports whether err is a bare HTTP 403 with no
// Mattermost error id, which means a proxy or firewall refused the request.
func mmBlockedByProxy(err error) bool {
	var me *mmError
	return errors.As(err, &me) && me.Status == http.StatusForbidden && me.ID == "" && !me.Suspended
}

// deliveryFailedNoteForErr is deliveryFailedNoteFor, naming a proxy block when err shows one.
func deliveryFailedNoteForErr(m messenger, err error) string {
	if m != nil && m.Kind() == ChannelMattermost && mmBlockedByProxy(err) {
		return mmBlockedFailNote
	}
	return deliveryFailedNoteFor(m)
}

// messenger abstracts outbound messaging across Telegram and Mattermost-compatible
// channels using string chat and message identifiers.
type messenger interface {
	Kind() string
	Send(ctx context.Context, chatID, body, replyTo string, buttons []button) (string, error)
	SendPlain(ctx context.Context, chatID, text, replyTo string, buttons []button) (string, error)
	Edit(ctx context.Context, chatID, msgID, body string, buttons []button) error
	EditRaw(ctx context.Context, chatID, msgID, text string, formatted bool) error
	Delete(ctx context.Context, chatID, msgID string) bool
	Typing(ctx context.Context, chatID, parentID string)
	RenderAnswer(md string) []string
	AppendTail(chunk, tailHTML string) string
	FromHTML(htmlStr string) string
	EditInterval() time.Duration
	TypingInterval() time.Duration
}

// tgMessenger adapts Telegram's *client to messenger with byte-identical output.
type tgMessenger struct {
	c            *client
	editInterval time.Duration
}

func (s *Service) tgMessenger(c *client) messenger {
	if c == nil {
		return nil
	}
	return &tgMessenger{c: c, editInterval: s.progressInterval()}
}

func parseTGID(s string) int64 {
	if s == "" {
		return 0
	}
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

func formatTGID(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func (t *tgMessenger) Kind() string { return ChannelTelegram }

func (t *tgMessenger) Send(ctx context.Context, chatID, body, replyTo string, buttons []button) (string, error) {
	id, err := t.c.send(ctx, parseTGID(chatID), body, parseTGID(replyTo), buttons)
	return formatTGID(id), err
}

func (t *tgMessenger) SendPlain(ctx context.Context, chatID, text, replyTo string, buttons []button) (string, error) {
	id, err := t.c.sendPlain(ctx, parseTGID(chatID), text, parseTGID(replyTo), buttons)
	return formatTGID(id), err
}

func (t *tgMessenger) Edit(ctx context.Context, chatID, msgID, body string, buttons []button) error {
	return t.c.edit(ctx, parseTGID(chatID), parseTGID(msgID), body, buttons)
}

func (t *tgMessenger) EditRaw(ctx context.Context, chatID, msgID, text string, formatted bool) error {
	return t.c.editRaw(ctx, parseTGID(chatID), parseTGID(msgID), text, formatted)
}

func (t *tgMessenger) Delete(ctx context.Context, chatID, msgID string) bool {
	return t.c.deleteMessage(ctx, parseTGID(chatID), parseTGID(msgID))
}

func (t *tgMessenger) Typing(ctx context.Context, chatID, _ string) {
	t.c.typing(ctx, parseTGID(chatID))
}

func (t *tgMessenger) RenderAnswer(md string) []string { return Render(md) }

func (t *tgMessenger) AppendTail(chunk, tailHTML string) string {
	return appendTail(chunk, tailHTML)
}

func (t *tgMessenger) FromHTML(htmlStr string) string { return htmlStr }

func (t *tgMessenger) EditInterval() time.Duration {
	if t.editInterval > 0 {
		return t.editInterval
	}
	return defaultProgressInterval
}

func (t *tgMessenger) TypingInterval() time.Duration { return 4 * time.Second }

type rateLimitError interface {
	error
	rateLimitRetryAfter() (time.Duration, bool)
}

// rateLimitRetryAfter reports whether err is a 429 rate-limit error from any
// channel and returns its RetryAfter duration.
func rateLimitRetryAfter(err error) (time.Duration, bool) {
	var ae *apiError
	if errors.As(err, &ae) && ae.Code == http.StatusTooManyRequests {
		return ae.RetryAfter, true
	}
	var rl rateLimitError
	if errors.As(err, &rl) {
		return rl.rateLimitRetryAfter()
	}
	return 0, false
}

// deliveryFailedNoteFor returns the channel-appropriate last-resort error text.
func deliveryFailedNoteFor(m messenger) string {
	if m != nil && m.Kind() == ChannelMattermost {
		return mmDeliveryFailNote
	}
	return deliveryFailedNote
}

// ---- Telegram-HTML subset -> Markdown converter ----

type htmlNode struct {
	tag      string // empty for text nodes
	text     string
	attrs    map[string]string
	children []*htmlNode
}

// HTMLToMarkdown converts the restricted Telegram HTML subset used by k9w's
// format functions (b, strong, i, em, u, s, del, code, pre + language class,
// a href, blockquote, br) into table-free Markdown, unescaping HTML entities
// and escaping Markdown metacharacters in text nodes. Unknown tags are stripped
// while keeping their text.
func HTMLToMarkdown(in string) string {
	if in == "" {
		return ""
	}
	root := parseHTMLSubset(in)
	var b strings.Builder
	renderHTMLChildren(&b, root.children, mdRenderState{})
	return b.String()
}

func parseHTMLSubset(s string) *htmlNode {
	root := &htmlNode{tag: "#root"}
	stack := []*htmlNode{root}
	appendText := func(txt string) {
		if txt == "" {
			return
		}
		top := stack[len(stack)-1]
		top.children = append(top.children, &htmlNode{text: txt})
	}

	n := len(s)
	i := 0
	for i < n {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			appendText(s[i:])
			break
		}
		if lt > 0 {
			appendText(s[i : i+lt])
			i += lt
		}
		// Comment: <!-- ... -->
		if strings.HasPrefix(s[i:], "<!--") {
			if end := strings.Index(s[i+4:], "-->"); end >= 0 {
				i += 4 + end + 3
				continue
			}
			appendText(s[i:])
			break
		}
		end, tag, closing, selfClose, attrs, ok := parseHTMLTag(s, i)
		if !ok {
			appendText("<")
			i++
			continue
		}
		i = end
		if closing {
			for j := len(stack) - 1; j >= 1; j-- {
				if stack[j].tag == tag {
					stack = stack[:j]
					break
				}
			}
			continue
		}
		node := &htmlNode{tag: tag, attrs: attrs}
		stack[len(stack)-1].children = append(stack[len(stack)-1].children, node)
		if !selfClose && tag != "br" && tag != "hr" && tag != "img" {
			stack = append(stack, node)
		}
	}
	return root
}

func isTagNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func parseHTMLTag(s string, start int) (end int, tag string, closing, selfClose bool, attrs map[string]string, ok bool) {
	n := len(s)
	i := start + 1
	if i >= n {
		return 0, "", false, false, nil, false
	}
	if s[i] == '/' {
		closing = true
		i++
	}
	nameStart := i
	for i < n && isTagNameByte(s[i]) {
		i++
	}
	if i == nameStart {
		return 0, "", false, false, nil, false
	}
	tag = strings.ToLower(s[nameStart:i])
	if i < n && !isHTMLSpace(s[i]) && s[i] != '>' && s[i] != '/' {
		return 0, "", false, false, nil, false
	}
	for i < n {
		for i < n && isHTMLSpace(s[i]) {
			i++
		}
		if i >= n {
			return 0, "", false, false, nil, false
		}
		if s[i] == '>' {
			return i + 1, tag, closing, selfClose, attrs, true
		}
		if s[i] == '/' && i+1 < n && s[i+1] == '>' {
			return i + 2, tag, closing, true, attrs, true
		}
		// Attribute name
		akStart := i
		for i < n && !isHTMLSpace(s[i]) && s[i] != '=' && s[i] != '>' && s[i] != '/' {
			i++
		}
		if i == akStart {
			return 0, "", false, false, nil, false
		}
		key := strings.ToLower(s[akStart:i])
		for i < n && isHTMLSpace(s[i]) {
			i++
		}
		val := ""
		if i < n && s[i] == '=' {
			i++
			for i < n && isHTMLSpace(s[i]) {
				i++
			}
			if i >= n {
				return 0, "", false, false, nil, false
			}
			if s[i] == '"' || s[i] == '\'' {
				q := s[i]
				i++
				vStart := i
				for i < n && s[i] != q {
					i++
				}
				if i >= n {
					return 0, "", false, false, nil, false
				}
				val = html.UnescapeString(s[vStart:i])
				i++
			} else {
				vStart := i
				for i < n && !isHTMLSpace(s[i]) && s[i] != '>' {
					i++
				}
				val = html.UnescapeString(s[vStart:i])
			}
		}
		if !closing {
			if attrs == nil {
				attrs = map[string]string{}
			}
			attrs[key] = val
		}
	}
	return 0, "", false, false, nil, false
}

type mdRenderState struct {
	inBold   bool
	inItalic bool
	inStrike bool
}

func renderHTMLChildren(b *strings.Builder, children []*htmlNode, st mdRenderState) {
	for _, ch := range children {
		renderHTMLNode(b, ch, st)
	}
}

func renderHTMLNode(b *strings.Builder, n *htmlNode, st mdRenderState) {
	if n.tag == "" {
		atLineStart := b.Len() == 0 || strings.HasSuffix(b.String(), "\n")
		b.WriteString(escapeMDText(html.UnescapeString(n.text), atLineStart))
		return
	}
	switch n.tag {
	case "br":
		b.WriteByte('\n')
	case "b", "strong":
		var inner strings.Builder
		renderHTMLChildren(&inner, n.children, mdRenderState{inBold: true, inItalic: st.inItalic, inStrike: st.inStrike})
		if st.inBold {
			b.WriteString(inner.String())
		} else {
			b.WriteString(wrapMDEmphasis(inner.String(), "**"))
		}
	case "i", "em":
		var inner strings.Builder
		renderHTMLChildren(&inner, n.children, mdRenderState{inBold: st.inBold, inItalic: true, inStrike: st.inStrike})
		if st.inItalic {
			b.WriteString(inner.String())
		} else {
			delim := "*"
			if st.inBold {
				delim = "_"
			}
			b.WriteString(wrapMDEmphasis(inner.String(), delim))
		}
	case "s", "del":
		var inner strings.Builder
		renderHTMLChildren(&inner, n.children, mdRenderState{inBold: st.inBold, inItalic: st.inItalic, inStrike: true})
		if st.inStrike {
			b.WriteString(inner.String())
		} else {
			b.WriteString(wrapMDEmphasis(inner.String(), "~~"))
		}
	case "u":
		// Markdown has no native underline; keep inner text without raw HTML.
		renderHTMLChildren(b, n.children, st)
	case "code":
		b.WriteString(formatMDInlineCode(rawNodeText(n)))
	case "pre":
		lang := extractCodeLang(n)
		raw := strings.TrimSuffix(rawNodeText(n), "\n")
		fence := strings.Repeat("`", max(3, maxBacktickRun(raw)+1))
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		b.WriteString(fence)
		b.WriteString(lang)
		b.WriteByte('\n')
		b.WriteString(raw)
		b.WriteByte('\n')
		b.WriteString(fence)
	case "a":
		var inner strings.Builder
		renderHTMLChildren(&inner, n.children, st)
		label := inner.String()
		href := strings.TrimSpace(n.attrs["href"])
		if href == "" {
			b.WriteString(label)
			return
		}
		if strings.TrimSpace(label) == "" {
			label = escapeMDText(href, false)
		}
		b.WriteByte('[')
		b.WriteString(label)
		b.WriteString("](")
		b.WriteString(escapeMDLinkURL(href))
		b.WriteByte(')')
	case "blockquote":
		var inner strings.Builder
		renderHTMLChildren(&inner, n.children, st)
		text := strings.Trim(inner.String(), "\n")
		if text == "" {
			return
		}
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		for i, line := range strings.Split(text, "\n") {
			if i > 0 {
				b.WriteByte('\n')
			}
			if line == "" {
				b.WriteByte('>')
			} else {
				b.WriteString("> ")
				b.WriteString(line)
			}
		}
	default:
		// Unknown tags are stripped while keeping their text.
		renderHTMLChildren(b, n.children, st)
	}
}

func rawNodeText(n *htmlNode) string {
	var b strings.Builder
	var walk func(*htmlNode)
	walk = func(cur *htmlNode) {
		if cur.tag == "" {
			b.WriteString(html.UnescapeString(cur.text))
			return
		}
		if cur.tag == "br" {
			b.WriteByte('\n')
			return
		}
		for _, ch := range cur.children {
			walk(ch)
		}
	}
	walk(n)
	return b.String()
}

func extractCodeLang(pre *htmlNode) string {
	if lang := langFromClass(pre.attrs["class"]); lang != "" {
		return lang
	}
	for _, ch := range pre.children {
		if ch.tag == "code" {
			if lang := langFromClass(ch.attrs["class"]); lang != "" {
				return lang
			}
		}
	}
	return ""
}

func langFromClass(cls string) string {
	for _, f := range strings.Fields(cls) {
		if rest, ok := strings.CutPrefix(f, "language-"); ok && rest != "" {
			var clean strings.Builder
			for i := 0; i < len(rest); i++ {
				c := rest[i]
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '+' {
					clean.WriteByte(c)
				}
			}
			return clean.String()
		}
	}
	return ""
}

func maxBacktickRun(s string) int {
	best, cur := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			cur++
			if cur > best {
				best = cur
			}
		} else {
			cur = 0
		}
	}
	return best
}

func formatMDInlineCode(raw string) string {
	if raw == "" {
		return ""
	}
	fence := strings.Repeat("`", maxBacktickRun(raw)+1)
	pad := strings.HasPrefix(raw, "`") || strings.HasSuffix(raw, "`") ||
		(strings.HasPrefix(raw, " ") && strings.HasSuffix(raw, " ") && strings.TrimSpace(raw) != "")
	if pad {
		return fence + " " + raw + " " + fence
	}
	return fence + raw + fence
}

func escapeMDText(s string, atLineStart bool) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	lineStart := atLineStart
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\n' {
			b.WriteByte('\n')
			lineStart = true
			continue
		}
		if lineStart && c == '#' {
			b.WriteByte('\\')
			b.WriteByte('#')
			lineStart = false
			continue
		}
		if c != ' ' && c != '\t' {
			lineStart = false
		}
		switch c {
		case '\\', '`', '*', '_', '[', ']', '~', '|', '<', '>':
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

func escapeMDLinkURL(u string) string {
	var b strings.Builder
	b.Grow(len(u) + 8)
	for i := 0; i < len(u); i++ {
		switch u[i] {
		case '(':
			b.WriteString("%28")
		case ')':
			b.WriteString("%29")
		case ' ':
			b.WriteString("%20")
		case '<':
			b.WriteString("%3C")
		case '>':
			b.WriteString("%3E")
		case '\\':
			b.WriteString("%5C")
		default:
			b.WriteByte(u[i])
		}
	}
	return b.String()
}

// wrapMDEmphasis wraps s in delim, keeping leading/trailing spaces outside so
// CommonMark emphasis renders reliably.
func wrapMDEmphasis(s, delim string) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	trimmedLeft := strings.TrimLeft(s, " \t\n")
	lead := s[:len(s)-len(trimmedLeft)]
	trimmed := strings.TrimRight(trimmedLeft, " \t\n")
	trail := trimmedLeft[len(trimmed):]
	return lead + delim + trimmed + delim + trail
}

// ---- Markdown chunking & button rendering for Mattermost-compatible posts ----

type mdFence struct {
	char byte
	n    int
	open string
}

// parseFenceLine detects a CommonMark fenced code opener/closer line.
func parseFenceLine(line string) (char byte, n int, info string, ok bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 {
		return 0, 0, "", false
	}
	c := trimmed[0]
	if c != '`' && c != '~' {
		return 0, 0, "", false
	}
	count := 0
	for count < len(trimmed) && trimmed[count] == c {
		count++
	}
	if count < 3 {
		return 0, 0, "", false
	}
	info = strings.TrimSpace(trimmed[count:])
	if c == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return c, count, info, true
}

// splitMMMarkdown splits Markdown into chunks of at most limit characters
// (runes), keeping Markdown tables intact and code fences balanced across
// chunk boundaries.
func splitMMMarkdown(md string, limit int) []string {
	md = strings.ReplaceAll(strings.TrimSpace(md), "\x00", "")
	if md == "" {
		return nil
	}
	if limit < 64 {
		limit = 64
	}
	md = strings.ReplaceAll(md, "\r\n", "\n")
	if utf8.RuneCountInString(md) <= limit {
		return []string{md}
	}

	var chunks []string
	var cur strings.Builder
	curLen := 0
	var open *mdFence

	closeStr := func(f *mdFence) string {
		if f == nil {
			return ""
		}
		return "\n" + strings.Repeat(string(f.char), f.n)
	}
	flush := func() {
		if curLen == 0 {
			return
		}
		s := cur.String()
		if open != nil {
			s += closeStr(open)
		}
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			chunks = append(chunks, trimmed)
		}
		cur.Reset()
		curLen = 0
		if open != nil {
			cur.WriteString(open.open)
			curLen = utf8.RuneCountInString(open.open)
		}
	}

	for _, line := range strings.Split(md, "\n") {
		var nextOpen *mdFence
		isCloseFence := false
		if fc, fn, info, ok := parseFenceLine(line); ok {
			if open == nil {
				nextOpen = &mdFence{char: fc, n: fn, open: line}
			} else if fc == open.char && fn >= open.n && info == "" {
				isCloseFence = true
			}
		}

		reserve := 0
		if open != nil && !isCloseFence {
			reserve = open.n + 1
		} else if nextOpen != nil {
			reserve = nextOpen.n + 1
		}
		pieceBudget := max(limit-reserve-2, 16)
		if open != nil {
			pieceBudget = max(limit-utf8.RuneCountInString(open.open)-reserve-2, 16)
		}

		pieces := splitLong(line, pieceBudget)
		for _, piece := range pieces {
			pLen := utf8.RuneCountInString(piece)
			add := pLen
			if curLen > 0 {
				add++ // leading '\n'
			}
			if curLen > 0 && curLen+add+reserve > limit {
				flush()
			}
			if curLen > 0 {
				cur.WriteByte('\n')
				curLen++
			}
			cur.WriteString(piece)
			curLen += pLen
		}
		if nextOpen != nil {
			open = nextOpen
		} else if isCloseFence {
			open = nil
		}
	}
	flush()
	return chunks
}

// appendMMTail appends Markdown tail to chunk while staying under mmMaxPostChars
// and keeping any open code fence balanced.
func appendMMTail(chunk, tail string) string {
	if tail == "" {
		return chunk
	}
	if utf8.RuneCountInString(chunk)+utf8.RuneCountInString(tail) <= mmMaxPostChars {
		return chunk + tail
	}
	budget := mmMaxPostChars - utf8.RuneCountInString(tail) - 16
	if budget <= 0 {
		return clipRunes(strings.TrimLeft(tail, "\n"), mmMaxPostChars)
	}
	clipped := clipMMChunk(chunk, budget)
	if clipped == "" {
		return clipRunes(strings.TrimLeft(tail, "\n"), mmMaxPostChars)
	}
	return clipped + tail
}

func clipMMChunk(s string, budget int) string {
	for utf8.RuneCountInString(s) > budget {
		i := strings.LastIndexByte(s, '\n')
		if i < 0 {
			return ""
		}
		s = s[:i]
	}
	s = strings.TrimRight(s, "\n")
	var open *mdFence
	for _, line := range strings.Split(s, "\n") {
		if fc, fn, info, ok := parseFenceLine(line); ok {
			if open == nil {
				open = &mdFence{char: fc, n: fn, open: line}
			} else if fc == open.char && fn >= open.n && info == "" {
				open = nil
			}
		}
	}
	if open != nil {
		s += "\n" + strings.Repeat(string(open.char), open.n)
	}
	return s
}

// appendMMButtons turns inline buttons into Markdown links (URL buttons) and
// reply-command hints (callback buttons) for Mattermost-compatible posts.
func appendMMButtons(body string, buttons []button) string {
	if len(buttons) == 0 {
		return body
	}
	seenURL := map[string]bool{}
	var links []string
	var hints []string
	for _, b := range buttons {
		switch {
		case b.URL != "":
			if strings.HasPrefix(b.URL, "https://t.me/") {
				continue
			}
			escaped := escapeMDLinkURL(b.URL)
			if seenURL[escaped] || strings.Contains(body, escaped) || strings.Contains(body, b.URL) {
				continue
			}
			seenURL[escaped] = true
			label := escapeMDText(b.Text, false)
			if label == "" {
				label = escaped
			}
			links = append(links, "["+label+"]("+escaped+")")
		case strings.HasPrefix(b.Data, "ask:"):
			id := strings.TrimPrefix(b.Data, "ask:")
			hints = append(hints, "Reply `ask` (or `ask "+id+"`) to analyse with AI")
		case strings.HasPrefix(b.Data, "mute:1h:"):
			hints = append(hints, "Reply `mute 1h` to mute")
		case strings.HasPrefix(b.Data, "new:"):
			hints = append(hints, "Reply `new` for a fresh conversation")
		case strings.HasPrefix(b.Data, "pnew:"):
			hints = append(hints, "Send `new` for a fresh conversation")
		}
	}
	parts := append(links, hints...)
	if len(parts) == 0 {
		return body
	}
	return appendMMTail(body, "\n\n"+strings.Join(parts, " · "))
}
