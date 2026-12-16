package alerts

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRenderRichMarkdown(t *testing.T) {
	in := strings.Join([]string{
		"Both pods are failing because container `main` exits with code 1.",
		"- `k9w-e2e/crashy`: **1552** restarts, last exit *Error*",
		"  - sub-item with ~~old~~ note",
		"\t* tabbed sub-item",
		"+ plus item",
		"• existing bullet",
		"## Likely cause ##",
		"The startup script fails to connect to `postgres:5432`.",
		"### **Pod `crashy` & <logs>**",
		"Steps:",
		"- Check `postgres` Service",
		"- Inspect logs in k9w",
		"Closing summary after bullets.",
		"---",
		"> **Note:** changes must be made in k9w.",
		"> Keep *credentials* out of chat.",
		"---",
	}, "\n")

	got := Render(in)
	if len(got) != 1 {
		t.Fatalf("expected 1 chunk, got %d: %q", len(got), got)
	}
	want := strings.Join([]string{
		"Both pods are failing because container <code>main</code> exits with code 1.",
		"",
		"• <code>k9w-e2e/crashy</code>: <b>1552</b> restarts, last exit <i>Error</i>",
		"  • sub-item with <s>old</s> note",
		"  • tabbed sub-item",
		"• plus item",
		"• existing bullet",
		"",
		"<b>Likely cause</b>",
		"The startup script fails to connect to <code>postgres:5432</code>.",
		"",
		"<b>Pod </b><code>crashy</code><b> &amp; &lt;logs&gt;</b>",
		"Steps:",
		"• Check <code>postgres</code> Service",
		"• Inspect logs in k9w",
		"",
		"Closing summary after bullets.",
		divider,
		"<blockquote><b>Note:</b> changes must be made in k9w.",
		"Keep <i>credentials</i> out of chat.</blockquote>",
	}, "\n")
	if got[0] != want {
		t.Fatalf("Render mismatch:\n--- got ---\n%s\n--- want ---\n%s", got[0], want)
	}
}

func TestRenderDividers(t *testing.T) {
	// No blank lines around a rule; none at the start, at the end or twice.
	got := Render("---\n\nThe answer.\n\n---\n***\n\n## 📋 MariaDB\n- **Host:** `10.0.0.7`\n\n---\n")
	want := "The answer.\n" + divider + "\n<b>📋 MariaDB</b>\n• <b>Host:</b> <code>10.0.0.7</code>"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A rule at the edge of a message is dropped, on either side.
	for n := 3700; n < 3900; n++ {
		for _, c := range Render(strings.Repeat("x", 500) + strings.Repeat("\n"+strings.Repeat("y", 99), (n-500)/100) + "\n" + strings.Repeat("w", n%100+1) + "\n---\nnext " + strings.Repeat("z", 300)) {
			if strings.HasPrefix(c, divider) || strings.HasSuffix(c, divider) {
				t.Fatalf("n=%d: a rule at the edge: %q", n, c)
			}
		}
	}
}

func TestAlertPaths(t *testing.T) {
	item := func(ns, name string) alertItem { return alertItem{target: ns + "/" + name, ns: ns, name: name} }
	long := make([]alertItem, 20)
	for i := range long {
		long[i] = item("a", strings.Repeat("p", 60))
	}
	for _, tc := range []struct {
		kind  string
		items []alertItem
		want  string
	}{
		{KindCrashLoop, []alertItem{item("a", "one")}, "ns/a/pods/one/describe"},
		{KindNodeNotReady, []alertItem{item("", "n1.lan")}, "ns/_/nodes/n1.lan/describe"},
		{KindNodeNotReady, []alertItem{item("", "n1"), item("", "n2")}, "ns/_/nodes?filter=n1%7Cn2"},
		{KindPVCUsage, []alertItem{item("a", "d")}, "ns/a/persistentvolumeclaims/d/describe"},
		{KindCertExpiry, []alertItem{item("a", "tls")}, "ns/a/secrets/tls/describe"},
		{KindWorkloadUnavailable, []alertItem{{ns: "a", name: "app", resource: "deployments"}}, "ns/a/deployments/app/describe"},
		{KindRolloutStuck, []alertItem{{ns: "a", name: "app"}}, "ns/a/deployments/app/describe"},
		{KindServiceNoEndpoints, []alertItem{{ns: "a", name: "app"}}, "ns/a/services/app/describe"},
		{KindDiskFillForecast, []alertItem{{ns: "a", name: "data"}}, "ns/a/persistentvolumeclaims/data/describe"},
		{KindDiskFillForecast, []alertItem{{name: "worker-1"}}, "ns/_/nodes/worker-1/describe"},
		{KindWorkloadUnavailable, []alertItem{{ns: "a", name: "app", resource: "deployments"}, {ns: "a", name: "app", resource: "statefulsets"}}, ""},
		{KindOOM, []alertItem{item("a", "one"), item("b", "two")}, "ns/_all/pods?filter=one%7Ctwo"},
		{KindPodFailed, long, "ns/a/pods"},
		{KindSecurity, []alertItem{item("", "credential guessing")}, ""},
		{KindCrashLoop, nil, ""},
		{KindCrashLoop, []alertItem{item("a", "")}, ""},
	} {
		if got := alertPath(tc.kind, tc.items); got != tc.want {
			t.Errorf("%s %d items: %q, want %q", tc.kind, len(tc.items), got, tc.want)
		}
	}
	// Links never push objects out of a message, and plain drops them.
	m := message{kind: KindCrashLoop, state: "firing", items: []alertItem{item("a", "one"), item("b", "two")}, base: "https://k9w.example.com/c/prod/"}
	h := m.html()
	if !strings.Contains(h, `• <a href="https://k9w.example.com/c/prod/ns/b/pods/two/describe"><b>b/two</b></a>`) || strings.Contains(plain(h), "href") {
		t.Fatalf("links: %s", h)
	}
	m.items = nil
	for range 20 {
		m.items = append(m.items, item("a", strings.Repeat("p", 120)))
	}
	if h := m.html(); strings.Contains(h, "<a ") || strings.Contains(h, "more</i>") || units(h) > maxMessage {
		t.Fatalf("links of a long alert: %s", h)
	}
}

func TestRenderInlineItalicAndHeadingEdges(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"*one* *two*", "<i>one</i> <i>two</i>"},
		{"(*note*).", "(<i>note</i>)."},
		{"2 * 3 * 4", "2 * 3 * 4"},
		{"foo*bar*baz", "foo*bar*baz"},
		{"**unclosed*", "**unclosed*"},
		{"*unclosed", "*unclosed"},
		{"*a ** b*", "<i>a ** b</i>"},
		{"*a **bold** c*", "*a <b>bold</b> c*"},
		{"**bold ~~cross** strike~~", "<b>bold ~~cross</b> strike~~"},
		{"**bold ~~in~~**", "<b>bold <s>in</s></b>"},
		{"`keep *raw* **here** ~~and~~ <b>`", "<code>keep *raw* **here** ~~and~~ &lt;b&gt;</code>"},
		{"## `only-code`", "<code>only-code</code>"},
		{"# C#", "<b>C#</b>"},
		{"---", ""},
	}
	for _, tc := range cases {
		got := Render(tc.in)
		if tc.want == "" {
			if len(got) != 0 {
				t.Errorf("Render(%q) = %q, want nil", tc.in, got)
			}
			continue
		}
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("Render(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRenderChunkingQuotesBulletsAndAppendTail(t *testing.T) {
	// Long blockquote crosses chunk boundaries with balanced tags and <= maxMessage units.
	longQuote := strings.Repeat("> "+strings.Repeat("q", 200)+"\n", 30)
	chunks := Render(longQuote)
	if len(chunks) < 2 {
		t.Fatalf("expected >=2 quote chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if units(c) > maxMessage || strings.Count(c, quoteOpen) != strings.Count(c, quoteClose) {
			t.Fatalf("quote chunk %d: units=%d open=%d close=%d", i, units(c), strings.Count(c, quoteOpen), strings.Count(c, quoteClose))
		}
	}

	// Overlong single bullet line splits across pieces without repeating bullet prefix.
	longBullet := "- " + strings.Repeat("word ", 400)
	bChunks := Render(longBullet)
	if len(bChunks) == 0 || !strings.HasPrefix(bChunks[0], "• ") || strings.Count(strings.Join(bChunks, "\n"), "• ") != 1 {
		t.Fatalf("long bullet split: %d chunks", len(bChunks))
	}
	for _, c := range bChunks {
		if units(c) > maxMessage {
			t.Fatalf("bullet chunk exceeded maxMessage: %d", units(c))
		}
	}

	// Blank line right after code block closes <pre> before spacing, and blank line at chunk boundary is dropped.
	codeAndText := "```\ncode\n```\n\nNext paragraph."
	ct := Render(codeAndText)
	if len(ct) != 1 || ct[0] != "<pre>code</pre>\n\nNext paragraph." {
		t.Fatalf("code + blank + text: %q", ct)
	}

	// Consecutive blank lines collapse to one.
	if got := Render("a\n\n\n\nb"); len(got) != 1 || got[0] != "a\n\nb" {
		t.Fatalf("collapse blanks: %q", got)
	}

	// appendTail: empty tail, fits directly, trims multi-line chunk, trims single overlong line.
	if got := appendTail("hi", ""); got != "hi" {
		t.Fatalf("empty tail: %q", got)
	}
	if got := appendTail("hi", "\n\n<i>foot</i>"); got != "hi\n\n<i>foot</i>" {
		t.Fatalf("fits tail: %q", got)
	}
	bigMulti := strings.Repeat("line\n", 900) + "end"
	withTail := appendTail(bigMulti, "\n\n<i>footer</i>")
	if units(withTail) > maxMessage || !strings.HasSuffix(withTail, "\n\n<i>footer</i>") {
		t.Fatalf("trimmed multi-line tail: units=%d", units(withTail))
	}
	bigOne := strings.Repeat("x", maxMessage)
	if got := appendTail(bigOne, "\n\n<i>footer</i>"); got != "<i>footer</i>" {
		t.Fatalf("single overlong line tail: %q", got)
	}
}

func TestPlainStripsAllFormattedTags(t *testing.T) {
	in := "<blockquote expandable>• <b>a &lt; b</b>\n  <i>c &amp; d</i> <s>old</s> <code>1</code></blockquote>\n<pre>x &gt; y</pre>"
	want := "• a < b\n  c & d old 1\nx > y"
	if got := plain(in); got != want {
		t.Fatalf("plain:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestAlertHTMLKindsStatesExpandableAndLimits(t *testing.T) {

	// Severity emojis across kinds and states.
	if severityEmoji(KindCrashLoop, "firing") != "🔴" ||
		severityEmoji(KindPVCUsage, "firing") != "🟡" ||
		severityEmoji(KindCertExpiry, "firing") != "🟡" ||
		severityEmoji(KindSecurity, "firing") != "🚨" ||
		severityEmoji(KindCrashLoop, "repeat") != "🟠" ||
		severityEmoji(KindCrashLoop, "resolved") != "✅" {
		t.Fatal("unexpected severity emoji mapping")
	}

	// Detailed firing crashloop with 2 items and distinct DisplayName.
	m := message{
		cluster:     "prod",
		displayName: "Production",
		kind:        KindCrashLoop,
		state:       "firing",
		items: []alertItem{
			{target: "k9w-e2e/crashy", detail: "container main restarts in a loop (1552 restarts)"},
			{target: "w9s-e2e/crashy", detail: "container main restarts in a loop (2710 restarts)"},
		},
	}
	got := m.html()
	want := strings.Join([]string{
		"🔴 <b>[prod] Crash loop</b> · <code>2</code>",
		"",
		"• <b>k9w-e2e/crashy</b>",
		"  <i>container main restarts in a loop</i> (<code>1552 restarts</code>)",
		"• <b>w9s-e2e/crashy</b>",
		"  <i>container main restarts in a loop</i> (<code>2710 restarts</code>)",
		"",
		"<i>Production (prod)</i>",
	}, "\n")
	if got != want {
		t.Fatalf("crashloop html:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	// Plain text of the first line keeps alertCluster() working for shared-group reply routing.
	if cid := alertCluster(plain(got)); cid != "prod" {
		t.Fatalf("alertCluster(plain(alert)) = %q, want prod", cid)
	}

	// PVC warning with percentage counts highlighted.
	pvc := message{
		cluster: "default",
		kind:    KindPVCUsage,
		state:   "firing",
		items:   []alertItem{{target: "data/pg-0", detail: "95% used (alert at 90%)"}},
	}
	if h := pvc.html(); !strings.Contains(h, "🟡 <b>[default] Volume almost full</b>") || !strings.Contains(h, "<code>95%</code> <i>used (alert at</i> <code>90%</code>)") {
		t.Fatalf("pvc html: %s", h)
	}

	// Security alert with count=N highlighted and untrusted characters escaped.
	sec := message{
		cluster: "default",
		kind:    KindSecurity,
		state:   "firing",
		items:   []alertItem{{target: "credential guessing <eve>", detail: "signal=credential_guessing count=9 window=5m & <b>x</b>"}},
	}
	secHTML := sec.html()
	if !strings.Contains(secHTML, "🚨 <b>[default] Suspected attack</b>") ||
		!strings.Contains(secHTML, "• <b>credential guessing &lt;eve&gt;</b>") ||
		!strings.Contains(secHTML, "<i>signal=credential_guessing</i> <code>count=9</code> <i>window=5m &amp; &lt;b&gt;x&lt;/b&gt;</i>") {
		t.Fatalf("security html: %s", secHTML)
	}

	// Long list (> expandAlertItems) uses <blockquote expandable> and enforces maxMessage budget.
	var bigItems []alertItem
	for i := range 15 {
		bigItems = append(bigItems, alertItem{
			target: fmt.Sprintf("ns/pod-%02d", i),
			detail: strings.Repeat("reason <&> ", 30),
		})
	}
	big := message{cluster: "default", displayName: "in-cluster", publicURL: "https://k9w-prod-eu-west-1.internal.example.com:8443/k9w/", kind: KindPodFailed, state: "firing", items: bigItems}
	bigHTML := big.html()
	if !strings.Contains(bigHTML, expandQuoteOpen) || !strings.Contains(bigHTML, quoteClose) || !strings.Contains(bigHTML, "… and ") ||
		!strings.Contains(bigHTML, `<i>in-cluster (default) · <a href="https://k9w-prod-eu-west-1.internal.example.com:8443/k9w/">k9w-prod-eu-west-1.internal.example.com:8443/k9w</a></i>`) {
		t.Fatalf("big expandable alert: %s", bigHTML)
	}
	if units(bigHTML) > maxMessage {
		t.Fatalf("big alert exceeded maxMessage: %d", units(bigHTML))
	}
	bigMM := HTMLToMarkdown(bigHTML)
	if utf8.RuneCountInString(bigMM) > maxMessage ||
		!strings.HasSuffix(bigMM, "\n\n*in-cluster (default) · [k9w-prod-eu-west-1.internal.example.com:8443/k9w](https://k9w-prod-eu-west-1.internal.example.com:8443/k9w/)*") {
		t.Fatalf("big Mattermost-compatible alert exceeded limit or lost footer (%d runes):\n%s", utf8.RuneCountInString(bigMM), bigMM)
	}

	// Empty cluster and zero time produce no footer; empty/whitespace detail produces no detail line;
	// embedded newlines in target/detail are collapsed so untrusted fields cannot spoof extra lines.
	minimal := message{kind: KindNodeNotReady, state: "firing", items: []alertItem{{target: "node-1\nfake", detail: "   "}}}
	if h := minimal.html(); h != "🔴 <b>Node not ready</b>\n\n• <b>node-1 fake</b>" {
		t.Fatalf("minimal alert: %q", h)
	}
	if f := formatFooter("", "", ""); f != "" {
		t.Fatalf("empty footer: %q", f)
	}
}

func TestFooterLink(t *testing.T) {
	for _, tc := range []struct {
		raw, label, href string
	}{
		{"", "", ""},
		{"   ", "", ""},
		{"ftp://k9w.example.com", "", ""},
		{"://bad", "", ""},
		{"https:///k9w", "", ""},
		{"https://k9w.example.com:99999", "", ""},
		{"https://user:pass@k9w.example.com/", "", ""},
		{"https://k9w.example.com/%xx", "", ""},
		{"https://k9w.example.com", "k9w.example.com", "https://k9w.example.com/"},
		{"https://k9w.example.com/k9w", "k9w.example.com/k9w", "https://k9w.example.com/k9w/"},
		{"  https://k9w.example.com/k9w/  ", "k9w.example.com/k9w", "https://k9w.example.com/k9w/"},
		{"https://K9W.Example.COM:443/a/b/", "k9w.example.com/a/b", "https://k9w.example.com/a/b/"},
		{"http://k9w.example.com:80/", "k9w.example.com", "http://k9w.example.com/"},
		{"https://k9w.example.com:8443/k9w/", "k9w.example.com:8443/k9w", "https://k9w.example.com:8443/k9w/"},
		{"http://localhost:8080", "localhost:8080", "http://localhost:8080/"},
		{"http://10.0.0.5:8080/", "10.0.0.5:8080", "http://10.0.0.5:8080/"},
		{"https://[2001:db8::1]:8443/k9w/", "[2001:db8::1]:8443/k9w", "https://[2001:db8::1]:8443/k9w/"},
		{"https://[2001:db8::1]/", "[2001:db8::1]", "https://[2001:db8::1]/"},
		{"https://example.com/a%2Fb/x y", "example.com/a%2Fb/x%20y", "https://example.com/a%2Fb/x%20y/"},
		{"https://example.com/a&b/", "example.com/a&amp;b", "https://example.com/a&amp;b/"},
	} {
		want := ""
		if tc.href != "" {
			want = `<a href="` + tc.href + `">` + tc.label + "</a>"
		}
		if got := footerLink(tc.raw); got != want {
			t.Errorf("footerLink(%q) = %q, want %q", tc.raw, got, want)
		}
	}
	raw := "https://example.com/" + strings.Repeat("a", 127) + "/"
	if got := footerLink(raw); got != `<a href="`+raw+`">example.com/`+strings.Repeat("a", 116)+"…</a>" {
		t.Errorf("clipped footer link: %s", got)
	}
}

func TestOversizedAlertLinks(t *testing.T) {
	m := message{
		cluster: "prod", kind: KindCrashLoop,
		items: []alertItem{{target: "app/one", name: "one"}, {target: "app/two", name: "two"}},
	}
	for _, size := range []int{maxMessage / 2, maxMessage} {
		m.publicURL = "https://example.com/" + strings.Repeat("a", size) + "/"
		m.base = m.publicURL + "c/prod/"
		alert := m.html()
		if !strings.Contains(alert, "app/one") || strings.Contains(alert, "/c/prod/") {
			t.Fatalf("expected the first alert item without oversized object links: %s", alert)
		}
		for _, h := range []string{alert, formatTestMessage(m.cluster, "", m.publicURL)} {
			if units(h) > maxMessage || !strings.Contains(h, "<i>prod") {
				t.Fatalf("message lost cluster label or exceeded limit: %d units", units(h))
			}
			if size == maxMessage && strings.Contains(h, "<a ") ||
				size < maxMessage && !strings.Contains(h, `href="`+m.publicURL+`"`) {
				t.Fatalf("expected either a complete link or none if it could not fit: %s", h)
			}
		}
	}
}

func TestAppLinksKeepBasePath(t *testing.T) {
	const base = "https://monitoring.example.com/k9w"
	for _, raw := range []string{base, base + "/"} {
		s := &Service{o: Options{PublicURL: raw}}
		profile, buttonOK := s.appPageURL(pathProfileTelegram)
		if !buttonOK {
			t.Fatal("expected Telegram button for public hostname")
		}
		for _, tc := range []struct{ name, got, want string }{
			{"baseURL", s.baseURL(), base},
			{"link", s.link(), raw},
			{"default", s.linkFor(primaryID), raw},
			{"remote", s.linkFor("prod"), base + "/c/prod/"},
			{"secret", s.secretURL("token"), base + "/#tgsecret=token"},
			{"profile", profile, base + "/ns/_/k9w-profile/telegram"},
			{"proposal", s.proposalURL("prod", "conv"), base + "/c/prod/#ai=conv"},
		} {
			if tc.got != tc.want {
				t.Errorf("%s for %q = %q, want %q", tc.name, raw, tc.got, tc.want)
			}
		}
	}
}

func TestBotAndTestMessageFormatters(t *testing.T) {

	testMsg := formatTestMessage("prod", "Prod <EU>", "")
	if !strings.Contains(testMsg, "🔔 <b>[prod] k9w test message</b>") ||
		!strings.Contains(testMsg, "<code>prod</code>") ||
		!strings.Contains(testMsg, "<i>Prod &lt;EU&gt; (prod)</i>") {
		t.Fatalf("test message: %s", testMsg)
	}
	if testWithHost := formatTestMessage("default", "in-cluster", "https://k9w.example.com/k9w"); !strings.Contains(testWithHost, `<i>in-cluster (default) · <a href="https://k9w.example.com/k9w/">k9w.example.com/k9w</a></i>`) ||
		!strings.Contains(HTMLToMarkdown(testWithHost), "*in-cluster (default) · [k9w.example.com/k9w](https://k9w.example.com/k9w/)*") {
		t.Fatalf("test message with host: %s", testWithHost)
	}
	if cid := alertCluster(plain(testMsg)); cid != "prod" {
		t.Fatalf("alertCluster(testMsg) = %q", cid)
	}

	linked := formatLinked("prod", "Production", botSelf{id: 42, name: "k9w_test_bot", canReadAllGroupMessages: false})
	if !strings.Contains(linked, "✅ <b>Group linked to k9w</b>") ||
		!strings.Contains(linked, "Cluster: <code>prod</code>") ||
		!strings.Contains(linked, "/ask@k9w_test_bot") ||
		!strings.Contains(linked, "group admin") ||
		!strings.Contains(linked, "/new") ||
		!strings.Contains(linked, "<i>Read-only · Production (prod)</i>") {
		t.Fatalf("linked message: %s", linked)
	}

	helpSingle := formatHelp([]string{"default"}, botSelf{id: 42, name: "k9w_test_bot", canReadAllGroupMessages: false})
	if !strings.Contains(helpSingle, "<i>Read-only in this group · default</i>") || !strings.Contains(helpSingle, "/new") || strings.Contains(helpSingle, "cluster first") {
		t.Fatalf("single help: %s", helpSingle)
	}
	if !strings.Contains(helpSingle, "<code>/ask@k9w_test_bot why does") || !strings.Contains(helpSingle, "<code>/ask@k9w_test_bot …</code>") || !strings.Contains(helpSingle, "group admin") || !strings.Contains(helpSingle, "with no space") || !strings.Contains(helpSingle, "\n\n⌨️ <b>Commands</b>\n/new  ") {
		t.Fatalf("help layout: %s", helpSingle)
	}
	helpNoPrivacy := formatHelp([]string{"default"}, botSelf{id: 42, name: "k9w_test_bot", canReadAllGroupMessages: true})
	if !strings.Contains(helpNoPrivacy, "<code>/ask@k9w_test_bot why does") || strings.Contains(helpNoPrivacy, "group admin") {
		t.Fatalf("no-privacy help: %s", helpNoPrivacy)
	}
	helpNoBotName := formatHelp([]string{"default"}, botSelf{})
	if !strings.Contains(helpNoBotName, "<code>/ask why does") || strings.Contains(helpNoBotName, "group admin") {
		t.Fatalf("no-botname help: %s", helpNoBotName)
	}
	helpMulti := formatHelp([]string{"default", "prod"}, botSelf{id: 42, name: "k9w_test_bot", canReadAllGroupMessages: true})
	if !strings.Contains(helpMulti, "Name the cluster first: default, prod.") || !strings.Contains(helpMulti, "<code>/ask@k9w_test_bot prod why does") || !strings.Contains(helpMulti, "<i>Read-only in this group · clusters: default, prod</i>") {
		t.Fatalf("multi help: %s", helpMulti)
	}

	rl := formatRateLimited("limit <5>/min")
	if rl != "⏳ <b>Rate limit reached</b>\nlimit &lt;5&gt;/min" {
		t.Fatalf("rate limit: %q", rl)
	}
}

func TestRenderScannableMarkdownAndBrokenBackticks(t *testing.T) {
	// Bold conclusion, bold labels, copyable /secret commands, bullet & numbered lists.
	in := strings.Join([]string{
		"**Pod đang crash-loop vì row Quartz cũ trong DB.**",
		"",
		"Pod `dms4/dms-service-7dfdd54b98-m8vhf` dùng các Secret sau:",
		"- **Env (envFrom):** `/secret dms4/dms-secret`",
		"- **Volume:** `/secret dms4/mobile-integration-secret`",
		"- **imagePullSecrets:** `/secret dms4/dms-registry`",
		"",
		"## 🛠 Các bước xử lý",
		"1. Kiểm tra `mobile-integration-secret`",
		"  1. Xác nhận file `service-account.json`",
		"2. Khởi động lại pod",
		"",
		"**Lưu ý:** giữ nguyên các thuật ngữ Kubernetes.",
	}, "\n")
	got := Render(in)
	if len(got) != 1 {
		t.Fatalf("expected 1 chunk, got %d", len(got))
	}
	for _, want := range []string{
		"<b>Pod đang crash-loop vì row Quartz cũ trong DB.</b>",
		"• <b>Env (envFrom):</b> <code>/secret dms4/dms-secret</code>",
		"• <b>imagePullSecrets:</b> <code>/secret dms4/dms-registry</code>",
		"<b>🛠 Các bước xử lý</b>",
		"1. Kiểm tra <code>mobile-integration-secret</code>",
		"  1. Xác nhận file <code>service-account.json</code>",
		"2. Khởi động lại pod",
		"<b>Lưu ý:</b> giữ nguyên các thuật ngữ Kubernetes.",
	} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("missing %q in rendered:\n%s", want, got[0])
		}
	}

	// Unbalanced backticks, double-backtick code spans, and redaction inside code spans.
	edges := []struct {
		in, want string
	}{
		{"• imagePullSecrets: [REDACTED] dms4/dms-registry`", "• imagePullSecrets: [REDACTED] dms4/dms-registry"},
		{"Check `dms4/dms-pod", "Check dms4/dms-pod"},
		{"Use ``/secret dms4/app`` here", "Use <code>/secret dms4/app</code> here"},
		{"Password: `[REDACTED]` and `DB_PASSWORD=[REDACTED]`", "Password: <code>[REDACTED]</code> and <code>DB_PASSWORD=[REDACTED]</code>"},
		{"## Heading with `unclosed", "<b>Heading with unclosed</b>"},
	}
	for _, tc := range edges {
		res := Render(tc.in)
		if len(res) != 1 || res[0] != tc.want {
			t.Errorf("Render(%q) = %q, want %q", tc.in, res, tc.want)
		}
		if strings.Contains(res[0], "`") {
			t.Errorf("Render(%q) still contains raw backtick: %q", tc.in, res[0])
		}
	}

	// clipUnits handles <=0 budget, fitting text, and UTF-16 surrogate pairs.
	if clipUnits("abc", 0) != "" {
		t.Fatalf("clipUnits budget 0: %q", clipUnits("abc", 0))
	}
	if clipUnits("abc", 10) != "abc" {
		t.Fatalf("clipUnits fits: %q", clipUnits("abc", 10))
	}
	if got := clipUnits("😀😀😀", 5); units(got) > 5 || !strings.HasSuffix(got, "…") {
		t.Fatalf("clipUnits emoji: %q (units=%d)", got, units(got))
	}
}
