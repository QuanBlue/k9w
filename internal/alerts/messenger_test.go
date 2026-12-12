package alerts

import (
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestHTMLToMarkdown(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain", in: "hello world", want: "hello world"},
		{name: "entities and metachars", in: "a &lt; b &amp; c *d* _e_ ~f~ |g| [h] \\i `j`", want: "a \\< b & c \\*d\\* \\_e\\_ \\~f\\~ \\|g\\| \\[h\\] \\\\i \\`j\\`"},
		{name: "heading escape at line start", in: "# not heading\nok # still ok", want: "\\# not heading\nok # still ok"},
		{name: "bold and strong", in: "<b>bold</b> and <strong>strong</strong>", want: "**bold** and **strong**"},
		{name: "italic and em", in: "<i>ital</i> and <em>emph</em>", want: "*ital* and *emph*"},
		{name: "nested bold italic", in: "<b>bold <i>both</i> end</b>", want: "**bold _both_ end**"},
		{name: "nested duplicate tags", in: "<b><b>deep</b></b> <i><em>deep</em></i> <s><del>del</del></s>", want: "**deep** *deep* ~~del~~"},
		{name: "underline and strike", in: "<u>under</u> <s>old</s> <del>gone</del>", want: "under ~~old~~ ~~gone~~"},
		{name: "emphasis whitespace outside", in: "<b> padded </b><i>   </i>", want: " **padded**    "},
		{name: "br variants", in: "a<br>b<br/>c<br />d", want: "a\nb\nc\nd"},
		{name: "inline code simple", in: "run <code>kubectl get &lt;pod&gt;</code> now", want: "run `kubectl get <pod>` now"},
		{name: "inline code with backticks", in: "<code>use `x` here</code>", want: "``use `x` here``"},
		{name: "inline code wrapped in backticks", in: "<code>`x`</code>", want: "`` `x` ``"},
		{name: "inline code double backticks", in: "<code>a `` b</code>", want: "```a `` b```"},
		{name: "inline code space padded", in: "<code> a </code>", want: "`  a  `"},
		{name: "inline code empty", in: "<code></code>", want: ""},
		{name: "pre without language", in: "<pre>line 1\nline &lt;2&gt;</pre>", want: "```\nline 1\nline <2>\n```"},
		{name: "pre with code language class", in: `<pre><code class="language-diff">- old` + "\n+ new" + `</code></pre>`, want: "```diff\n- old\n+ new\n```"},
		{name: "pre with own language class", in: `<pre class="foo language-go">fmt.Println("hi")</pre>`, want: "```go\nfmt.Println(\"hi\")\n```"},
		{name: "pre containing triple backticks", in: "<pre>```inner```</pre>", want: "````\n```inner```\n````"},
		{name: "pre preceded by text", in: "Diff:<pre>a<br>b</pre>", want: "Diff:\n```\na\nb\n```"},
		{name: "link simple", in: `<a href="https://k9w.example.com/pods?a=1&amp;b=2">Open</a>`, want: "[Open](https://k9w.example.com/pods?a=1&b=2)"},
		{name: "link with parentheses and spaces", in: `<a href="https://example.com/wiki/Foo_(bar) &lt;1&gt;">Foo (bar)</a>`, want: "[Foo (bar)](https://example.com/wiki/Foo_%28bar%29%20%3C1%3E)"},
		{name: "link with backslash", in: `<a href="https://example.com/a\b">go</a>`, want: `[go](https://example.com/a%5Cb)`},
		{name: "link with bold child", in: `<a href="https://k9w.example.com/p"><b>ns/pod-1</b></a>`, want: "[**ns/pod-1**](https://k9w.example.com/p)"},
		{name: "link without href", in: "<a>label</a>", want: "label"},
		{name: "link empty label uses href", in: `<a href="https://example.com/a_b"></a>`, want: `[https://example.com/a\_b](https://example.com/a_b)`},
		{name: "blockquote expandable", in: "<blockquote expandable>• <b>a</b>\n\n• <b>b</b></blockquote>", want: "> • **a**\n>\n> • **b**"},
		{name: "blockquote after text", in: "Head:<blockquote expandable>body</blockquote>", want: "Head:\n> body"},
		{name: "blockquote empty", in: "<blockquote>\n</blockquote>", want: ""},
		{name: "unknown tags stripped", in: `<div><span data-x="1">hi</span> <custom/><b>there</b></div>`, want: "hi **there**"},
		{name: "comments and stray angle brackets", in: "a <!-- skip --> b < 5 and <unclosed attr=val", want: "a  b \\< 5 and \\<unclosed attr=val"},
		{name: "unclosed comment and bad attrs", in: `a <!-- rest`, want: "a \\<!-- rest"},
		{name: "single quoted and unquoted attrs", in: `<a href='https://example.com/x' title=hi>ok</a>`, want: "[ok](https://example.com/x)"},
		{name: "unmatched closing tag", in: "hello</b> world</nope>", want: "hello world"},
		{name: "malformed tag openers", in: "< </ <1! <a =\"x\"> <a href=\"unclosed <a href=", want: "\\< \\</ \\<1! \\<a =\"x\"\\> \\<a href=\"unclosed \\<a href="},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := HTMLToMarkdown(tc.in)
			if got != tc.want {
				t.Errorf("HTMLToMarkdown(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSplitMMMarkdownAndHelpers(t *testing.T) {
	if got := splitMMMarkdown("   ", 100); got != nil {
		t.Fatalf("empty split: %v", got)
	}
	// Short markdown with table is preserved verbatim.
	tbl := "| Pod | Status |\n|---|---|\n| api-1 | CrashLoopBackOff |"
	if got := splitMMMarkdown(tbl, mmMaxPostChars); len(got) != 1 || got[0] != tbl {
		t.Fatalf("table split: %v", got)
	}
	// Code fences stay balanced across chunk splits.
	var sb strings.Builder
	sb.WriteString("Intro\n```yaml\n")
	for i := range 20 {
		sb.WriteString("key: " + strings.Repeat("v", 20) + "\n")
		_ = i
	}
	sb.WriteString("```\nAfter\n")
	chunks := splitMMMarkdown(sb.String(), 120)
	if len(chunks) < 3 {
		t.Fatalf("expected >=3 chunks, got %d: %v", len(chunks), chunks)
	}
	for i, ch := range chunks {
		if utf8.RuneCountInString(ch) > 120 {
			t.Errorf("chunk %d too long (%d): %q", i, utf8.RuneCountInString(ch), ch)
		}
		if strings.Count(ch, "```")%2 != 0 {
			t.Errorf("chunk %d unbalanced code fence: %q", i, ch)
		}
	}
	// Very long single line splits safely even with small limit (<64 clamped to 64).
	longLine := strings.Repeat("x", 200)
	longChunks := splitMMMarkdown(longLine, 30)
	if len(longChunks) < 3 {
		t.Fatalf("long line chunks: %d", len(longChunks))
	}
	for _, ch := range longChunks {
		if utf8.RuneCountInString(ch) > 64 {
			t.Fatalf("clamped chunk too long: %d", utf8.RuneCountInString(ch))
		}
	}

	// parseFenceLine edge cases.
	if _, _, _, ok := parseFenceLine("    ```go"); ok {
		t.Error("4-space indented fence should not parse")
	}
	if _, _, _, ok := parseFenceLine("```a`b"); ok {
		t.Error("backtick in info string should not parse")
	}
	if ch, n, info, ok := parseFenceLine("~~~json"); !ok || ch != '~' || n != 3 || info != "json" {
		t.Fatalf("tilde fence: %c %d %q %v", ch, n, info, ok)
	}
	if _, _, _, ok := parseFenceLine("``x"); ok {
		t.Error("2-backtick line should not parse")
	}

	// appendMMTail within limit and over limit (with open fence rebalancing).
	if got := appendMMTail("hi", ""); got != "hi" {
		t.Fatalf("empty tail: %q", got)
	}
	big := "```go\n" + strings.Repeat("line\n", 4000) + "```"
	tailed := appendMMTail(big, "\n\n*footer*")
	if utf8.RuneCountInString(tailed) > mmMaxPostChars || !strings.HasSuffix(tailed, "*footer*") {
		t.Fatalf("tailed len=%d suffix=%q", utf8.RuneCountInString(tailed), tailed[max(0, len(tailed)-20):])
	}
	if strings.Count(tailed, "```")%2 != 0 {
		t.Fatalf("tailed unbalanced fence")
	}
	// Huge single line with no newline falls back to clipped tail.
	oneLine := strings.Repeat("a", mmMaxPostChars)
	if got := appendMMTail(oneLine, "\n\n*footer*"); got != "*footer*" {
		t.Fatalf("single-line clip: %q", got)
	}
	// Tail itself exceeding budget.
	if got := appendMMTail("hi", strings.Repeat("z", mmMaxPostChars+10)); utf8.RuneCountInString(got) > mmMaxPostChars+1 {
		t.Fatalf("huge tail not clipped: %d", utf8.RuneCountInString(got))
	}

	// appendMMButtons converts URL buttons to Markdown links and callbacks to reply hints.
	gotBtn := appendMMButtons("Alert body", []button{
		{Text: "Open in k9w", URL: "https://k9w.example.com/p(1)"},
		{Text: "Dup", URL: "https://k9w.example.com/p(1)"},
		{Text: "", URL: "https://k9w.example.com/x"},
		{Text: "TG", URL: "https://t.me/bot"},
		{Text: "Ask AI", Data: "ask:abc123"},
		{Text: "New", Data: "new:default"},
		{Text: "PNew", Data: "pnew:default"},
		{Text: "Other", Data: "other:1"},
	})
	for _, want := range []string{
		"[Open in k9w](https://k9w.example.com/p%281%29)",
		"[https://k9w.example.com/x](https://k9w.example.com/x)",
		"Reply `ask` (or `ask abc123`) to analyse with AI",
		"Reply `new` for a fresh conversation",
		"Send `new` for a fresh conversation",
	} {
		if !strings.Contains(gotBtn, want) {
			t.Errorf("appendMMButtons missing %q in %q", want, gotBtn)
		}
	}
	if strings.Contains(gotBtn, "t.me") || strings.Contains(gotBtn, "Dup") {
		t.Errorf("appendMMButtons kept t.me or dup: %q", gotBtn)
	}
	if got := appendMMButtons("body", []button{{Text: "TG", URL: "https://t.me/bot"}}); got != "body" {
		t.Errorf("only t.me button should leave body unchanged: %q", got)
	}
}

type fakeRateLimitErr struct{ d time.Duration }

func (e fakeRateLimitErr) Error() string                              { return "rl" }
func (e fakeRateLimitErr) rateLimitRetryAfter() (time.Duration, bool) { return e.d, true }

func TestMessengerHelpers(t *testing.T) {
	if m := (*Service).tgMessenger(nil, nil); m != nil {
		t.Fatalf("nil client messenger: %v", m)
	}
	tm := &tgMessenger{}
	if tm.EditInterval() != defaultProgressInterval || tm.Kind() != ChannelTelegram {
		t.Fatalf("tgMessenger defaults: %v %s", tm.EditInterval(), tm.Kind())
	}
	if parseTGID("") != 0 || formatTGID(0) != "" {
		t.Fatal("empty TG ID roundtrip")
	}
	if d, ok := rateLimitRetryAfter(&apiError{Code: http.StatusTooManyRequests, RetryAfter: 3 * time.Second}); !ok || d != 3*time.Second {
		t.Fatalf("apiError retry: %v %v", d, ok)
	}
	if d, ok := rateLimitRetryAfter(fakeRateLimitErr{d: 5 * time.Second}); !ok || d != 5*time.Second {
		t.Fatalf("rateLimitError retry: %v %v", d, ok)
	}
	if _, ok := rateLimitRetryAfter(ErrNotLinked); ok {
		t.Fatal("non-429 reported rate limited")
	}
	if deliveryFailedNoteFor(tm) != deliveryFailedNote {
		t.Fatal("deliveryFailedNoteFor telegram")
	}
}
