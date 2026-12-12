package ai

// Secret redaction for text that is about to leave for a model provider.
//
// This is best effort and says so everywhere it is shown: it catches the usual
// shapes of credentials, not every secret. Layer 1 (Secret values are masked
// by kube.Sanitize and the tools have no reveal path) does not depend on it.
// All patterns are RE2, so run time is linear in the input.

import (
	"regexp"
	"strings"
)

// Redacted replaces a value that looked like a credential.
const Redacted = "[REDACTED]"

var (
	rePEMFull  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	rePEMStart = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[A-Za-z0-9+/=\s:,.\-]*`)
	reJWT      = regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]*`)
	reAuthzHdr = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?(?:bearer|basic|token)\s+)[^\s"'` + "`" + `]+`)
	reBearer   = regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9._~+/=\-]{16,}`)
	reAWSKeyID = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)
	reTokens   = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_\-]{16,}|xox[baprs]-[A-Za-z0-9\-]{10,}|AIza[A-Za-z0-9_\-]{35}|sk-[A-Za-z0-9_\-]{20,})`)
	// The password runs to the last "@" before the first "/" (or space, quote),
	// so a password that holds "@" is hidden whole.
	reURLPass = regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s:/@"']+:)[^\s/"']+(@)`)

	// key, then ':' or '='; the value after it is read by valueAt. Any key is
	// a candidate; looksSecretKey decides. The pattern holds no value, so the
	// matches do not overlap a pair hidden in another pair's value
	// ("x: password=abc") and the scan stays linear.
	reKeyValue = regexp.MustCompile(`(["']?)([A-Za-z][A-Za-z0-9_.\-]*)(["']?)[ \t]*[:=][ \t]*`)
	// A {"name": "X", "value": "..."} pair written as JSON (a container's env
	// in the last-applied annotation or in describe output).
	reEnvJSON = regexp.MustCompile(`("name"\s*:\s*"([^"\\]{1,200})"\s*,\s*"value"\s*:\s*")((?:[^"\\]|\\.)*)(")`)
)

// Redact replaces things that look like credentials in s with "[REDACTED]".
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = rePEMFull.ReplaceAllString(s, Redacted)
	s = rePEMStart.ReplaceAllString(s, Redacted)
	s = reJWT.ReplaceAllString(s, Redacted)
	s = reAuthzHdr.ReplaceAllString(s, "${1}"+Redacted)
	s = reBearer.ReplaceAllString(s, "${1}"+Redacted)
	s = reAWSKeyID.ReplaceAllString(s, Redacted)
	s = reTokens.ReplaceAllString(s, Redacted)
	s = reURLPass.ReplaceAllString(s, "${1}"+Redacted+"${2}")
	s = redactEnvJSON(s)
	return redactKeyValues(s)
}

// redactEnvJSON hides the value of a JSON {"name","value"} pair whose name
// looks secret.
func redactEnvJSON(s string) string {
	return reEnvJSON.ReplaceAllStringFunc(s, func(m string) string {
		sub := reEnvJSON.FindStringSubmatch(m)
		if !looksSecretKey(sub[2]) || !isSecretValue(sub[3]) {
			return m
		}
		return sub[1] + Redacted + sub[4]
	})
}

// redactKeyValues replaces only the value of key=value, key: value and
// "key": "value" pairs whose key name looks secret.
func redactKeyValues(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range reKeyValue.FindAllStringSubmatchIndex(s, -1) {
		if m[0] < last {
			continue // inside a value already hidden
		}
		if !looksSecretKey(s[m[4]:m[5]]) {
			continue
		}
		end := valueAt(s, m[1])
		val := s[m[1]:end]
		if end == m[1] || !isSecretValue(val) {
			continue
		}
		b.WriteString(s[last:m[1]])
		if q := val[0]; (q == '"' || q == '\'' || q == '`') && len(val) >= 2 && val[len(val)-1] == q {
			b.WriteByte(q)
			b.WriteString(Redacted)
			b.WriteByte(q)
		} else if len(val) > 1 && val[len(val)-1] == '`' {
			// The closing backtick of a code span (`KEY=value`): keep it, so the span stays whole.
			b.WriteString(Redacted)
			b.WriteByte('`')
		} else {
			b.WriteString(Redacted)
		}
		last = end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// valueAt returns the end of the value that starts at i: a quoted string up to
// its closing quote on the same line, or a bare run up to a space or one of
// , ; " ' } ] [ &. A value is read for maxValueScan bytes at most, which keeps
// hostile lines linear.
func valueAt(s string, i int) int {
	if i >= len(s) {
		return i
	}
	lim := min(len(s), i+maxValueScan)
	if q := s[i]; q == '"' || q == '\'' || q == '`' {
		for j := i + 1; j < lim && s[j] != '\n'; j++ {
			if s[j] == q {
				return j + 1
			}
		}
		// No closing quote: the bare rule, from after the quote.
		i++
	}
	j := i
	// A backtick does not end an unquoted value: a password may hold one, and
	// a code span's closing backtick swallowed here is dropped by the Telegram
	// formatter as unbalanced.
	for j < lim && strings.IndexByte(" \t\r\n,;\"'}][&", s[j]) < 0 {
		j++
	}
	return j
}

const maxValueScan = 4096

// secretWords are matched against a key name in lower case without "_", "-" and
// ".", so apiKey, api_key and api-key are one word.
var secretWords = []string{
	"pass", "secret", "token", "apikey", "credential", "privatekey", "accesskey", "clientkey", "auth",
	"pwd", "dsn", "connectionstring", "connstr", "salt", "signingkey", "encryptionkey", "enckey",
	"masterkey", "hmac", "cookiekey", "sessionkey",
}

// secretWholeWords are words of a name (split at "_", "-", ".", and where a
// lower-case letter meets an upper-case one) that mark a credential on their
// own: DB_PW, pw=..., ENC_KEY, SIGNING_KEY, signingKey.
var secretWholeWords = map[string]bool{"pw": true, "pwd": true, "passwd": true, "dsn": true, "salt": true, "pin": true}

// keyNotSecret are first words of a "..._key" name that is a lookup key, not a
// credential (topologyKey, sort_key, label-key).
var keyNotSecret = map[string]bool{
	"topology": true, "public": true, "sort": true, "partition": true, "primary": true, "foreign": true, "cache": true,
	"routing": true, "shard": true, "label": true, "annotation": true, "lookup": true, "index": true, "field": true,
	"config": true, "configmap": true, "item": true, "match": true, "selector": true, "metric": true, "object": true,
	"owner": true, "group": true, "map": true, "hash": true, "dedup": true, "idempotency": true,
	"node": true, "path": true, "file": true,
}

var keyPunct = strings.NewReplacer("_", "", "-", "", ".", "")

// nameWords splits a key name into lower-case words.
func nameWords(name string) []string {
	var words []string
	var cur strings.Builder
	prevLower := false
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	for _, r := range name {
		switch {
		case r == '_' || r == '-' || r == '.' || r == '/' || r == ' ':
			flush()
			prevLower = false
			continue
		case r >= 'A' && r <= 'Z' && prevLower:
			flush()
		}
		cur.WriteRune(r)
		prevLower = r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
	}
	flush()
	return words
}

// looksSecretKey reports whether a key or variable name suggests a credential
// value. Names that end in Name, Ref, Names, Refs, Seconds, Id or Ids refer to
// a credential, measure it or only identify it (access-key-id); they are not
// one.
func looksSecretKey(name string) bool {
	low := strings.ToLower(name)
	if strings.Contains(low, "k8s.io") || strings.Contains(low, "kubernetes.io") {
		return false
	}
	k := keyPunct.Replace(low)
	for _, suf := range []string{"name", "names", "ref", "refs", "seconds", "id", "ids"} {
		if strings.HasSuffix(k, suf) {
			return false
		}
	}
	if strings.Contains(k, "tokenreview") || k == "imagepullsecrets" || k == "imagepullsecret" {
		return false
	}
	// "author", "authors" are not "auth"; "authorization" still is.
	k = dropAuthor(k)
	for _, w := range secretWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	words := nameWords(name)
	for _, w := range words {
		if secretWholeWords[w] {
			return true
		}
	}
	// A name that ends in "key" (ENCRYPTION_KEY, jwtKey, hmac-key): a key,
	// unless the word before says it is a lookup key (topologyKey, sort_key).
	if n := len(words); n >= 2 && (words[n-1] == "key" || words[n-1] == "keys") && !keyNotSecret[words[n-2]] {
		return true
	}
	return false
}

func dropAuthor(k string) string {
	var b strings.Builder
	for i := 0; i < len(k); {
		if strings.HasPrefix(k[i:], "author") && !strings.HasPrefix(k[i:], "authoriz") {
			i += len("author")
			continue
		}
		b.WriteByte(k[i])
		i++
	}
	return b.String()
}

// isSecretValue reports whether val (possibly quoted) is worth hiding: not
// empty, not a literal, not an already masked value, not a Kubernetes
// reference or an auth scheme word.
func isSecretValue(val string) bool {
	v := strings.TrimSpace(val)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'' || v[0] == '`') && v[len(v)-1] == v[0] {
		v = strings.TrimSpace(v[1 : len(v)-1])
	} else if v != "" && (v[0] == '"' || v[0] == '\'' || v[0] == '`') {
		v = v[1:]
	}
	switch strings.ToLower(v) {
	case "", "null", "nil", "~", "true", "false", "********", "<none>", "[redacted]",
		"bearer", "basic", "digest", "token":
		return false
	}
	lv := strings.ToLower(v)
	for _, p := range []string{"<", "{{", "$(", "${", "secretkeyref", "valuefrom", "configmapkeyref", "[redacted]", "/secret "} {
		if strings.HasPrefix(lv, p) {
			return false
		}
	}
	return true
}

// lastAppliedKey is the annotation kubectl apply keeps the applied object in.
const lastAppliedKey = "kubectl.kubernetes.io/last-applied-configuration"

// hasLastApplied reports whether obj has the last-applied annotation.
func hasLastApplied(obj map[string]any) bool {
	meta, _ := obj["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	_, ok := ann[lastAppliedKey]
	return ok
}

// dropLastApplied removes the last-applied annotation of obj; it reports
// whether there was one.
func dropLastApplied(obj map[string]any) bool {
	meta, _ := obj["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	if _, ok := ann[lastAppliedKey]; !ok {
		return false
	}
	delete(ann, lastAppliedKey)
	if len(ann) == 0 {
		delete(meta, "annotations")
	}
	return true
}

// RedactObject does the structural part on a decoded object in place: string
// values of map keys whose name looks secret, and the value of {name, value}
// pairs (container env) whose name looks secret. It recurses through maps and
// slices and reports whether anything changed.
func RedactObject(obj any) bool {
	switch v := obj.(type) {
	case map[string]any:
		changed := false
		if name, ok := v["name"].(string); ok && looksSecretKey(name) {
			if val, ok := v["value"].(string); ok && isSecretValue(val) {
				v["value"] = Redacted
				changed = true
			}
		}
		for k, e := range v {
			if s, ok := e.(string); ok {
				if looksSecretKey(k) && isSecretValue(s) {
					v[k] = Redacted
					changed = true
				}
				continue
			}
			if RedactObject(e) {
				changed = true
			}
		}
		return changed
	case []any:
		changed := false
		for _, e := range v {
			if RedactObject(e) {
				changed = true
			}
		}
		return changed
	}
	return false
}
