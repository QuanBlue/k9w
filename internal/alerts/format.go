package alerts

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Telegram's HTML parse mode: only <, > and & need escaping, which is why it is
// used instead of MarkdownV2. The model answers in light Markdown (fenced code,
// `code`, **bold**); that is turned into the tags Telegram knows.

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
)

const (
	preOpen  = "<pre>"
	preClose = "</pre>"
)

var (
	boldRE = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	codeRE = regexp.MustCompile("`([^`\n]+)`")
	tagRE  = regexp.MustCompile(`</?(b|i|code|pre)>`)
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

type mdLine struct {
	text string
	code bool
}

// lines splits Markdown into prose and code lines, cutting long code blocks.
func lines(md string) []mdLine {
	var out []mdLine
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
			out = append(out, mdLine{l, true})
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
		out = append(out, mdLine{l, false})
	}
	flush()
	return out
}

func inline(s string) string {
	s = escape(s)
	// Code spans first, so that ** inside one stays as written.
	var spans []string
	s = codeRE.ReplaceAllStringFunc(s, func(m string) string {
		spans = append(spans, "<code>"+m[1:len(m)-1]+"</code>")
		return fmt.Sprintf("\x00%d\x00", len(spans)-1)
	})
	s = boldRE.ReplaceAllString(s, "<b>$1</b>")
	for i, sp := range spans {
		s = strings.Replace(s, fmt.Sprintf("\x00%d\x00", i), sp, 1)
	}
	return s
}

// Render turns an answer into the HTML messages to send, each within
// Telegram's limit. A code block that crosses a boundary is closed and opened
// again. More than maxChunks messages are cut, and the text says so.
func Render(md string) []string {
	md = strings.ReplaceAll(strings.TrimSpace(md), "\x00", "")
	if md == "" {
		return nil
	}
	const room = maxMessage - 64 // for the closing tag and the cut note
	var chunks []string
	var b strings.Builder
	size, inPre := 0, false
	write := func(s string) { b.WriteString(s); size += units(s) }
	flush := func() {
		if inPre {
			write(preClose)
			inPre = false
		}
		if s := strings.TrimSpace(b.String()); s != "" {
			chunks = append(chunks, s)
		}
		b.Reset()
		size = 0
	}
	for _, l := range lines(md) {
		// One line longer than a message is split into pieces first; an escaped
		// rune is at most 6 units ("&#34;" and the like).
		for _, piece := range splitLong(l.text, room/6) {
			var r string
			if l.code {
				r = escape(piece)
			} else {
				r = inline(piece)
			}
			extra := units(r) + 1
			if l.code && !inPre {
				extra += len(preOpen)
			}
			if size+extra > room {
				flush()
			}
			switch {
			case l.code && !inPre:
				if size > 0 {
					write("\n")
				}
				write(preOpen)
				inPre = true
			case l.code:
				write("\n")
			case inPre:
				write(preClose)
				inPre = false
				write("\n")
			case size > 0:
				write("\n")
			}
			write(r)
		}
	}
	flush()
	if len(chunks) > maxChunks {
		chunks = chunks[:maxChunks]
		chunks[maxChunks-1] = clipChunk(chunks[maxChunks-1]) + "\n<i>… the answer was cut. Open k9w for the rest.</i>"
	}
	return chunks
}

// clipChunk makes room for the cut note by dropping the last lines, keeping
// the tags balanced.
func clipChunk(s string) string {
	for units(s) > maxMessage-128 {
		i := strings.LastIndexByte(s, '\n')
		if i < 0 {
			return ""
		}
		s = s[:i]
	}
	if strings.Count(s, preOpen) > strings.Count(s, preClose) {
		s += preClose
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
