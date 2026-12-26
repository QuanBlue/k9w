package secscan

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	gatewayOld = "spring.cloud.gateway."
	gatewayNew = gatewayOld + "server.webflux."
)

type springConfig struct {
	container        container
	containerCount   int
	properties       map[string]string
	routes           []gatewayRoute
	gateway, unknown bool
}

type gatewayRoute struct {
	to             numberedService
	paths          []pathMatch
	filters        []pathChange
	uncertain, tls bool
}

type springEnv struct {
	values          map[string]string
	unknown         map[string]bool
	unknownPrefixes []string
}

func envFor(c container, configs map[string]*configMap) springEnv {
	env := springEnv{values: make(map[string]string), unknown: make(map[string]bool)}
	for _, s := range c.EnvFrom {
		if s.SecretRef != nil {
			env.unknownPrefixes = append(env.unknownPrefixes, s.Prefix)
			for k := range env.values {
				if strings.HasPrefix(k, s.Prefix) {
					delete(env.values, k)
				}
			}
		}
		if s.ConfigMapRef != nil {
			if cm := configs[s.ConfigMapRef.Name]; cm != nil {
				for k, v := range cm.Data {
					env.values[s.Prefix+k] = v
				}
			} else {
				env.unknownPrefixes = append(env.unknownPrefixes, s.Prefix)
			}
		}
	}
	for _, e := range c.Env {
		delete(env.values, e.Name)
		delete(env.unknown, e.Name)
		if e.ValueFrom == nil {
			env.values[e.Name] = e.Value
			continue
		}
		if r := e.ValueFrom.ConfigMapKeyRef; r != nil {
			if cm := configs[r.Name]; cm != nil {
				if v, ok := cm.Data[r.Key]; ok {
					env.values[e.Name] = v
					continue
				}
			}
		}
		env.unknown[e.Name] = true
	}
	return env
}

type springDocument struct {
	fileProfile string
	values      map[string]string
}

func parseSpring(c container, configs map[string]*configMap, files map[string]bool, ns string) springConfig {
	env := envFor(c, configs)
	result := springConfig{properties: make(map[string]string)}
	var docs []springDocument
	for _, name := range slices.Sorted(maps.Keys(files)) {
		cm := configs[name]
		if cm == nil {
			continue
		}
		for _, file := range slices.Sorted(maps.Keys(cm.Data)) {
			ext := path.Ext(file)
			base := strings.TrimSuffix(file, ext)
			if (base != "application" && !strings.HasPrefix(base, "application-")) ||
				(ext != ".yml" && ext != ".yaml" && ext != ".properties") {
				continue
			}
			profile := strings.TrimPrefix(strings.TrimPrefix(base, "application"), "-")
			values, ok := parseSpringFile(ext, cm.Data[file])
			if !ok {
				result.unknown = true
			}
			for _, v := range values {
				docs = append(docs, springDocument{profile, v})
			}
		}
	}

	overrides := make(map[string]string)
	for _, key := range slices.Sorted(maps.Keys(env.values)) {
		if strings.HasPrefix(key, "SPRING_") || strings.HasPrefix(key, "SERVER_") || strings.HasPrefix(key, "MANAGEMENT_") {
			overrides[springKey(key)] = env.values[key]
		}
	}
	if cjson := env.values["SPRING_APPLICATION_JSON"]; cjson != "" {
		var mapping map[string]any
		if json.Unmarshal([]byte(cjson), &mapping) != nil {
			result.unknown = true
		} else {
			values := make(map[string]string)
			flattenSpring("", mapping, values)
			overlaySpring(overrides, values)
		}
	}
	profiles := make(map[string]bool)
	active := "default"
	for _, doc := range docs {
		if doc.fileProfile == "" && doc.values["spring.config.activate.onprofile"] == "" && doc.values["spring.profiles"] == "" {
			if p := doc.values["spring.profiles.active"]; p != "" {
				active = p
			}
		}
	}
	if p := overrides["spring.profiles.active"]; p != "" {
		active = p
	}
	if p, ok := expandSpring(active, env); ok {
		for _, v := range strings.Split(p, ",") {
			profiles[strings.TrimSpace(v)] = true
		}
	} else {
		result.unknown = true
	}

	// Spring loads profile files after the base files and replaces lists when
	// a source with higher precedence declares that list.
	for _, profileSpecific := range []bool{false, true} {
		for _, doc := range docs {
			if (doc.fileProfile != "") != profileSpecific || (profileSpecific && !profiles[doc.fileProfile]) {
				continue
			}
			expr := doc.values["spring.config.activate.onprofile"]
			if expr == "" {
				expr = doc.values["spring.profiles"]
			}
			match, known := profileMatch(expr, profiles)
			if !known {
				result.unknown = true
			}
			if match {
				overlaySpring(result.properties, doc.values)
			}
		}
	}
	overlaySpring(result.properties, overrides)
	for k, v := range result.properties {
		resolved, ok := expandSpring(v, env)
		if ok {
			result.properties[k] = resolved
		}
		if !ok && (strings.HasPrefix(k, gatewayOld) || strings.HasPrefix(k, "management.") || strings.Contains(k, "basepath") || strings.Contains(k, "contextpath")) {
			result.unknown = true
		}
	}
	for _, prefix := range []string{gatewayNew, gatewayOld} {
		for k := range result.properties {
			if strings.HasPrefix(k, prefix) && (prefix != gatewayOld || !strings.HasPrefix(k, gatewayNew)) {
				result.gateway = true
				if strings.HasPrefix(k, prefix+"defaultfilters.") || strings.HasPrefix(k, prefix+"discovery.locator.") ||
					strings.HasPrefix(k, prefix+"routedefinition") {
					if result.properties[k] != "false" {
						result.unknown = true
					}
				}
			}
		}
		routes, invalid := parseRouteList(result.properties, prefix+"routes.", ns)
		result.routes = append(result.routes, routes...)
		result.unknown = result.unknown || invalid
	}
	for _, key := range []string{"spring.config.import", "spring.config.location", "spring.config.additionallocation"} {
		if result.properties[key] != "" {
			result.unknown = true
		}
	}
	return result
}

func parseSpringFile(ext, value string) ([]map[string]string, bool) {
	if ext == ".properties" {
		docs := []map[string]string{{}}
		scanner := bufio.NewScanner(strings.NewReader(value))
		scanner.Buffer(make([]byte, 4096), 1<<20)
		var pending string
		valid := true
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if pending == "" {
				if line == "#---" || line == "!---" {
					docs = append(docs, map[string]string{})
					continue
				}
				if line == "" || line[0] == '#' || line[0] == '!' {
					continue
				}
			}
			line = pending + line
			if n := len(line) - len(strings.TrimRight(line, "\\")); n%2 == 1 {
				pending = line[:len(line)-1]
				continue
			}
			pending = ""
			idx := strings.IndexAny(line, "=: \t")
			if idx < 0 {
				continue
			}
			key := springKey(line[:idx])
			v := strings.TrimLeft(line[idx:], " \t")
			if v != "" && (v[0] == '=' || v[0] == ':') {
				v = strings.TrimLeft(v[1:], " \t")
			}
			value, ok := propertyValue(v)
			valid = valid && ok
			docs[len(docs)-1][key] = value
		}
		return docs, valid && scanner.Err() == nil && pending == ""
	}
	var docs []map[string]string
	dec := yaml.NewDecoder(strings.NewReader(value))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs, true
		}
		if err != nil {
			return docs, false
		}
		out := make(map[string]string)
		flattenSpring("", doc, out)
		docs = append(docs, out)
	}
}

func propertyValue(v string) (string, bool) {
	var b strings.Builder
	for pos := 0; pos < len(v); pos++ {
		ch := v[pos]
		if ch == '\\' {
			pos++
			if pos == len(v) {
				return v, false
			}
			ch = v[pos]
			switch ch {
			case 'u':
				if pos+4 >= len(v) {
					return v, false
				}
				n, err := strconv.ParseUint(v[pos+1:pos+5], 16, 16)
				if err != nil {
					return v, false
				}
				b.WriteRune(rune(n))
				pos += 4
				continue
			case 't':
				ch = '\t'
			case 'n':
				ch = '\n'
			case 'r':
				ch = '\r'
			case 'f':
				ch = '\f'
			}
		}
		b.WriteByte(ch)
	}
	return b.String(), true
}

func springKey(key string) string {
	key = strings.ToLower(key)
	key = strings.NewReplacer("_", ".", "[", ".", "]", "", "-", "").Replace(key)
	return strings.NewReplacer(".context.path", ".contextpath", ".base.path", ".basepath",
		".default.filters", ".defaultfilters", ".server.web.flux.", ".server.webflux.").Replace(key)
}

func flattenSpring(prefix string, v any, out map[string]string) {
	switch node := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(node)) {
			child := node[key]
			flattenSpring(prefix+springKey(key)+".", child, out)
		}
	case []any:
		for idx, child := range node {
			flattenSpring(prefix+strconv.Itoa(idx)+".", child, out)
		}
	default:
		k := strings.TrimSuffix(prefix, ".")
		switch s := node.(type) {
		case string:
			out[k] = s
		case int:
			out[k] = strconv.Itoa(s)
		case float64:
			out[k] = strconv.FormatFloat(s, 'f', -1, 64)
		case bool:
			out[k] = strconv.FormatBool(s)
		}
	}
}

func overlaySpring(dst, src map[string]string) {
	for _, prefix := range []string{gatewayOld + "routes.", gatewayNew + "routes."} {
		for k := range src {
			if strings.HasPrefix(k, prefix) {
				for old := range dst {
					if strings.HasPrefix(old, prefix) {
						delete(dst, old)
					}
				}
				break
			}
		}
	}
	maps.Copy(dst, src)
}

func profileMatch(expr string, profiles map[string]bool) (bool, bool) {
	if expr == "" {
		return true, true
	}
	expr = strings.ReplaceAll(strings.ReplaceAll(expr, ",", "|"), " ", "")
	if strings.ContainsAny(expr, "()") || (strings.Contains(expr, "&") && strings.Contains(expr, "|")) {
		return false, false
	}
	all := strings.Contains(expr, "&")
	for _, term := range strings.FieldsFunc(expr, func(r rune) bool { return r == '|' || r == '&' }) {
		want := !strings.HasPrefix(term, "!")
		p := strings.TrimPrefix(term, "!")
		if p == "" {
			return false, false
		}
		match := profiles[p] == want
		if all != match {
			return match, true
		}
	}
	return all, true
}

var placeholder = regexp.MustCompile(`\$\{([^{}:]+)(?::([^{}]*))?\}`)

func expandSpring(s string, env springEnv) (string, bool) {
	const escaped = "\x00spring-rewrite\x00"
	s = strings.ReplaceAll(s, `$\{`, escaped)
	for step := 0; step < 8; step++ {
		before := s
		s = placeholder.ReplaceAllStringFunc(s, func(m string) string {
			parts := placeholder.FindStringSubmatch(m)
			if v, ok := env.values[parts[1]]; ok {
				return v
			}
			if env.unknown[parts[1]] || slices.ContainsFunc(env.unknownPrefixes, func(prefix string) bool {
				return strings.HasPrefix(parts[1], prefix)
			}) {
				return m
			}
			if strings.Contains(m, ":") {
				return parts[2]
			}
			return m
		})
		if s == before || len(s) > 1<<20 {
			break
		}
	}
	ok := !strings.Contains(s, "${") && !strings.Contains(s, "$(")
	return strings.ReplaceAll(s, escaped, "${"), ok
}

func parseRouteList(values map[string]string, prefix, ns string) ([]gatewayRoute, bool) {
	groups, invalid := indexed(values, prefix)
	var routes []gatewayRoute
	for _, idx := range slices.Sorted(maps.Keys(groups)) {
		v := groups[idx]
		dest, ok := routeService(v["uri"], ns)
		if !ok {
			invalid = true
			continue
		}
		r := gatewayRoute{to: dest, tls: strings.HasPrefix(v["uri"], "https://")}
		predicates, bad := indexed(v, "predicates.")
		r.uncertain = bad
		for _, predicate := range predicates {
			name, args := springArgs(predicate)
			if name != "Path" || len(r.paths) > 0 || len(args) == 0 {
				r.uncertain = true
				continue
			}
			for _, p := range args {
				if p == "true" || p == "false" {
					continue
				} // matchTrailingSlash
				if m, ok := gatewayPath(p); ok {
					r.paths = append(r.paths, m)
				} else {
					r.uncertain = true
				}
			}
		}
		filters, bad := indexed(v, "filters.")
		r.uncertain = r.uncertain || bad || len(r.paths) == 0
		for _, n := range slices.Sorted(maps.Keys(filters)) {
			m := filters[n]
			name, args := springArgs(m)
			if change, ok := springFilter(name, args, m); ok {
				for _, match := range r.paths {
					if change.strip > 0 && strings.Count(match.prefix, "/") < change.strip ||
						change.setTemplate != "" && !usableTemplate(match, change.setTemplate) {
						r.uncertain = true
					}
				}
				r.filters = append(r.filters, change)
			} else {
				r.uncertain = true
			}
		}
		invalid = invalid || r.uncertain
		routes = append(routes, r)
	}
	return routes, invalid
}

func indexed(values map[string]string, prefix string) (map[int]map[string]string, bool) {
	groups := make(map[int]map[string]string)
	bad := false
	for k, v := range values {
		rest, ok := strings.CutPrefix(k, prefix)
		if !ok {
			continue
		}
		n, key, _ := strings.Cut(rest, ".")
		idx, err := strconv.Atoi(n)
		if err != nil || idx < 0 {
			bad = true
			continue
		}
		if groups[idx] == nil {
			groups[idx] = make(map[string]string)
		}
		groups[idx][key] = v
	}
	return groups, bad
}

func springArgs(values map[string]string) (string, []string) {
	if shortcut := values[""]; shortcut != "" {
		name, raw, _ := strings.Cut(shortcut, "=")
		args := strings.Split(raw, ",")
		for n := range args {
			args[n] = strings.TrimSpace(args[n])
		}
		return strings.TrimSpace(name), args
	}
	name := values["name"]
	var args []string
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if strings.HasPrefix(k, "args.pattern") || strings.HasPrefix(k, "args.genkey.") || strings.HasPrefix(k, "args..genkey.") {
			for _, v := range strings.Split(values[k], ",") {
				args = append(args, strings.TrimSpace(v))
			}
		}
	}
	return name, args
}

func springFilter(name string, args []string, values map[string]string) (pathChange, bool) {
	arg := func(n int, k string) string {
		if value := values["args."+k]; value != "" {
			return value
		}
		if len(args) > n {
			return args[n]
		}
		return ""
	}
	switch name {
	case "StripPrefix":
		n, err := strconv.Atoi(arg(0, "parts"))
		return pathChange{strip: n}, err == nil && n >= 0 && n <= 32
	case "PrefixPath":
		p := arg(0, "prefix")
		return pathChange{add: p}, safePath(p)
	case "SetPath":
		p := arg(0, "template")
		if safePath(p) {
			return pathChange{set: p}, true
		}
		match, ok := gatewayPath(p)
		return pathChange{setTemplate: p}, ok && templateVariable.MatchString(match.template)
	case "RewritePath":
		return regexChange(arg(0, "regexp"), arg(1, "replacement"), false)
	}
	return pathChange{}, false
}

func usableTemplate(match pathMatch, dest string) bool {
	if match.regex == nil || match.template == "" {
		return false
	}
	for _, v := range templateVariable.FindAllStringSubmatch(dest, -1) {
		if match.regex.SubexpIndex(v[1]) < 0 {
			return false
		}
	}
	return true
}

func routeService(raw, ns string) (numberedService, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return numberedService{}, false
	}
	port := 0
	switch u.Scheme {
	case "lb":
		if u.Port() != "" {
			return numberedService{}, false
		}
	case "http", "https":
		port = 80
		if u.Scheme == "https" {
			port = 443
		}
		if p := u.Port(); p != "" {
			port, _ = strconv.Atoi(p)
			if !validPort(port) {
				return numberedService{}, false
			}
		}
	default:
		return numberedService{}, false
	}
	parts := strings.Split(u.Hostname(), ".")
	if len(parts) > 1 {
		ns = parts[1]
	}
	if len(parts) > 2 && (parts[2] != "svc" || !dnsName(strings.Join(parts[2:], "."))) {
		return numberedService{}, false
	}
	if !dnsName(parts[0]) || !dnsName(ns) {
		return numberedService{}, false
	}
	return numberedService{namespaced{ns, parts[0]}, port}, true
}
