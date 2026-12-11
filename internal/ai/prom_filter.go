package ai

// PromQL label-matcher parsing and fail-closed AST-guided filter injection for
// shared metrics servers.
//
// When several Kubernetes clusters push metrics into one centralized Prometheus
// or VictoriaMetrics, each per-cluster source sets an external label filter
// such as cluster="prod". Every instant and range query (including template
// queries, right-sizing queries, and admin raw PromQL) passes through
// InjectPromFilter before leaving k9w.
//
// InjectPromFilter runs a complete recursive-descent PromQL parser (covering
// subqueries, offset, @, binary operations with vector matching, aggregations,
// functions such as label_replace, __name__ matchers, PromQL 3.0 quoted UTF-8
// metric and label names, comments, and strings containing braces). Anything
// that cannot be parsed with certainty is refused, and any user matcher that
// could override or widen a filtered label is refused.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxPromFilterBytes    = 512
	maxPromFilterMatchers = 16
	maxPromMatcherLabel   = 64
	maxPromMatcherValue   = 256
	maxPromExprBytes      = 8192
	maxPromDepth          = 64
)

// PromMatcher is one PromQL label matcher parsed from a per-cluster filter.
type PromMatcher struct {
	Label string
	Op    string // =, !=, =~, !~
	Value string
}

// String renders the matcher with canonical double-quoted escaping. Non-ASCII
// or punctuation label names use PromQL 3.0 quoted UTF-8 syntax.
func (m PromMatcher) String() string {
	if isASCIIPromLabel(m.Label) {
		return m.Label + m.Op + promQuote(m.Value)
	}
	return promQuote(m.Label) + m.Op + promQuote(m.Value)
}

// FormatPromMatchers formats matchers as a comma-separated matcher list.
func FormatPromMatchers(ms []PromMatcher) string {
	if len(ms) == 0 {
		return ""
	}
	var b strings.Builder
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m.String())
	}
	return b.String()
}

func isASCIIPromLabel(s string) bool {
	if s == "" || !isPromLabelStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isPromLabelCont(s[i]) {
			return false
		}
	}
	return true
}

func isPromLabelStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isPromLabelCont(c byte) bool {
	return isPromLabelStart(c) || (c >= '0' && c <= '9')
}

func isPromIdentStart(c byte) bool {
	return isPromLabelStart(c) || c == ':'
}

func isPromIdentCont(c byte) bool {
	return isPromIdentStart(c) || (c >= '0' && c <= '9')
}

// ParsePromFilter parses a label filter such as `cluster="prod"` or
// `{cluster="prod", env=~"prod.*"}` (including PromQL 3.0 quoted UTF-8 label
// names). An empty or whitespace-only string returns nil, nil.
func ParsePromFilter(raw string) ([]PromMatcher, error) {
	if len(raw) > maxPromFilterBytes {
		return nil, fmt.Errorf("at most %d characters", maxPromFilterBytes)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
		return nil, errors.New("must be valid UTF-8")
	}
	if strings.HasPrefix(s, "{") {
		if !strings.HasSuffix(s, "}") {
			return nil, errors.New("missing closing '}'")
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
		if s == "" {
			return nil, nil
		}
	}

	lx := newPromLexer(s)
	toks, err := lx.tokenize()
	if err != nil {
		return nil, err
	}
	p := &promParser{src: s, toks: toks}
	var out []PromMatcher
	for !p.at(ptEOF) {
		if len(out) >= maxPromFilterMatchers {
			return nil, fmt.Errorf("at most %d label matchers", maxPromFilterMatchers)
		}
		m, err := p.parseFilterMatcher()
		if err != nil {
			return nil, err
		}
		out = append(out, m)
		if p.at(ptComma) {
			p.next()
			if p.at(ptEOF) {
				break
			}
		} else if !p.at(ptEOF) {
			return nil, fmt.Errorf("expected ',' between matchers near %q", p.cur().raw)
		}
	}
	return out, nil
}

func (p *promParser) parseFilterMatcher() (PromMatcher, error) {
	var label string
	switch p.cur().kind {
	case ptIdent:
		if strings.ContainsRune(p.cur().raw, ':') {
			return PromMatcher{}, fmt.Errorf("invalid label name %q", p.cur().raw)
		}
		label = p.next().raw
	case ptString:
		label = p.next().val
		if label == "" {
			return PromMatcher{}, errors.New("label name cannot be empty")
		}
	default:
		return PromMatcher{}, fmt.Errorf("expected label name near %q", p.cur().raw)
	}
	if len(label) > maxPromMatcherLabel {
		return PromMatcher{}, fmt.Errorf("label %q is longer than %d characters", label, maxPromMatcherLabel)
	}
	if label == "__name__" {
		return PromMatcher{}, errors.New("__name__ cannot be set in filter")
	}
	op, err := p.parseMatchOp()
	if err != nil {
		return PromMatcher{}, err
	}
	if !p.at(ptString) {
		return PromMatcher{}, fmt.Errorf("expected quoted value after %s%s", label, op)
	}
	val := p.next().val
	if len(val) > maxPromMatcherValue {
		return PromMatcher{}, fmt.Errorf("value for %q is longer than %d characters", label, maxPromMatcherValue)
	}
	if op == "=~" || op == "!~" {
		if _, err := regexp.Compile(val); err != nil {
			return PromMatcher{}, fmt.Errorf("invalid regex for %q: %w", label, err)
		}
	}
	return PromMatcher{Label: label, Op: op, Value: val}, nil
}

// ---- PromQL lexer ----

type promTokKind int

const (
	ptEOF promTokKind = iota
	ptIdent
	ptString
	ptNumber
	ptDuration
	ptLParen
	ptRParen
	ptLBrace
	ptRBrace
	ptLBrack
	ptRBrack
	ptComma
	ptColon
	ptAt
	ptAdd    // +
	ptSub    // -
	ptMul    // *
	ptDiv    // /
	ptMod    // %
	ptPow    // ^
	ptEql    // ==
	ptNeq    // !=
	ptLte    // <=
	ptGte    // >=
	ptLss    // <
	ptGtr    // >
	ptAssign // =
	ptEqlReg // =~
	ptNeqReg // !~
)

type promTok struct {
	kind  promTokKind
	start int
	end   int
	raw   string
	val   string // decoded string value for ptString
}

type promLexer struct {
	s            string
	i            int
	bracketDepth int
}

func newPromLexer(s string) *promLexer { return &promLexer{s: s} }

func (l *promLexer) tokenize() ([]promTok, error) {
	var toks []promTok
	for {
		l.skipWSAndComments()
		if l.i >= len(l.s) {
			toks = append(toks, promTok{kind: ptEOF, start: l.i, end: l.i})
			return toks, nil
		}
		start := l.i
		c := l.s[l.i]
		switch {
		case c == '(':
			l.i++
			toks = append(toks, promTok{kind: ptLParen, start: start, end: l.i, raw: "("})
		case c == ')':
			l.i++
			toks = append(toks, promTok{kind: ptRParen, start: start, end: l.i, raw: ")"})
		case c == '{':
			l.i++
			toks = append(toks, promTok{kind: ptLBrace, start: start, end: l.i, raw: "{"})
		case c == '}':
			l.i++
			toks = append(toks, promTok{kind: ptRBrace, start: start, end: l.i, raw: "}"})
		case c == '[':
			l.i++
			l.bracketDepth++
			toks = append(toks, promTok{kind: ptLBrack, start: start, end: l.i, raw: "["})
		case c == ']':
			l.i++
			if l.bracketDepth > 0 {
				l.bracketDepth--
			}
			toks = append(toks, promTok{kind: ptRBrack, start: start, end: l.i, raw: "]"})
		case c == ',':
			l.i++
			toks = append(toks, promTok{kind: ptComma, start: start, end: l.i, raw: ","})
		case c == ':':
			if l.bracketDepth == 0 && l.i+1 < len(l.s) && isPromIdentCont(l.s[l.i+1]) {
				toks = append(toks, l.scanIdent())
			} else {
				l.i++
				toks = append(toks, promTok{kind: ptColon, start: start, end: l.i, raw: ":"})
			}
		case c == '@':
			l.i++
			toks = append(toks, promTok{kind: ptAt, start: start, end: l.i, raw: "@"})
		case c == '+':
			l.i++
			toks = append(toks, promTok{kind: ptAdd, start: start, end: l.i, raw: "+"})
		case c == '-':
			l.i++
			toks = append(toks, promTok{kind: ptSub, start: start, end: l.i, raw: "-"})
		case c == '*':
			l.i++
			toks = append(toks, promTok{kind: ptMul, start: start, end: l.i, raw: "*"})
		case c == '/':
			l.i++
			toks = append(toks, promTok{kind: ptDiv, start: start, end: l.i, raw: "/"})
		case c == '%':
			l.i++
			toks = append(toks, promTok{kind: ptMod, start: start, end: l.i, raw: "%"})
		case c == '^':
			l.i++
			toks = append(toks, promTok{kind: ptPow, start: start, end: l.i, raw: "^"})
		case c == '=':
			if l.i+1 < len(l.s) && l.s[l.i+1] == '=' {
				l.i += 2
				toks = append(toks, promTok{kind: ptEql, start: start, end: l.i, raw: "=="})
			} else if l.i+1 < len(l.s) && l.s[l.i+1] == '~' {
				l.i += 2
				toks = append(toks, promTok{kind: ptEqlReg, start: start, end: l.i, raw: "=~"})
			} else {
				l.i++
				toks = append(toks, promTok{kind: ptAssign, start: start, end: l.i, raw: "="})
			}
		case c == '!':
			if l.i+1 < len(l.s) && l.s[l.i+1] == '=' {
				l.i += 2
				toks = append(toks, promTok{kind: ptNeq, start: start, end: l.i, raw: "!="})
			} else if l.i+1 < len(l.s) && l.s[l.i+1] == '~' {
				l.i += 2
				toks = append(toks, promTok{kind: ptNeqReg, start: start, end: l.i, raw: "!~"})
			} else {
				return nil, fmt.Errorf("unexpected '!' near %q", nearSnippet(l.s, start))
			}
		case c == '<':
			if l.i+1 < len(l.s) && l.s[l.i+1] == '=' {
				l.i += 2
				toks = append(toks, promTok{kind: ptLte, start: start, end: l.i, raw: "<="})
			} else {
				l.i++
				toks = append(toks, promTok{kind: ptLss, start: start, end: l.i, raw: "<"})
			}
		case c == '>':
			if l.i+1 < len(l.s) && l.s[l.i+1] == '=' {
				l.i += 2
				toks = append(toks, promTok{kind: ptGte, start: start, end: l.i, raw: ">="})
			} else {
				l.i++
				toks = append(toks, promTok{kind: ptGtr, start: start, end: l.i, raw: ">"})
			}
		case c == '"' || c == '\'' || c == '`':
			val, end, err := scanPromString(l.s, start)
			if err != nil {
				return nil, err
			}
			toks = append(toks, promTok{kind: ptString, start: start, end: end, raw: l.s[start:end], val: val})
			l.i = end
		case (c >= '0' && c <= '9') || (c == '.' && l.i+1 < len(l.s) && l.s[l.i+1] >= '0' && l.s[l.i+1] <= '9'):
			tok, err := l.scanNumberOrDuration()
			if err != nil {
				return nil, err
			}
			toks = append(toks, tok)
		case isPromLabelStart(c):
			toks = append(toks, l.scanIdent())
		default:
			return nil, fmt.Errorf("unexpected character near %q", nearSnippet(l.s, start))
		}
	}
}

func (l *promLexer) skipWSAndComments() {
	for l.i < len(l.s) {
		switch l.s[l.i] {
		case ' ', '\t', '\n', '\r':
			l.i++
		case '#':
			for l.i < len(l.s) && l.s[l.i] != '\n' {
				l.i++
			}
		default:
			return
		}
	}
}

func (l *promLexer) scanIdent() promTok {
	start := l.i
	l.i++
	for l.i < len(l.s) && isPromIdentCont(l.s[l.i]) {
		l.i++
	}
	return promTok{kind: ptIdent, start: start, end: l.i, raw: l.s[start:l.i]}
}

// scanNumberOrDuration scans either a PromQL compound duration (e.g. 5m, 500ms,
// 1h30m) or a numeric literal (decimal, float, scientific, or 0x hex).
func (l *promLexer) scanNumberOrDuration() (promTok, error) {
	start := l.i
	if end, ok := matchPromDuration(l.s, start); ok {
		l.i = end
		return promTok{kind: ptDuration, start: start, end: end, raw: l.s[start:end]}, nil
	}
	// Hex integer (0x... or 0X...)
	if l.s[l.i] == '0' && l.i+1 < len(l.s) && (l.s[l.i+1] == 'x' || l.s[l.i+1] == 'X') {
		l.i += 2
		digits := 0
		for l.i < len(l.s) && (isHexDigit(l.s[l.i]) || l.s[l.i] == '_') {
			if l.s[l.i] != '_' {
				digits++
			}
			l.i++
		}
		if digits == 0 || (l.i < len(l.s) && isPromIdentCont(l.s[l.i])) {
			return promTok{}, fmt.Errorf("invalid hex number near %q", nearSnippet(l.s, start))
		}
		return promTok{kind: ptNumber, start: start, end: l.i, raw: l.s[start:l.i]}, nil
	}
	// Decimal / float / scientific
	for l.i < len(l.s) && ((l.s[l.i] >= '0' && l.s[l.i] <= '9') || l.s[l.i] == '_') {
		l.i++
	}
	if l.i < len(l.s) && l.s[l.i] == '.' {
		l.i++
		for l.i < len(l.s) && ((l.s[l.i] >= '0' && l.s[l.i] <= '9') || l.s[l.i] == '_') {
			l.i++
		}
	}
	if l.i < len(l.s) && (l.s[l.i] == 'e' || l.s[l.i] == 'E') {
		l.i++
		if l.i < len(l.s) && (l.s[l.i] == '+' || l.s[l.i] == '-') {
			l.i++
		}
		expDigits := 0
		for l.i < len(l.s) && ((l.s[l.i] >= '0' && l.s[l.i] <= '9') || l.s[l.i] == '_') {
			if l.s[l.i] != '_' {
				expDigits++
			}
			l.i++
		}
		if expDigits == 0 {
			return promTok{}, fmt.Errorf("invalid number near %q", nearSnippet(l.s, start))
		}
	}
	// Trailing identifier characters on a number (e.g. "5x" or "12abc") are invalid.
	if l.i < len(l.s) && (isPromLabelStart(l.s[l.i]) || l.s[l.i] == '.') {
		return promTok{}, fmt.Errorf("invalid number or duration near %q", nearSnippet(l.s, start))
	}
	raw := l.s[start:l.i]
	clean := strings.ReplaceAll(raw, "_", "")
	if _, err := strconv.ParseFloat(clean, 64); err != nil {
		return promTok{}, fmt.Errorf("invalid number near %q", nearSnippet(l.s, start))
	}
	return promTok{kind: ptNumber, start: start, end: l.i, raw: raw}, nil
}

// matchPromDuration matches Prometheus durations: one or more <digits><unit>
// segments where unit is one of y, w, d, h, m, s, ms in strictly descending
// order (matching Prometheus model.ParseDuration).
func matchPromDuration(s string, start int) (int, bool) {
	if start >= len(s) || s[start] < '0' || s[start] > '9' {
		return 0, false
	}
	pos := start
	lastRank := 0 // y=1, w=2, d=3, h=4, m=5, s=6, ms=7
	for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
		for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
			pos++
		}
		if pos >= len(s) {
			return 0, false
		}
		var rank int
		switch {
		case pos+1 < len(s) && s[pos] == 'm' && s[pos+1] == 's':
			rank = 7
			pos += 2
		case s[pos] == 'y':
			rank = 1
			pos++
		case s[pos] == 'w':
			rank = 2
			pos++
		case s[pos] == 'd':
			rank = 3
			pos++
		case s[pos] == 'h':
			rank = 4
			pos++
		case s[pos] == 'm':
			rank = 5
			pos++
		case s[pos] == 's':
			rank = 6
			pos++
		default:
			return 0, false
		}
		if rank <= lastRank {
			return 0, false
		}
		lastRank = rank
	}
	// Must end at a token boundary (not e.g. "5min" or "1s_foo" or "1s.").
	if pos < len(s) && (isPromLabelStart(s[pos]) || s[pos] == '.') {
		return 0, false
	}
	return pos, true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func scanPromString(s string, start int) (val string, end int, err error) {
	q := s[start]
	if q == '`' {
		closeIdx := strings.IndexByte(s[start+1:], '`')
		if closeIdx < 0 {
			return "", 0, errors.New("unclosed backtick string")
		}
		return s[start+1 : start+1+closeIdx], start + 1 + closeIdx + 1, nil
	}
	var out strings.Builder
	i := start + 1
	for i < len(s) {
		c := s[i]
		if c == q {
			return out.String(), i + 1, nil
		}
		if c == '\\' {
			if i+1 >= len(s) {
				return "", 0, errors.New("unterminated escape in string")
			}
			r, next, eerr := decodePromEscape(s, i+1, q)
			if eerr != nil {
				return "", 0, eerr
			}
			out.WriteRune(r)
			i = next
			continue
		}
		if c == '\n' {
			return "", 0, errors.New("newline inside quoted string")
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		out.WriteRune(r)
		i += size
	}
	return "", 0, errors.New("unclosed string")
}

func decodePromEscape(s string, i int, quote byte) (rune, int, error) {
	switch s[i] {
	case 'a':
		return '\a', i + 1, nil
	case 'b':
		return '\b', i + 1, nil
	case 'f':
		return '\f', i + 1, nil
	case 'n':
		return '\n', i + 1, nil
	case 'r':
		return '\r', i + 1, nil
	case 't':
		return '\t', i + 1, nil
	case 'v':
		return '\v', i + 1, nil
	case '\\':
		return '\\', i + 1, nil
	case '"', '\'':
		if s[i] == quote {
			return rune(s[i]), i + 1, nil
		}
		return 0, 0, fmt.Errorf("invalid escape \\%c in string", s[i])
	case 'x':
		return parseHexRune(s, i+1, 2)
	case 'u':
		return parseHexRune(s, i+1, 4)
	case 'U':
		return parseHexRune(s, i+1, 8)
	case '0', '1', '2', '3', '4', '5', '6', '7':
		if i+3 > len(s) {
			return 0, 0, errors.New("invalid octal escape in string")
		}
		v, err := strconv.ParseUint(s[i:i+3], 8, 8)
		if err != nil {
			return 0, 0, errors.New("invalid octal escape in string")
		}
		return rune(v), i + 3, nil
	default:
		return 0, 0, fmt.Errorf("invalid escape \\%c in string", s[i])
	}
}

func parseHexRune(s string, start, n int) (rune, int, error) {
	if start+n > len(s) {
		return 0, 0, errors.New("truncated hex escape in string")
	}
	v, err := strconv.ParseUint(s[start:start+n], 16, 32)
	if err != nil {
		return 0, 0, errors.New("invalid hex escape in string")
	}
	if n > 2 && !utf8.ValidRune(rune(v)) {
		return 0, 0, errors.New("invalid Unicode code point in string")
	}
	return rune(v), start + n, nil
}

// ---- Filter widening check ----

type compiledFilter struct {
	matchers []PromMatcher
	byLabel  map[string][]compiledMatcher
	text     string
}

type compiledMatcher struct {
	PromMatcher
	re *regexp.Regexp
}

func compileFilter(ms []PromMatcher) (*compiledFilter, error) {
	cf := &compiledFilter{
		matchers: ms,
		byLabel:  make(map[string][]compiledMatcher, len(ms)),
		text:     FormatPromMatchers(ms),
	}
	for _, m := range ms {
		cm := compiledMatcher{PromMatcher: m}
		if m.Op == "=~" || m.Op == "!~" {
			re, err := regexp.Compile("^(?:" + m.Value + ")$")
			if err != nil {
				return nil, fmt.Errorf("invalid filter regex for %q: %w", m.Label, err)
			}
			cm.re = re
		}
		cf.byLabel[m.Label] = append(cf.byLabel[m.Label], cm)
	}
	return cf, nil
}

// checkUserMatcher refuses any user matcher on a label constrained by cf unless
// it is strictly identical to a filter matcher or is an exact "=" value that
// satisfies every filter matcher for that label. This ensures a user query can
// never widen, contradict, or override the cluster label filter.
func (cf *compiledFilter) checkUserMatcher(um PromMatcher) error {
	if cf == nil {
		return nil
	}
	fms := cf.byLabel[um.Label]
	if len(fms) == 0 {
		return nil
	}
	// Identical to an existing filter matcher is allowed (filter still injected).
	if len(fms) == 1 && um.Op == fms[0].Op && um.Value == fms[0].Value {
		return nil
	}
	if um.Op != "=" {
		// Allow exact duplicate of any filter matcher when multiple exist only if
		// all filter matchers are satisfied; non-'=' matchers cannot generally be
		// proven narrower, so refuse unless exact match to the sole matcher above.
		if slices.ContainsFunc(fms, func(fm compiledMatcher) bool {
			return um.Op == fm.Op && um.Value == fm.Value
		}) {
			return nil
		}
		return fmt.Errorf("cannot override or widen filtered label %q", um.Label)
	}
	for _, fm := range fms {
		switch fm.Op {
		case "=":
			if um.Value != fm.Value {
				return fmt.Errorf("cannot override or widen filtered label %q", um.Label)
			}
		case "!=":
			if um.Value == fm.Value {
				return fmt.Errorf("cannot override or widen filtered label %q", um.Label)
			}
		case "=~":
			if !fm.re.MatchString(um.Value) {
				return fmt.Errorf("cannot override or widen filtered label %q", um.Label)
			}
		case "!~":
			if fm.re.MatchString(um.Value) {
				return fmt.Errorf("cannot override or widen filtered label %q", um.Label)
			}
		}
	}
	return nil
}

// ---- Recursive-descent PromQL parser ----

type promEdit struct {
	pos  int
	text string
}

type parsedSelector struct {
	matchers []PromMatcher
}

type promParser struct {
	src       string
	toks      []promTok
	pos       int
	depth     int
	filter    *compiledFilter
	edits     []promEdit
	selectors []parsedSelector
}

func (p *promParser) cur() promTok {
	return p.toks[p.pos]
}

func (p *promParser) peekNext() promTok {
	return p.toks[p.pos+1]
}

func (p *promParser) at(k promTokKind) bool {
	return p.cur().kind == k
}

func (p *promParser) next() promTok {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *promParser) atKeyword(kw string) bool {
	return p.at(ptIdent) && strings.EqualFold(p.cur().raw, kw)
}

func (p *promParser) enter() error {
	p.depth++
	if p.depth > maxPromDepth {
		return errors.New("PromQL expression is nested too deeply")
	}
	return nil
}

func (p *promParser) leave() { p.depth-- }

// InjectPromFilter validates expr with a complete PromQL parser and inserts
// matchers into every vector and matrix selector. Any unparseable expression or
// matcher attempting to widen a filtered label is refused.
func InjectPromFilter(expr string, matchers []PromMatcher) (string, error) {
	if len(matchers) == 0 {
		return expr, nil
	}
	cf, err := compileFilter(matchers)
	if err != nil {
		return "", err
	}
	p, err := parsePromExpr(expr, cf)
	if err != nil {
		return "", err
	}
	if len(p.edits) == 0 {
		return expr, nil
	}
	var b strings.Builder
	b.Grow(len(expr) + len(p.edits)*(len(cf.text)+3))
	cursor := 0
	for _, ed := range p.edits {
		b.WriteString(expr[cursor:ed.pos])
		b.WriteString(ed.text)
		cursor = ed.pos
	}
	b.WriteString(expr[cursor:])
	return b.String(), nil
}

func parsePromExpr(expr string, cf *compiledFilter) (*promParser, error) {
	if len(expr) > maxPromExprBytes {
		return nil, fmt.Errorf("PromQL expression is longer than %d bytes", maxPromExprBytes)
	}
	if !utf8.ValidString(expr) || strings.IndexByte(expr, 0) >= 0 {
		return nil, errors.New("PromQL expression must be valid UTF-8")
	}
	toks, err := newPromLexer(expr).tokenize()
	if err != nil {
		return nil, err
	}
	p := &promParser{src: expr, toks: toks, filter: cf}
	if p.at(ptEOF) {
		return nil, errors.New("empty PromQL expression")
	}
	if err := p.parseExpr(1); err != nil {
		return nil, err
	}
	if !p.at(ptEOF) {
		return nil, fmt.Errorf("unexpected token %q in PromQL expression", p.cur().raw)
	}
	return p, nil
}

// Binary operator precedence matching Prometheus PromQL.
func (p *promParser) binOpInfo() (prec int, rightAssoc, isCmp, ok bool) {
	switch p.cur().kind {
	case ptIdent:
		switch strings.ToLower(p.cur().raw) {
		case "or":
			return 1, false, false, true
		case "and", "unless":
			return 2, false, false, true
		case "atan2":
			return 5, false, false, true
		}
	case ptEql, ptNeq, ptLte, ptGte, ptLss, ptGtr:
		return 3, false, true, true
	case ptAdd, ptSub:
		return 4, false, false, true
	case ptMul, ptDiv, ptMod:
		return 5, false, false, true
	case ptPow:
		return 6, true, false, true
	}
	return 0, false, false, false
}

func (p *promParser) parseExpr(minPrec int) error {
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()

	if err := p.parseUnary(); err != nil {
		return err
	}
	for {
		prec, rightAssoc, isCmp, ok := p.binOpInfo()
		if !ok || prec < minPrec {
			return nil
		}
		p.next()
		if isCmp && p.atKeyword("bool") {
			p.next()
		}
		if err := p.parseVectorMatching(); err != nil {
			return err
		}
		nextMin := prec + 1
		if rightAssoc {
			nextMin = prec
		}
		if err := p.parseExpr(nextMin); err != nil {
			return err
		}
	}
}

func (p *promParser) parseVectorMatching() error {
	if p.atKeyword("on") || p.atKeyword("ignoring") {
		p.next()
		if err := p.parseLabelList(); err != nil {
			return err
		}
		if p.atKeyword("group_left") || p.atKeyword("group_right") {
			p.next()
			if p.at(ptLParen) {
				if err := p.parseLabelList(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (p *promParser) parseUnary() error {
	if p.at(ptAdd) || p.at(ptSub) {
		p.next()
		// Unary + / - bind looser than ^ (PromQL: -a ^ 2 == -(a ^ 2)).
		return p.parseExpr(6)
	}
	return p.parsePostfix()
}

func (p *promParser) parsePostfix() error {
	if err := p.parsePrimary(); err != nil {
		return err
	}
	for {
		switch {
		case p.at(ptLBrack):
			if err := p.parseRangeOrSubquery(); err != nil {
				return err
			}
		case p.atKeyword("offset"):
			p.next()
			if p.at(ptSub) || p.at(ptAdd) {
				p.next()
			}
			if !p.at(ptDuration) {
				return fmt.Errorf("expected duration after offset near %q", p.cur().raw)
			}
			p.next()
		case p.at(ptAt):
			if err := p.parseAtModifier(); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

func (p *promParser) parseRangeOrSubquery() error {
	p.next() // '['
	if !p.at(ptDuration) {
		return fmt.Errorf("expected duration inside '[' near %q", p.cur().raw)
	}
	p.next()
	if p.at(ptColon) {
		p.next()
		if p.at(ptDuration) {
			p.next()
		}
	}
	if !p.at(ptRBrack) {
		return fmt.Errorf("expected ']' near %q", p.cur().raw)
	}
	p.next()
	return nil
}

func (p *promParser) parseAtModifier() error {
	p.next() // '@'
	if p.atKeyword("start") || p.atKeyword("end") {
		p.next()
		if !p.at(ptLParen) {
			return fmt.Errorf("expected '(' after @%s", p.toks[p.pos-1].raw)
		}
		p.next()
		if !p.at(ptRParen) {
			return errors.New("expected ')' in @ modifier")
		}
		p.next()
		return nil
	}
	if p.at(ptSub) || p.at(ptAdd) {
		p.next()
	}
	if !p.at(ptNumber) {
		return fmt.Errorf("expected timestamp or start()/end() after '@' near %q", p.cur().raw)
	}
	p.next()
	return nil
}

func (p *promParser) parsePrimary() error {
	switch p.cur().kind {
	case ptNumber:
		p.next()
		return nil
	case ptString:
		p.next()
		return nil
	case ptLParen:
		p.next()
		if err := p.parseExpr(1); err != nil {
			return err
		}
		if !p.at(ptRParen) {
			return errors.New("unclosed '(' in PromQL expression")
		}
		p.next()
		return nil
	case ptLBrace:
		return p.parseBracedSelector(false)
	case ptIdent:
		return p.parseIdentPrimary()
	default:
		return fmt.Errorf("unexpected token %q in PromQL expression", p.cur().raw)
	}
}

func isPromAggOp(low string) bool {
	switch low {
	case "sum", "min", "max", "avg", "group", "stddev", "stdvar",
		"count", "count_values", "bottomk", "topk", "quantile",
		"limitk", "limit_ratio":
		return true
	}
	return false
}

func isPromReservedNonMetric(low string) bool {
	switch low {
	case "and", "or", "unless", "atan2", "bool", "offset",
		"by", "without", "on", "ignoring", "group_left", "group_right":
		return true
	}
	return false
}

func (p *promParser) parseIdentPrimary() error {
	tok := p.cur()
	low := strings.ToLower(tok.raw)
	nxt := p.peekNext()

	// Inf / NaN float literals unless immediately followed by '{' (metric name).
	if (low == "inf" || low == "nan") && nxt.kind != ptLBrace {
		p.next()
		return nil
	}

	// Aggregation: aggOp [by|without (...)] ( args ) [by|without (...)]
	if isPromAggOp(low) && (nxt.kind == ptLParen || (nxt.kind == ptIdent && (strings.EqualFold(nxt.raw, "by") || strings.EqualFold(nxt.raw, "without")))) {
		return p.parseAggregation()
	}

	// Function call: ident ( args ) (function names never contain ':').
	if nxt.kind == ptLParen {
		if strings.ContainsRune(tok.raw, ':') {
			return fmt.Errorf("invalid function name %q", tok.raw)
		}
		// info() joins target_info series by itself, without a selector to filter.
		if p.filter != nil && low == "info" {
			return errors.New("info() cannot be limited to this cluster")
		}
		p.next() // name
		return p.parseArgList(false)
	}

	// Metric selector with braces: metric{...}
	if nxt.kind == ptLBrace {
		p.next()
		return p.parseBracedSelector(true)
	}

	// Bare metric selector: metric
	if isPromReservedNonMetric(low) {
		return fmt.Errorf("unexpected keyword %q in PromQL expression", tok.raw)
	}
	p.next()
	var ms []PromMatcher
	if p.filter != nil {
		ms = slices.Clone(p.filter.matchers)
		p.edits = append(p.edits, promEdit{pos: tok.end, text: "{" + p.filter.text + "}"})
	}
	p.selectors = append(p.selectors, parsedSelector{matchers: ms})
	return nil
}

func (p *promParser) parseAggregation() error {
	p.next() // agg op
	hadGrouping := false
	if p.atKeyword("by") || p.atKeyword("without") {
		hadGrouping = true
		p.next()
		if err := p.parseLabelList(); err != nil {
			return err
		}
	}
	if err := p.parseArgList(true); err != nil {
		return err
	}
	if !hadGrouping && (p.atKeyword("by") || p.atKeyword("without")) {
		p.next()
		if err := p.parseLabelList(); err != nil {
			return err
		}
	}
	return nil
}

func (p *promParser) parseArgList(requireAtLeastOne bool) error {
	if !p.at(ptLParen) {
		return errors.New("expected '(' in PromQL expression")
	}
	p.next()
	if p.at(ptRParen) {
		if requireAtLeastOne {
			return errors.New("aggregation requires an argument")
		}
		p.next()
		return nil
	}
	for {
		if err := p.parseExpr(1); err != nil {
			return err
		}
		if p.at(ptComma) {
			p.next()
			continue
		}
		if !p.at(ptRParen) {
			return errors.New("unclosed '(' in PromQL expression")
		}
		p.next()
		return nil
	}
}

func (p *promParser) parseLabelList() error {
	if !p.at(ptLParen) {
		return errors.New("expected '(' for label list")
	}
	p.next()
	for !p.at(ptRParen) {
		switch p.cur().kind {
		case ptIdent:
			if strings.ContainsRune(p.cur().raw, ':') {
				return fmt.Errorf("invalid label name %q in label list", p.cur().raw)
			}
			p.next()
		case ptString:
			if p.cur().val == "" {
				return errors.New("empty label name in label list")
			}
			p.next()
		default:
			return fmt.Errorf("expected label name in label list near %q", p.cur().raw)
		}
		if p.at(ptComma) {
			p.next()
			continue
		}
		if !p.at(ptRParen) {
			return errors.New("expected ',' or ')' in label list")
		}
	}
	p.next()
	return nil
}

func (p *promParser) parseMatchOp() (string, error) {
	switch p.cur().kind {
	case ptAssign:
		p.next()
		return "=", nil
	case ptNeq:
		p.next()
		return "!=", nil
	case ptEqlReg:
		p.next()
		return "=~", nil
	case ptNeqReg:
		p.next()
		return "!~", nil
	default:
		return "", fmt.Errorf("expected matcher operator (=, !=, =~, !~) near %q", p.cur().raw)
	}
}

// parseBracedSelector parses `{ ... }`, enforcing matcher grammar (including
// PromQL 3.0 quoted UTF-8 metric and label names) and preventing any user
// matcher from widening or overriding a filtered label.
func (p *promParser) parseBracedSelector(hasMetricName bool) error {
	p.next() // '{'
	var matchers []PromMatcher
	hasItem := false
	trailingComma := false
	first := true

	for !p.at(ptRBrace) {
		if p.at(ptEOF) {
			return errors.New("unclosed '{' in PromQL expression")
		}
		trailingComma = false
		switch p.cur().kind {
		case ptString:
			tok := p.next()
			if first && !hasMetricName && (p.at(ptComma) || p.at(ptRBrace)) {
				// PromQL 3.0 quoted UTF-8 metric name: {"http.requests", ...}
				if tok.val == "" {
					return errors.New("metric name cannot be empty")
				}
				matchers = append(matchers, PromMatcher{Label: "__name__", Op: "=", Value: tok.val})
				hasItem = true
			} else {
				// PromQL 3.0 quoted UTF-8 label matcher: {"my.label"="val"}
				if tok.val == "" {
					return errors.New("label name cannot be empty")
				}
				m, err := p.parseMatcherRest(tok.val)
				if err != nil {
					return err
				}
				if err := p.filter.checkUserMatcher(m); err != nil {
					return err
				}
				matchers = append(matchers, m)
				hasItem = true
			}
		case ptIdent:
			tok := p.next()
			if strings.ContainsRune(tok.raw, ':') {
				return fmt.Errorf("invalid label name %q in selector", tok.raw)
			}
			m, err := p.parseMatcherRest(tok.raw)
			if err != nil {
				return err
			}
			if err := p.filter.checkUserMatcher(m); err != nil {
				return err
			}
			matchers = append(matchers, m)
			hasItem = true
		default:
			return fmt.Errorf("unexpected token %q inside selector", p.cur().raw)
		}
		first = false
		if p.at(ptComma) {
			p.next()
			trailingComma = true
			continue
		}
		if !p.at(ptRBrace) {
			return fmt.Errorf("expected ',' or '}' in selector near %q", p.cur().raw)
		}
	}
	if !hasMetricName && !hasItem {
		return errors.New("empty selector '{}' requires a metric name or matcher")
	}
	closeBrace := p.next() // '}'
	if p.filter != nil {
		ins := p.filter.text
		if hasItem && !trailingComma {
			ins = "," + ins
		}
		p.edits = append(p.edits, promEdit{pos: closeBrace.start, text: ins})
		matchers = append(matchers, p.filter.matchers...)
	}
	p.selectors = append(p.selectors, parsedSelector{matchers: matchers})
	return nil
}

func (p *promParser) parseMatcherRest(label string) (PromMatcher, error) {
	op, err := p.parseMatchOp()
	if err != nil {
		return PromMatcher{}, err
	}
	if !p.at(ptString) {
		return PromMatcher{}, fmt.Errorf("expected string value for matcher %q", label)
	}
	val := p.next().val
	if op == "=~" || op == "!~" {
		if _, err := regexp.Compile(val); err != nil {
			return PromMatcher{}, fmt.Errorf("invalid regex in matcher %q: %w", label, err)
		}
	}
	return PromMatcher{Label: label, Op: op, Value: val}, nil
}

func nearSnippet(s string, i int) string {
	end := min(len(s), i+16)
	return s[i:end]
}
