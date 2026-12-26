package secscan

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type ingressBackend struct {
	Service *struct {
		Name string
		Port struct {
			Name   string
			Number int
		}
	}
}

type ingress struct {
	Metadata metadata
	Spec     struct {
		DefaultBackend *ingressBackend
		Rules          []struct {
			Host string
			HTTP *struct {
				Paths []struct {
					Path, PathType string
					Backend        ingressBackend
				}
			}
		}
	}
}

type gatewayBackend struct {
	Group, Kind, Name, Namespace string
	Port                         int
	Weight                       *int
	Filters                      []jsonFilter
}

type jsonFilter struct {
	Type       string
	URLRewrite *struct {
		Hostname string
		Path     *struct{ Type, ReplaceFullPath, ReplacePrefixMatch string }
	}
}

type httpRoute struct {
	Metadata metadata
	Spec     struct {
		ParentRefs []struct{ Group, Kind, Name string }
		Rules      []struct {
			Matches []struct {
				Path                 *struct{ Type, Value string }
				Headers, QueryParams []struct{}
				Method               string
			}
			Filters     []jsonFilter
			BackendRefs []gatewayBackend
		}
	}
	Status struct {
		Parents []struct {
			ParentRef  struct{ Group, Kind, Name string }
			Conditions []struct{ Type, Status string }
		}
	}
}

type pathMatch struct {
	prefix, template string
	exact            bool
	regex            *regexp.Regexp
}

func (m pathMatch) matches(p string) bool {
	if m.regex != nil {
		return m.regex.MatchString(p)
	}
	if m.exact {
		return p == m.prefix
	}
	return m.prefix == "" || m.prefix == "/" || p == m.prefix || strings.HasPrefix(p, m.prefix+"/")
}

var pathVariable = regexp.MustCompile(`^\{([a-zA-Z][a-zA-Z0-9_]*)\}$`)
var templateVariable = regexp.MustCompile(`\{([a-zA-Z][a-zA-Z0-9_]*)\}`)

func gatewayPath(p string) (pathMatch, bool) {
	if strings.HasSuffix(p, "/**") {
		base := strings.TrimSuffix(p, "/**")
		if safePrefix(base) {
			return pathMatch{prefix: base}, true
		}
	}
	if safePath(p) {
		return pathMatch{prefix: p, exact: true}, true
	}
	if !strings.HasPrefix(p, "/") || len(p) > 256 {
		return pathMatch{}, false
	}
	segments := strings.Split(p[1:], "/")
	var re strings.Builder
	re.WriteByte('^')
	var prefix string
	literal := true
	for n, s := range segments {
		re.WriteByte('/')
		switch {
		case s == "*" || s == "?":
			if s == "*" {
				re.WriteString("[^/]*")
			} else {
				re.WriteString("[^/]")
			}
			literal = false
		case s == "**" && n == len(segments)-1:
			re.WriteString(".*")
			literal = false
		case pathVariable.MatchString(s):
			group := pathVariable.FindStringSubmatch(s)[1]
			re.WriteString("(?P<" + group + ">[^/]+)")
			literal = false
		case safePrefix("/"+s) && s != "":
			re.WriteString(regexp.QuoteMeta(s))
			if literal {
				prefix += "/" + s
			}
		default:
			return pathMatch{}, false
		}
	}
	re.WriteByte('$')
	compiled, err := regexp.Compile(re.String())
	return pathMatch{prefix: prefix, regex: compiled, template: p}, err == nil
}

func substitutePath(template string, re *regexp.Regexp, path string) (string, bool) {
	if re == nil {
		return "", false
	}
	matches := re.FindStringSubmatch(path)
	if matches == nil {
		return "", false
	}
	ok := true
	result := templateVariable.ReplaceAllStringFunc(template, func(token string) string {
		idx := re.SubexpIndex(token[1 : len(token)-1])
		if idx < 0 {
			ok = false
			return ""
		}
		return matches[idx]
	})
	return result, ok && routablePath(result)
}

type pathChange struct {
	strip            int
	add, remove, set string
	regex            *regexp.Regexp
	replacement      string
	setTemplate      string
}

func (c pathChange) forward(p string) (string, bool) {
	switch {
	case c.regex != nil:
		return c.regex.ReplaceAllString(p, c.replacement), true
	case c.set != "":
		return c.set, true
	case c.strip != 0:
		fields := strings.Split(strings.TrimPrefix(p, "/"), "/")
		if len(fields) < c.strip {
			return "", false
		}
		return "/" + strings.Join(fields[c.strip:], "/"), true
	case c.remove != "":
		if !(pathMatch{prefix: c.remove}).matches(p) {
			return "", false
		}
		p = strings.TrimPrefix(p, c.remove)
		if p == "" {
			p = "/"
		}
	}
	return c.add + p, true
}

func (c pathChange) backwards(in, prefix string) (string, bool) {
	var p string
	switch {
	case c.regex != nil:
		return c.regexInverse(in)
	case c.set != "":
		if in != c.set || prefix == "" {
			return "", false
		}
		return prefix, true
	case c.strip != 0:
		pieces := strings.Split(strings.TrimPrefix(prefix, "/"), "/")
		if prefix == "" || len(pieces) < c.strip {
			return "", false
		}
		p = "/" + strings.Join(pieces[:c.strip], "/") + in
	default:
		p = in
		if c.add != "" {
			if !(pathMatch{prefix: c.add}).matches(in) {
				return "", false
			}
			p = strings.TrimPrefix(in, c.add)
			if p == "" {
				p = "/"
			}
		}
		p = c.remove + p
	}
	return p, true
}

func regexChange(pattern, replacement string, insensitive bool) (pathChange, bool) {
	if pattern == "" || replacement == "" || len(pattern) > 512 || len(replacement) > 512 {
		return pathChange{}, false
	}
	if insensitive {
		pattern = "(?i)^" + strings.TrimPrefix(pattern, "^")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return pathChange{}, false
	}
	replacement = strings.ReplaceAll(replacement, `$\{`, "${")
	literal := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(pattern, "(?i)"), "^"), "$")
	if replacementGroup.MatchString(replacement) {
		if len(pathCapture.FindAllString(literal, -1)) != re.NumSubexp() {
			return pathChange{}, false
		}
	} else if !routablePath(literal) {
		return pathChange{}, false
	}
	return pathChange{regex: re, replacement: replacement}, true
}

var replacementGroup = regexp.MustCompile(`\$([0-9]+|\{[[:alnum:]_]+\})`)
var pathCapture = regexp.MustCompile(`\(\?(?:P)?<[a-zA-Z][a-zA-Z0-9_]*>\.\*\)|\(\.\*\)|\(\.\+\)|\(/\|\$\)`)

// regexInverse handles the usual single-tail rewrites. Round trip through
// the real expression before treating any calculated path as reachable.
func (c pathChange) regexInverse(in string) (string, bool) {
	m := replacementGroup.FindStringSubmatchIndex(c.replacement)
	pattern := strings.TrimPrefix(strings.TrimPrefix(c.regex.String(), "(?i)"), "^")
	pattern = strings.TrimSuffix(pattern, "$")
	if m == nil {
		if c.replacement == in && safePath(pattern) && c.regex.MatchString(pattern) {
			return pattern, true
		}
		return "", false
	}
	before, after := c.replacement[:m[0]], c.replacement[m[1]:]
	if !strings.HasPrefix(in, before) || !strings.HasSuffix(in, after) || len(in) < len(before)+len(after) {
		return "", false
	}
	tail := in[len(before) : len(in)-len(after)]
	group := strings.Trim(c.replacement[m[2]:m[3]], "{}")
	n, err := strconv.Atoi(group)
	if err != nil {
		n = c.regex.SubexpIndex(group)
	}
	matches := pathCapture.FindAllStringIndex(pattern, -1)
	if n < 1 || n > len(matches) || len(matches) != c.regex.NumSubexp() {
		return "", false
	}
	var result strings.Builder
	pos := 0
	for idx, span := range matches {
		result.WriteString(pattern[pos:span[0]])
		if idx+1 == n {
			result.WriteString(tail)
		} else if pattern[span[0]:span[1]] == "(/|$)" {
			result.WriteByte('/')
		} else {
			return "", false
		}
		pos = span[1]
	}
	result.WriteString(pattern[pos:])
	p := result.String()
	return p, routablePath(p) && c.regex.MatchString(p) && c.regex.ReplaceAllString(p, c.replacement) == in
}

type edge struct {
	from                       numberedService // zero for an external edge
	ref                        ObjectRef
	match                      pathMatch
	changes                    []pathChange
	possible, unknownPath, tls bool
	snippets                   []string
	siblings                   []pathMatch
}

type exposureGraph struct {
	services map[namespaced]service
	edges    map[numberedService][]edge
}

type reach struct {
	exposure Exposure
	path     string
	via      []ObjectRef
	evidence []string
}

func buildExposure(i *inventory, springs map[ObjectRef][]springConfig) exposureGraph {
	g := exposureGraph{i.services, make(map[numberedService][]edge)}
	for _, ing := range i.ingresses {
		g.addIngress(ing, &i.gaps)
	}
	for _, route := range i.httpRoutes {
		g.addHTTPRoute(route, &i.gaps)
	}
	for svc, targets := range i.backends {
		seen := make(map[ObjectRef]bool)
		for _, b := range targets.groups {
			if seen[b.workload] {
				continue
			}
			seen[b.workload] = true
			for _, cfg := range springs[b.workload] {
				for _, route := range cfg.routes {
					ports := g.destPorts(route.to)
					if len(ports) == 0 {
						ref := b.workload
						appendGap(&i.gaps, CategoryEndpoint, "gateway_backend_missing", "A gateway backend could not be matched to a Service port.", &ref)
					}
					matches := route.paths
					if len(matches) == 0 {
						matches = []pathMatch{{}}
					}
					for _, dest := range ports {
						for _, m := range matches {
							g.edges[dest] = append(g.edges[dest], edge{from: svc, match: m, changes: route.filters,
								possible:    route.uncertain || cfg.unknown || len(ports) > 1,
								unknownPath: route.uncertain || cfg.unknown, tls: route.tls})
						}
					}
				}
			}
		}
	}
	return g
}

func (g exposureGraph) destPorts(key numberedService) []numberedService {
	var result []numberedService
	for _, p := range g.services[key.namespaced].Spec.Ports {
		if isTCP(p.Protocol) && (key.port == 0 || key.port == p.Port) {
			result = append(result, numberedService{key.namespaced, p.Port})
		}
	}
	return result
}

func (g exposureGraph) addIngress(ing ingress, gaps *[]Gap) {
	ref := object("networking.k8s.io", "Ingress", ing.Metadata)
	ann := ing.Metadata.Annotations
	const nginx = "nginx.ingress.kubernetes.io/"
	rewrite := ann[nginx+"rewrite-target"]
	useRegex := strings.EqualFold(ann[nginx+"use-regex"], "true") || rewrite != ""
	snippets := []string{ann[nginx+"server-snippet"], ann[nginx+"configuration-snippet"]}
	invalid := false
	add := func(b ingressBackend, e edge) {
		if b.Service == nil {
			invalid = true
			return
		}
		service := namespaced{ref.Namespace, b.Service.Name}
		for _, p := range g.services[service].Spec.Ports {
			if isTCP(p.Protocol) && ((b.Service.Port.Number != 0 && p.Port == b.Service.Port.Number) ||
				(b.Service.Port.Name != "" && p.Name == b.Service.Port.Name)) {
				key := numberedService{service, p.Port}
				g.edges[key] = append(g.edges[key], e)
				return
			}
		}
		invalid = true
	}
	var allMatches []pathMatch
	for _, rule := range ing.Spec.Rules {
		if rule.HTTP == nil {
			continue
		}
		var matches []pathMatch
		for _, p := range rule.HTTP.Paths {
			m, ok := ingressPath(p.Path, p.PathType, useRegex)
			if ok {
				matches = append(matches, m)
			}
		}
		allMatches = append(allMatches, matches...)
		for _, p := range rule.HTTP.Paths {
			m, ok := ingressPath(p.Path, p.PathType, useRegex)
			e := edge{ref: ref, match: m, snippets: snippets, unknownPath: !ok, possible: !ok}
			for _, other := range matches {
				if other != m && (len(other.prefix) > len(m.prefix) || (other.prefix == m.prefix && other.exact && !m.exact)) {
					e.siblings = append(e.siblings, other)
				}
			}
			if rewrite != "" {
				var change pathChange
				if strings.Contains(rewrite, "$") {
					change, ok = regexChange(p.Path, rewrite, true)
				} else {
					change, ok = pathChange{set: rewrite}, safePath(rewrite)
				}
				if ok {
					e.changes = []pathChange{change}
				} else {
					e.unknownPath, e.possible = true, true
				}
			}
			invalid = invalid || e.unknownPath
			add(p.Backend, e)
		}
	}
	if ing.Spec.DefaultBackend != nil {
		add(*ing.Spec.DefaultBackend, edge{ref: ref, snippets: snippets, siblings: allMatches})
	}
	if invalid {
		appendGap(gaps, CategoryEndpoint, "ingress_path_unknown", "An Ingress backend or path could not be resolved.", &ref)
	}
}

func ingressPath(p, kind string, regex bool) (pathMatch, bool) {
	if p == "" {
		p = "/"
	}
	if regex {
		if len(p) > 512 {
			return pathMatch{}, false
		}
		re, err := regexp.Compile("(?i)^" + strings.TrimPrefix(p, "^"))
		literal := strings.TrimSuffix(reLiteral(p), "/")
		return pathMatch{prefix: literal, regex: re}, err == nil
	}
	if kind == "Exact" {
		return pathMatch{prefix: p, exact: true}, routablePath(p)
	}
	p = strings.TrimSuffix(p, "/")
	return pathMatch{prefix: p}, safePrefix(p) && (kind == "Prefix" || kind == "Exact" || kind == "ImplementationSpecific" || kind == "")
}

func reLiteral(p string) string {
	n := strings.IndexAny(p, "$()*+?[\\{|")
	if n >= 0 {
		return p[:n]
	}
	return p
}

func (g exposureGraph) addHTTPRoute(route httpRoute, gaps *[]Gap) {
	ref := object("gateway.networking.k8s.io", "HTTPRoute", route.Metadata)
	published := false
	hasGateway := false
	for _, parent := range route.Spec.ParentRefs {
		if parent.Kind == "" || parent.Kind == "Gateway" {
			hasGateway = true
		}
	}
	if !hasGateway {
		return
	}
	for _, p := range route.Status.Parents {
		if p.ParentRef.Kind != "" && p.ParentRef.Kind != "Gateway" {
			continue
		}
		accepted, resolved := false, true
		for _, c := range p.Conditions {
			if c.Type == "Accepted" {
				accepted = c.Status == "True"
			}
			if c.Type == "ResolvedRefs" {
				resolved = c.Status == "True"
			}
		}
		published = published || (accepted && resolved)
	}
	unknown := !published
	for _, r := range route.Spec.Rules {
		var candidates []edge
		for _, match := range r.Matches {
			e := edge{ref: ref, possible: !published || len(match.Headers) > 0 || len(match.QueryParams) > 0 ||
				(match.Method != "" && match.Method != "GET")}
			if match.Path != nil {
				p := match.Path
				var ok bool
				switch p.Type {
				case "", "PathPrefix", "Exact":
					kind := "Prefix"
					if p.Type == "Exact" {
						kind = "Exact"
					}
					e.match, ok = ingressPath(p.Value, kind, false)
				case "RegularExpression":
					e.match, ok = ingressPath(p.Value, "", true)
				}
				e.possible = e.possible || !ok
				e.unknownPath = !ok
			}
			candidates = append(candidates, e)
		}
		if len(candidates) == 0 {
			candidates = []edge{{ref: ref, possible: !published}}
		}
		for _, b := range r.BackendRefs {
			if b.Weight != nil && *b.Weight == 0 {
				continue
			}
			if (b.Kind != "" && b.Kind != "Service") || b.Group != "" {
				unknown = true
				continue
			}
			ns := b.Namespace
			if ns == "" {
				ns = ref.Namespace
			}
			dest := g.destPorts(numberedService{namespaced{ns, b.Name}, b.Port})
			if len(dest) != 1 {
				unknown = true
				continue
			}
			for _, e := range candidates {
				filters := append(slices.Clone(r.Filters), b.Filters...)
				skip := false
				for _, f := range filters {
					switch f.Type {
					case "RequestRedirect":
						skip = true
					case "RequestHeaderModifier", "ResponseHeaderModifier", "RequestMirror", "CORS":
					case "URLRewrite":
						if f.URLRewrite != nil && f.URLRewrite.Path != nil {
							p := f.URLRewrite.Path
							switch p.Type {
							case "ReplaceFullPath":
								if safePath(p.ReplaceFullPath) {
									e.changes = append(e.changes, pathChange{set: p.ReplaceFullPath})
									continue
								}
							case "ReplacePrefixMatch":
								if safePath(p.ReplacePrefixMatch) {
									e.changes = append(e.changes, pathChange{remove: e.match.prefix, add: strings.TrimSuffix(p.ReplacePrefixMatch, "/")})
									continue
								}
							}
							e.unknownPath = true
						}
					default:
						e.unknownPath = true
					}
				}
				if skip {
					continue
				}
				unknown = unknown || e.unknownPath
				e.possible = e.possible || e.unknownPath
				g.edges[dest[0]] = append(g.edges[dest[0]], e)
			}
		}
	}
	if unknown {
		appendGap(gaps, CategoryEndpoint, "httproute_incomplete", "An HTTPRoute has no confirmed Gateway attachment or uses an unsupported backend, match, or filter.", &ref)
	}
}

func (g exposureGraph) exposure(key numberedService, p string) reach {
	return g.trace(key, p, make(map[numberedService]bool), 0)
}

func (g exposureGraph) trace(key numberedService, p string, seen map[numberedService]bool, depth int) reach {
	svc := g.services[key.namespaced]
	best := reach{exposure: ExposureCluster, via: []ObjectRef{svc.ref()}}
	if seen[key] || depth >= 8 {
		return best
	}
	if svc.Spec.Type == "NodePort" || svc.Spec.Type == "LoadBalancer" {
		return reach{ExposurePublic, p, []ObjectRef{svc.ref()}, nil}
	}
	seen[key] = true
	defer delete(seen, key)
	for _, e := range g.edges[key] {
		out, ok := e.publicPath(p)
		if !ok && !e.unknownPath {
			continue
		}
		next := reach{ExposurePublic, out, []ObjectRef{e.ref}, nil}
		if e.from.name != "" {
			next = g.trace(e.from, out, seen, depth+1)
			if next.exposure == ExposureCluster {
				continue
			}
		}
		if !ok || e.possible {
			next.exposure = ExposurePossible
			if !ok {
				next.path = ""
			}
		}
		for _, snippet := range e.snippets {
			if out != "" && snippetMentions(snippet, out, p) {
				next.exposure = ExposurePossible
				next.evidence = append(next.evidence, "An Ingress snippet mentions this path and may block it.")
				break
			}
		}
		next.via = append(next.via, svc.ref())
		if exposureRank(next.exposure) > exposureRank(best.exposure) ||
			(next.exposure == best.exposure && next.path != "" && (best.path == "" || next.path < best.path)) {
			best = next
		}
	}
	return best
}

var snippetPath = regexp.MustCompile(`/[A-Za-z0-9_./~-]+`)

func snippetMentions(snippet string, paths ...string) bool {
	for _, literal := range snippetPath.FindAllString(snippet, -1) {
		literal = strings.TrimSuffix(literal, "/")
		if literal == "" {
			continue
		}
		for _, p := range paths {
			if (pathMatch{prefix: literal}).matches(p) {
				return true
			}
		}
	}
	return false
}

func (e edge) publicPath(p string) (string, bool) {
	if p == "" {
		return "", true
	} // Reachability of the Service as a whole.
	out := p
	for n := len(e.changes) - 1; n >= 0; n-- {
		var ok bool
		change := e.changes[n]
		if change.setTemplate != "" {
			route, _ := gatewayPath(change.setTemplate)
			out, ok = substitutePath(e.match.template, route.regex, out)
		} else {
			out, ok = change.backwards(out, e.match.prefix)
		}
		if !ok {
			return "", false
		}
	}
	if !routablePath(out) || !e.match.matches(out) {
		return "", false
	}
	for _, sibling := range e.siblings {
		if sibling.matches(out) {
			return "", false
		}
	}
	forward := out
	for _, change := range e.changes {
		var ok bool
		if change.setTemplate != "" {
			forward, ok = substitutePath(change.setTemplate, e.match.regex, out)
		} else {
			forward, ok = change.forward(forward)
		}
		if !ok {
			return "", false
		}
	}
	return out, forward == p
}

func (g exposureGraph) usesTLS(svc numberedService) bool {
	for _, edge := range g.edges[svc] {
		if edge.tls {
			return true
		}
	}
	return false
}

func (g exposureGraph) prefixes(svc numberedService) []string {
	var out []string
	for _, e := range g.edges[svc] {
		if e.unknownPath || e.match.exact {
			continue
		}
		p := e.match.prefix + "/"
		for _, c := range e.changes {
			var ok bool
			p, ok = c.forward(p)
			if !ok {
				break
			}
		}
		p = strings.TrimSuffix(p, "/")
		if safePrefix(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}
