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
	reAuthzHdr = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?(?:bearer|basic|token)\s+)[^\s"']+`)
	reBearer   = regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9._~+/=\-]{16,}`)
	reAWSKeyID = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)
	reTokens   = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_\-]{16,}|xox[baprs]-[A-Za-z0-9\-]{10,}|AIza[A-Za-z0-9_\-]{35}|sk-[A-Za-z0-9_\-]{20,})`)
	// The password runs to the last "@" before the first "/" (or space, quote),
	// so a password that holds "@" is hidden whole.
	reURLPass = regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s:/@"']+:)[^\s/"']+(@)`)

	// key, then ':' or '=', then a quoted or bare value.
	reKeyValue = regexp.MustCompile(`(?i)(["']?)([A-Za-z0-9_.\-]*(?:pass|secret|token|api[_\-]?key|credential|private[_\-]?key|access[_\-]?key|client[_\-]?key|auth)[A-Za-z0-9_.\-]*)(["']?)([ \t]*[:=][ \t]*)("[^"\n]*"|'[^'\n]*'|[^\s,;"'}\]\[&]+)`)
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
	return redactKeyValues(s)
}

// redactKeyValues replaces only the value of key=value, key: value and
// "key": "value" pairs whose key name looks secret.
func redactKeyValues(s string) string {
	locs := reKeyValue.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range locs {
		key := s[m[4]:m[5]]
		val := s[m[10]:m[11]]
		if !looksSecretKey(key) || !isSecretValue(val) {
			continue
		}
		b.WriteString(s[last:m[10]])
		if q := val[0]; (q == '"' || q == '\'') && len(val) >= 2 && val[len(val)-1] == q {
			b.WriteByte(q)
			b.WriteString(Redacted)
			b.WriteByte(q)
		} else {
			b.WriteString(Redacted)
		}
		last = m[11]
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// secretWords are matched against a key name in lower case without "_", "-" and
// ".", so apiKey, api_key and api-key are one word.
var secretWords = []string{"pass", "secret", "token", "apikey", "credential", "privatekey", "accesskey", "clientkey", "auth"}

var keyPunct = strings.NewReplacer("_", "", "-", "", ".", "")

// looksSecretKey reports whether a key or variable name suggests a credential
// value. Names that end in Name, Ref, Names, Refs, Seconds, Id or Ids refer to
// a credential, measure it or only identify it (access-key-id); they are not
// one.
func looksSecretKey(name string) bool {
	low := strings.ToLower(name)
	if strings.Contains(low, "k8s.io") {
		return false
	}
	k := keyPunct.Replace(low)
	for _, suf := range []string{"name", "names", "ref", "refs", "seconds", "id", "ids"} {
		if strings.HasSuffix(k, suf) {
			return false
		}
	}
	if strings.Contains(k, "tokenreview") {
		return false
	}
	// "author", "authors" are not "auth"; "authorization" still is.
	k = dropAuthor(k)
	for _, w := range secretWords {
		if strings.Contains(k, w) {
			return true
		}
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
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = strings.TrimSpace(v[1 : len(v)-1])
	} else if v != "" && (v[0] == '"' || v[0] == '\'') {
		v = v[1:]
	}
	switch strings.ToLower(v) {
	case "", "null", "nil", "~", "true", "false", "********", "<none>", "[redacted]",
		"bearer", "basic", "digest", "token":
		return false
	}
	lv := strings.ToLower(v)
	for _, p := range []string{"<", "{{", "$(", "${", "secretkeyref", "valuefrom", "configmapkeyref", "[redacted]"} {
		if strings.HasPrefix(lv, p) {
			return false
		}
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
