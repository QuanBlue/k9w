// What may cross the proxy, in both directions. Both lists name what passes:
// a header nobody thought of does not.

package portforward

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// SandboxCSP is the policy of every response of a forward. Without
// allow-same-origin the page runs in an origin of its own that matches
// nothing: it cannot read k9w's cookies or storage, and its requests to the
// k9w API are foreign ones, without the session cookie.
const SandboxCSP = "sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals"

// requestHeaders reach the pod. Everything else stays here: cookies (k9w's
// session among them), Authorization, the CSRF header, X-Forwarded-*, Referer,
// and whatever an authenticating proxy in front of k9w adds about the user.
var requestHeaders = headerSet(
	"Accept", "Accept-Charset", "Accept-Encoding", "Accept-Language",
	"Cache-Control", "Pragma", "User-Agent",
	"Content-Type", "Content-Encoding", "Content-Language",
	"If-Match", "If-Modified-Since", "If-None-Match", "If-Range", "If-Unmodified-Since", "Range",
	"Last-Event-ID", "X-Requested-With",
	"Origin", "Sec-Fetch-Dest", "Sec-Fetch-Mode", "Sec-Fetch-Site", "Sec-Fetch-User",
	// The proxy leaves these two only on an upgrade, and only "websocket" gets that far.
	"Connection", "Upgrade",
	"Sec-WebSocket-Extensions", "Sec-WebSocket-Key", "Sec-WebSocket-Protocol", "Sec-WebSocket-Version",
)

// responseHeaders come back from the pod. Set-Cookie, any security policy,
// Strict-Transport-Security, Clear-Site-Data, reporting headers, Link, Refresh
// and the CORS grants of the pod's server are among those that do not.
var responseHeaders = headerSet(
	"Accept-Ranges", "Allow", "Content-Disposition", "Content-Encoding", "Content-Language",
	"Content-Length", "Content-Range", "Content-Type", "Date", "ETag", "Last-Modified",
	"Location", "Retry-After", "Vary",
	"Connection", "Upgrade",
	"Sec-WebSocket-Accept", "Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol",
)

func headerSet(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[http.CanonicalHeaderKey(n)] = true
	}
	return m
}

func filter(h http.Header, allowed map[string]bool) http.Header {
	out := http.Header{}
	for k, v := range h {
		if allowed[http.CanonicalHeaderKey(k)] {
			out[http.CanonicalHeaderKey(k)] = v
		}
	}
	return out
}

// secure puts the headers of a forward on a response, over whatever is there.
// navigation is a request that loads a document.
//
// The sandboxed page is cross-origin to its own URL, so
// Cross-Origin-Resource-Policy "same-origin" on a style sheet, script or image
// would stop it from loading: only documents get that value. There is no
// Cross-Origin-Opener-Policy, which would fail every window the sandboxed page
// opens.
func secure(h http.Header, navigation bool) {
	h.Del("Cross-Origin-Opener-Policy")
	h.Set("Content-Security-Policy", SandboxCSP)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	corp := "cross-origin"
	if navigation {
		corp = "same-origin"
	}
	h.Set("Cross-Origin-Resource-Policy", corp)
}

func navigation(r *http.Request) bool { return r.Header.Get("Sec-Fetch-Mode") == "navigate" }

// opaque reports a request of a page without an origin, as the sandboxed pages
// of a forward are. Only these get a CORS grant, never with credentials: without
// it the page could not fetch from its own server or load a module script. The
// token in the URL stays the thing that authorises the request.
func opaque(r *http.Request) bool {
	v := r.Header.Values("Origin")
	return len(v) == 1 && v[0] == "null"
}

func allowOpaque(h http.Header) {
	h.Set("Access-Control-Allow-Origin", "null")
	h.Set("Access-Control-Expose-Headers", "*")
	h.Add("Vary", "Origin")
}

// preflight answers the CORS preflight of the sandboxed page here, without
// asking the pod. It reports false when r is not one.
func preflight(w http.ResponseWriter, r *http.Request) bool {
	method := r.Header.Get("Access-Control-Request-Method")
	if r.Method != http.MethodOptions || method == "" || !opaque(r) {
		return false
	}
	headers := r.Header.Get("Access-Control-Request-Headers")
	if !validMethod(method) || len(headers) > 1024 || strings.ContainsFunc(headers, func(c rune) bool { return !isToken(c) && c != ',' && c != ' ' }) {
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	h := w.Header()
	allowOpaque(h)
	h.Set("Access-Control-Allow-Methods", method)
	if headers != "" {
		h.Set("Access-Control-Allow-Headers", headers)
	}
	h.Set("Access-Control-Max-Age", "600")
	h.Add("Vary", "Access-Control-Request-Method, Access-Control-Request-Headers")
	w.WriteHeader(http.StatusNoContent)
	return true
}

func validMethod(m string) bool {
	return m != "" && len(m) <= 20 && m != http.MethodConnect && m != http.MethodTrace &&
		!strings.ContainsFunc(m, func(c rune) bool { return c < 'A' || c > 'Z' })
}

// isToken reports a character of an HTTP header name.
func isToken(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)
}

// relocate maps a Location sent by the pod's server into the forward. from is
// the URL that was asked of the pod, prefix the path of the forward
// ("<base>/_pf/<token>"). A redirect to the pod's own server, relative or
// absolute, is put under prefix. It reports false for a value that must be
// dropped, and foreign for one to another host: that one is never sent as a
// redirect, which would make the link an open redirect on k9w's host, but the
// caller shows it on a page of its own (interstitial).
func relocate(loc string, from *url.URL, prefix string, port int, aliases []string) (to string, ok, foreign bool) {
	u, err := url.Parse(loc)
	if err != nil {
		return "", false, false
	}
	switch u.Scheme {
	case "", "http", "https":
	case "mailto":
		return loc, true, false
	default:
		return "", false, false
	}
	if u.Host != "" && !ownHost(u, port, aliases) {
		return loc, false, true
	}
	if u.Opaque != "" {
		return "", false, false
	}
	abs := from.ResolveReference(u)
	out := prefix + withoutDotSegments(abs.EscapedPath())
	if abs.RawQuery != "" || abs.ForceQuery {
		out += "?" + abs.RawQuery
	}
	if abs.Fragment != "" {
		out += "#" + abs.EscapedFragment()
	}
	return out, true, false
}

// ownHost reports that u names the pod's server: the host k9w sends (localhost),
// a loopback address or an alias, with the forwarded port or none.
func ownHost(u *url.URL, port int, aliases []string) bool {
	if p := u.Port(); p != "" && p != strconv.Itoa(port) {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" {
		return true
	}
	for _, a := range aliases {
		if a != "" && h == strings.ToLower(a) {
			return true
		}
	}
	return false
}

// withoutDotSegments removes "." and ".." segments, written plainly or as %2e:
// a browser resolves both, and they must not climb out of the forward.
func withoutDotSegments(p string) string {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	out := make([]string, 0, len(parts))
	for i, s := range parts {
		d := strings.ReplaceAll(strings.ToLower(s), "%2e", ".")
		if d != "." && d != ".." {
			out = append(out, s)
			continue
		}
		if d == ".." && len(out) > 0 {
			out = out[:len(out)-1]
		}
		if i == len(parts)-1 {
			out = append(out, "")
		}
	}
	return "/" + strings.Join(out, "/")
}
