package kube

// Ported from k8s.io/kubectl/pkg/describe (core, networking, storage and
// RBAC describers), k8s.io/kubectl/pkg/util/{storage,rbac,resource} and
// k8s.io/component-helpers/resource, Copyright The Kubernetes Authors,
// Apache License 2.0.

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

var (
	gvrEndpointSlices = GVR{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}
	gvrServices       = GVR{Version: "v1", Resource: "services"}
	gvrLeases         = GVR{Group: "coordination.k8s.io", Version: "v1", Resource: "leases"}
	gvrResourceSlices = GVR{Group: "resource.k8s.io", Version: "v1", Resource: "resourceslices"}
	gvrResourceQuotas = GVR{Version: "v1", Resource: "resourcequotas"}
	gvrLimitRanges    = GVR{Version: "v1", Resource: "limitranges"}
)

// ---- ConfigMap, Secret ----

func (d *describer) configMap() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "\nData\n====\n")
	data := strMap(d.obj, "data")
	for _, k := range sortedKeys(data) {
		d.w(level0, "%s:\n----\n", k)
		d.w(level0, "%s\n", data[k])
		d.w(level0, "\n")
	}
	d.w(level0, "\nBinaryData\n====\n")
	bin := strMap(d.obj, "binaryData")
	for _, k := range sortedKeys(bin) {
		d.w(level0, "%s: %s bytes\n", k, strconv.Itoa(base64Len(bin[k])))
	}
	d.w(level0, "\n")
}

// base64Len is the decoded size of standard base64 text.
func base64Len(s string) int {
	n := len(s) / 4 * 3
	if strings.HasSuffix(s, "==") {
		n -= 2
	} else if strings.HasSuffix(s, "=") {
		n--
	}
	return n
}

// secret shows only the size of each value. kubectl prints a service
// account token in clear; k9w does not.
func (d *describer) secret() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "\nType:\t%s\n", str(d.obj, "type"))
	d.w(level0, "\nData\n====\n")
	for _, k := range sortedKeys(mapAt(d.obj, "data")) {
		n, ok := d.opts.secretSizes[k]
		if !ok || n < 0 {
			d.w(level0, "%s:\t%s\n", k, MaskedValue)
			continue
		}
		d.w(level0, "%s:\t%d bytes\n", k, n)
	}
}

// ---- Service, Endpoints, EndpointSlice, Ingress ----

func (d *describer) serviceSlices(name string) ([]Object, error) {
	var out []Object
	err := d.opts.src.list(gvrEndpointSlices, d.namespace(), Selectors{Label: "kubernetes.io/service-name=" + name}, func(o Object) {
		out = append(out, o)
	})
	return out, err
}

func (d *describer) service() {
	spec := mapAt(d.obj, "spec")
	slicesList, slicesErr := d.serviceSlices(d.name())
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Selector:\t%s\n", formatLabels(strMap(spec, "selector")))
	d.w(level0, "Type:\t%s\n", str(spec, "type"))
	if s := str(spec, "ipFamilyPolicy"); s != "" {
		d.w(level0, "IP Family Policy:\t%s\n", s)
	}
	d.w(level0, "IP Families:\t%s\n", stringOrNone(strings.Join(strList(spec, "ipFamilies"), ",")))
	d.w(level0, "IP:\t%s\n", str(spec, "clusterIP"))
	d.w(level0, "IPs:\t%s\n", stringOrNone(strings.Join(strList(spec, "clusterIPs"), ",")))
	if l := strList(spec, "externalIPs"); len(l) > 0 {
		d.w(level0, "External IPs:\t%v\n", strings.Join(l, ","))
	}
	if s := str(spec, "loadBalancerIP"); s != "" {
		d.w(level0, "Desired LoadBalancer IP:\t%s\n", s)
	}
	if s := str(spec, "externalName"); s != "" {
		d.w(level0, "External Name:\t%s\n", s)
	}
	if ing := listAt(d.obj, "status", "loadBalancer", "ingress"); len(ing) > 0 {
		var parts []string
		for _, i := range ing {
			if ip := str(i, "ip"); ip != "" {
				if m := str(i, "ipMode"); m != "" {
					ip += " (" + m + ")"
				}
				parts = append(parts, ip)
			} else {
				parts = append(parts, str(i, "hostname"))
			}
		}
		d.w(level0, "LoadBalancer Ingress:\t%s\n", strings.Join(parts, ", "))
	}
	for _, sp := range listAt(spec, "ports") {
		name := stringOrDefault(str(sp, "name"), "<unset>")
		proto := str(sp, "protocol")
		d.w(level0, "Port:\t%s\t%d/%s\n", name, num(sp, "port"), proto)
		d.w(level0, "TargetPort:\t%s/%s\n", str(sp, "targetPort"), proto)
		if has(sp, "appProtocol") {
			d.w(level0, "AppProtocol:\t%s\n", str(sp, "appProtocol"))
		}
		if np := num(sp, "nodePort"); np != 0 {
			d.w(level0, "NodePort:\t%s\t%d/%s\n", name, np, proto)
		}
		if slicesErr == nil {
			d.w(level0, "Endpoints:\t%s\n", formatEndpointSlices(slicesList, str(sp, "name"), false))
		}
	}
	d.w(level0, "Session Affinity:\t%s\n", str(spec, "sessionAffinity"))
	if s := str(spec, "externalTrafficPolicy"); s != "" {
		d.w(level0, "External Traffic Policy:\t%s\n", s)
	}
	if s := str(spec, "internalTrafficPolicy"); s != "" {
		d.w(level0, "Internal Traffic Policy:\t%s\n", s)
	}
	if n := num(spec, "healthCheckNodePort"); n != 0 {
		d.w(level0, "HealthCheck NodePort:\t%d\n", n)
	}
	if l := strList(spec, "loadBalancerSourceRanges"); len(l) > 0 {
		d.w(level0, "LoadBalancer Source Ranges:\t%v\n", strings.Join(l, ","))
	}
	if s := str(spec, "trafficDistribution"); s != "" {
		d.w(level0, "Traffic Distribution:\t%s\n", s)
	}
}

// formatEndpointSlices lists the ready endpoints: "ip:port,..." (at most 3,
// then "+ N more..."), for the named port unless all.
func formatEndpointSlices(slicesList []Object, port string, all bool) string {
	if len(slicesList) == 0 {
		return "<none>"
	}
	var list []string
	const max = 3
	more := false
	count := 0
	for _, s := range slicesList {
		ports := listAt(s, "ports")
		eps := listAt(s, "endpoints")
		ready := func(e any) bool { r, ok := get(e, "conditions", "ready").(bool); return !ok || r }
		first := func(e any) string {
			if a := strList(e, "addresses"); len(a) > 0 {
				return a[0]
			}
			return ""
		}
		if len(ports) == 0 {
			for _, e := range eps {
				if len(list) == max {
					more = true
				}
				if !ready(e) {
					continue
				}
				if !more {
					list = append(list, first(e))
				}
				count++
			}
			continue
		}
		for _, p := range ports {
			if !all && str(p, "name") != port {
				continue
			}
			for _, e := range eps {
				if len(list) == max {
					more = true
				}
				if !ready(e) {
					continue
				}
				if !more {
					list = append(list, net.JoinHostPort(first(e), strconv.FormatInt(num(p, "port"), 10)))
				}
				count++
			}
		}
	}
	ret := strings.Join(list, ",")
	if more {
		return fmt.Sprintf("%s + %d more...", ret, count-max)
	}
	return ret
}

func (d *describer) endpoints() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Subsets:\n")
	ips := func(l []any) string {
		var s []string
		for _, a := range l {
			s = append(s, str(a, "ip"))
		}
		return stringOrNone(strings.Join(s, ","))
	}
	for _, sub := range listAt(d.obj, "subsets") {
		d.w(level1, "Addresses:\t%s\n", ips(listAt(sub, "addresses")))
		d.w(level1, "NotReadyAddresses:\t%s\n", ips(listAt(sub, "notReadyAddresses")))
		if ports := listAt(sub, "ports"); len(ports) > 0 {
			d.w(level1, "Ports:\n")
			d.w(level2, "Name\tPort\tProtocol\n")
			d.w(level2, "----\t----\t--------\n")
			for _, p := range ports {
				d.w(level2, "%s\t%d\t%s\n", stringOrDefault(str(p, "name"), "<unset>"), num(p, "port"), str(p, "protocol"))
			}
		}
		d.w(level0, "\n")
	}
}

func (d *describer) endpointSlice() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "AddressType:\t%s\n", str(d.obj, "addressType"))
	if ports := listAt(d.obj, "ports"); len(ports) == 0 {
		d.w(level0, "Ports: <unset>\n")
	} else {
		d.w(level0, "Ports:\n")
		d.w(level1, "Name\tPort\tProtocol\n")
		d.w(level1, "----\t----\t--------\n")
		for _, p := range ports {
			portNum := "<unset>"
			if has(p, "port") {
				portNum = strconv.FormatInt(num(p, "port"), 10)
			}
			d.w(level1, "%s\t%s\t%s\n", stringOrDefault(str(p, "name"), "<unset>"), portNum, str(p, "protocol"))
		}
	}
	eps := listAt(d.obj, "endpoints")
	if len(eps) == 0 {
		d.w(level0, "Endpoints: <none>\n")
		return
	}
	d.w(level0, "Endpoints:\n")
	unset := func(e any, path ...string) string {
		if !has(e, path...) {
			return "<unset>"
		}
		return str(e, path...)
	}
	for _, e := range eps {
		d.w(level1, "- Addresses:\t%s\n", stringOrNone(strings.Join(strList(e, "addresses"), ", ")))
		d.w(level2, "Conditions:\n")
		d.w(level3, "Ready:\t%s\n", unset(e, "conditions", "ready"))
		d.w(level2, "Hostname:\t%s\n", unset(e, "hostname"))
		if has(e, "targetRef") {
			d.w(level2, "TargetRef:\t%s/%s\n", str(e, "targetRef", "kind"), str(e, "targetRef", "name"))
		}
		d.w(level2, "NodeName:\t%s\n", unset(e, "nodeName"))
		d.w(level2, "Zone:\t%s\n", unset(e, "zone"))
	}
}

func (d *describer) ingressBackend(b map[string]any) string {
	if svc := mapAt(b, "service"); svc != nil {
		name := str(svc, "name")
		port := str(svc, "port", "name")
		if n := num(svc, "port", "number"); n != 0 {
			port = strconv.FormatInt(n, 10)
		}
		sb := name + ":" + port
		eps, err := d.serviceSlices(name)
		if err != nil {
			return fmt.Sprintf("%v (<error: %v>)", sb, statusMessage(err))
		}
		service, err := d.opts.src.get(gvrServices, d.namespace(), name)
		if err != nil {
			return fmt.Sprintf("%v (<error: %v>)", sb, statusMessage(err))
		}
		spName := ""
		for _, sp := range listAt(service, "spec", "ports") {
			n := num(svc, "port", "number")
			if n != 0 && n == num(sp, "port") {
				spName = str(sp, "name")
			} else if pn := str(svc, "port", "name"); pn != "" && pn == str(sp, "name") {
				spName = str(sp, "name")
			}
		}
		return fmt.Sprintf("%s (%s)", sb, formatEndpointSlices(eps, spName, false))
	}
	if r := mapAt(b, "resource"); r != nil {
		return fmt.Sprintf("APIGroup: %v, Kind: %v, Name: %v", stringOrNone(str(r, "apiGroup")), str(r, "kind"), str(r, "name"))
	}
	return ""
}

func (d *describer) ingress() {
	spec := mapAt(d.obj, "spec")
	d.w(level0, "Name:\t%v\n", d.name())
	d.labels("Labels", d.metaLabels())
	d.w(level0, "Namespace:\t%v\n", d.namespace())
	var addrs []string
	for _, i := range listAt(d.obj, "status", "loadBalancer", "ingress") {
		a := str(i, "ip")
		if a == "" {
			a = str(i, "hostname")
		}
		if a != "" && !slices.Contains(addrs, a) {
			addrs = append(addrs, a)
		}
	}
	slices.Sort(addrs)
	d.w(level0, "Address:\t%v\n", strings.Join(addrs, ","))
	d.w(level0, "Ingress Class:\t%v\n", stringOrNone(str(spec, "ingressClassName")))
	def := "<default>"
	if b := mapAt(spec, "defaultBackend"); b != nil {
		def = d.ingressBackend(b)
	}
	d.w(level0, "Default backend:\t%s\n", def)
	if tls := listAt(spec, "tls"); len(tls) > 0 {
		d.w(level0, "TLS:\n")
		for _, t := range tls {
			hosts := strings.Join(strList(t, "hosts"), ",")
			if s := str(t, "secretName"); s == "" {
				d.w(level1, "SNI routes %v\n", hosts)
			} else {
				d.w(level1, "%v terminates %v\n", s, hosts)
			}
		}
	}
	d.w(level0, "Rules:\n  Host\tPath\tBackends\n")
	d.w(level1, "----\t----\t--------\n")
	count := 0
	for _, r := range listAt(spec, "rules") {
		if !has(r, "http") {
			continue
		}
		count++
		d.w(level1, "%s\t\n", stringOrDefault(str(r, "host"), "*"))
		for _, p := range listAt(r, "http", "paths") {
			d.w(level2, "\t%s \t%s\n", str(p, "path"), d.ingressBackend(mapAt(p, "backend")))
		}
	}
	if count == 0 {
		d.w(level1, "%s\t%s\t%s\n", "*", "*", def)
	}
	d.annotations("Annotations", d.metaAnnotations())
}

func (d *describer) ingressClass() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Controller:\t%v\n", str(d.obj, "spec", "controller"))
	if p := mapAt(d.obj, "spec", "parameters"); p != nil {
		d.w(level0, "Parameters:\n")
		if has(p, "apiGroup") {
			d.w(level1, "APIGroup:\t%v\n", str(p, "apiGroup"))
		}
		d.w(level1, "Kind:\t%v\n", str(p, "kind"))
		d.w(level1, "Name:\t%v\n", str(p, "name"))
	}
}

// ---- ServiceAccount, RBAC ----

func (d *describer) serviceAccount() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	const header, empty = "Image pull secrets:", "                   "
	var names []string
	for _, s := range listAt(d.obj, "imagePullSecrets") {
		names = append(names, str(s, "name"))
	}
	if len(names) == 0 {
		d.w(level0, "%s\t<none>\n", header)
	}
	prefix := header
	for _, n := range names {
		d.w(level0, "%s\t%s\n", prefix, n)
		prefix = empty
	}
}

type policyRule struct {
	Verbs, APIGroups, Resources, ResourceNames, NonResourceURLs []string
}

// String is the generated PolicyRule.String the rules are sorted by.
func (r policyRule) String() string {
	return "&PolicyRule{Verbs:" + goList(r.Verbs) + ",APIGroups:" + goList(r.APIGroups) + ",Resources:" + goList(r.Resources) +
		",ResourceNames:" + goList(r.ResourceNames) + ",NonResourceURLs:" + goList(r.NonResourceURLs) + ",}"
}

// breakdownRule splits a rule into rules of one verb, resource and name.
func breakdownRule(r policyRule) []policyRule {
	var out []policyRule
	for _, g := range r.APIGroups {
		for _, res := range r.Resources {
			for _, v := range r.Verbs {
				if len(r.ResourceNames) > 0 {
					for _, n := range r.ResourceNames {
						out = append(out, policyRule{APIGroups: []string{g}, Resources: []string{res}, Verbs: []string{v}, ResourceNames: []string{n}})
					}
				} else {
					out = append(out, policyRule{APIGroups: []string{g}, Resources: []string{res}, Verbs: []string{v}})
				}
			}
		}
	}
	for _, u := range r.NonResourceURLs {
		for _, v := range r.Verbs {
			out = append(out, policyRule{NonResourceURLs: []string{u}, Verbs: []string{v}})
		}
	}
	return out
}

// compactRules merges simple rules that differ only by verb.
func compactRules(rules []policyRule) []policyRule {
	type key struct {
		group, resource string
		named           bool
		name            string
	}
	var compacted []policyRule
	simple := map[key]*policyRule{}
	var order []key
	for _, r := range rules {
		if len(r.ResourceNames) <= 1 && len(r.NonResourceURLs) == 0 && len(r.APIGroups) == 1 && len(r.Resources) == 1 {
			k := key{group: r.APIGroups[0], resource: r.Resources[0]}
			if len(r.ResourceNames) == 1 {
				k.named, k.name = true, r.ResourceNames[0]
			}
			if ex, ok := simple[k]; ok {
				for _, v := range r.Verbs {
					if !slices.Contains(ex.Verbs, v) {
						ex.Verbs = append(ex.Verbs, v)
					}
				}
				continue
			}
			cp := r
			cp.Verbs = slices.Clone(r.Verbs)
			simple[k] = &cp
			order = append(order, k)
			continue
		}
		compacted = append(compacted, r)
	}
	for _, k := range order {
		compacted = append(compacted, *simple[k])
	}
	return compacted
}

func combineResourceGroup(res, group []string) string {
	if len(res) == 0 {
		return ""
	}
	parts := strings.SplitN(res[0], "/", 2)
	out := parts[0]
	if len(group) > 0 && group[0] != "" {
		out += "." + group[0]
	}
	if len(parts) == 2 {
		out += "/" + parts[1]
	}
	return out
}

func (d *describer) role() {
	var rules []policyRule
	for _, r := range listAt(d.obj, "rules") {
		rules = append(rules, breakdownRule(policyRule{
			Verbs: strList(r, "verbs"), APIGroups: strList(r, "apiGroups"), Resources: strList(r, "resources"),
			ResourceNames: strList(r, "resourceNames"), NonResourceURLs: strList(r, "nonResourceURLs"),
		})...)
	}
	rules = compactRules(rules)
	slices.SortStableFunc(rules, func(a, b policyRule) int { return strings.Compare(a.String(), b.String()) })
	d.w(level0, "Name:\t%s\n", d.name())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "PolicyRule:\n")
	d.w(level1, "Resources\tNon-Resource URLs\tResource Names\tVerbs\n")
	d.w(level1, "---------\t-----------------\t--------------\t-----\n")
	for _, r := range rules {
		d.w(level1, "%s\t%v\t%v\t%v\n", combineResourceGroup(r.Resources, r.APIGroups), goList(r.NonResourceURLs), goList(r.ResourceNames), goList(r.Verbs))
	}
}

func (d *describer) roleBinding() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Role:\n")
	d.w(level1, "Kind:\t%s\n", str(d.obj, "roleRef", "kind"))
	d.w(level1, "Name:\t%s\n", str(d.obj, "roleRef", "name"))
	d.w(level0, "Subjects:\n")
	d.w(level1, "Kind\tName\tNamespace\n")
	d.w(level1, "----\t----\t---------\n")
	for _, s := range listAt(d.obj, "subjects") {
		d.w(level1, "%s\t%s\t%s\n", str(s, "kind"), str(s, "name"), str(s, "namespace"))
	}
}

// ---- Node ----

func (d *describer) node() {
	node := d.obj
	spec, status := mapAt(node, "spec"), mapAt(node, "status")
	name := d.name()
	var pods []Object
	podsErr := d.opts.src.list(gvrPods, "", Selectors{Field: "spec.nodeName=" + escapeField(name) + ",status.phase!=Succeeded,status.phase!=Failed"}, func(p Object) {
		if d.opts.hidden(str(p, "metadata", "namespace"), str(p, "metadata", "name")) {
			return // a pod of a protected namespace is not listed, nor counted in the totals
		}
		pods = append(pods, p)
	})
	d.w(level0, "Name:\t%s\n", name)
	if roles := nodeRoles(strMap(node, "metadata", "labels")); len(roles) > 0 {
		d.w(level0, "Roles:\t%s\n", strings.Join(roles, ","))
	} else {
		d.w(level0, "Roles:\t%s\n", "<none>")
	}
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "CreationTimestamp:\t%s\n", d.date(str(node, "metadata", "creationTimestamp")))
	d.taints(listAt(spec, "taints"))
	d.w(level0, "Unschedulable:\t%v\n", boolAt(spec, "unschedulable"))
	if lease, err := d.opts.src.get(gvrLeases, "kube-node-lease", name); err == nil {
		d.w(level0, "Lease:\n")
		unset := func(path ...string) string {
			if !has(lease, path...) {
				return "<unset>"
			}
			return str(lease, path...)
		}
		d.w(level1, "HolderIdentity:\t%s\n", unset("spec", "holderIdentity"))
		at := func(k string) string {
			if !has(lease, "spec", k) {
				return "<unset>"
			}
			return d.date(str(lease, "spec", k))
		}
		d.w(level1, "AcquireTime:\t%s\n", at("acquireTime"))
		d.w(level1, "RenewTime:\t%s\n", at("renewTime"))
	} else if _, ok := AsStatus(err); ok && err != errNoSource {
		d.w(level0, "Lease:\tFailed to get lease: %s\n", statusMessage(err))
	}
	if conds := listAt(status, "conditions"); len(conds) > 0 {
		d.w(level0, "Conditions:\n  Type\tStatus\tLastHeartbeatTime\tLastTransitionTime\tReason\tMessage\n")
		d.w(level1, "----\t------\t-----------------\t------------------\t------\t-------\n")
		for _, c := range conds {
			d.w(level1, "%v \t%v \t%s \t%s \t%v \t%v\n", str(c, "type"), str(c, "status"),
				d.date(str(c, "lastHeartbeatTime")), d.date(str(c, "lastTransitionTime")), str(c, "reason"), str(c, "message"))
		}
	}
	d.w(level0, "Addresses:\n")
	for _, a := range listAt(status, "addresses") {
		d.w(level1, "%s:\t%s\n", str(a, "type"), str(a, "address"))
	}
	printList := func(m map[string]any) {
		for _, k := range sortedKeys(m) {
			d.w(level0, "  %s:\t%s\n", k, qtyString(m[k]))
		}
	}
	if m := mapAt(status, "capacity"); len(m) > 0 {
		d.w(level0, "Capacity:\n")
		printList(m)
	}
	if m := mapAt(status, "allocatable"); len(m) > 0 {
		d.w(level0, "Allocatable:\n")
		printList(m)
	}
	d.nodeResourceSlices(name)
	info := mapAt(status, "nodeInfo")
	d.w(level0, "System Info:\n")
	for _, f := range []struct{ title, key string }{
		{"Machine ID", "machineID"}, {"System UUID", "systemUUID"}, {"Boot ID", "bootID"},
		{"Kernel Version", "kernelVersion"}, {"OS Image", "osImage"}, {"Operating System", "operatingSystem"},
		{"Architecture", "architecture"}, {"Container Runtime Version", "containerRuntimeVersion"},
		{"Kubelet Version", "kubeletVersion"},
	} {
		d.w(level0, "  %s:\t%s\n", f.title, str(info, f.key))
	}
	if s := str(spec, "podCIDR"); s != "" {
		d.w(level0, "PodCIDR:\t%s\n", s)
	}
	if l := strList(spec, "podCIDRs"); len(l) > 0 {
		d.w(level0, "PodCIDRs:\t%s\n", strings.Join(l, ","))
	}
	if s := str(spec, "providerID"); s != "" {
		d.w(level0, "ProviderID:\t%s\n", s)
	}
	if podsErr == nil {
		d.nodeResources(pods, status)
	} else {
		d.w(level0, "Pods:\tnot authorized\n")
	}
}

func nodeRoles(labels map[string]string) []string {
	var roles []string
	for k, v := range labels {
		role := ""
		switch {
		case strings.HasPrefix(k, "node-role.kubernetes.io/"):
			role = strings.TrimPrefix(k, "node-role.kubernetes.io/")
		case k == "kubernetes.io/role":
			role = v
		}
		if role != "" && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	slices.Sort(roles)
	return roles
}

func (d *describer) taints(taints []any) {
	d.w(level0, "%s:%s", "Taints", "\t")
	if len(taints) == 0 {
		d.line("<none>")
		return
	}
	taints = slices.Clone(taints)
	slices.SortStableFunc(taints, func(a, b any) int {
		return strings.Compare(str(a, "effect")+","+str(a, "key"), str(b, "effect")+","+str(b, "key"))
	})
	for i, t := range taints {
		if i != 0 {
			d.w(level0, "%s", "")
			d.w(level0, "%s", "\t")
		}
		// Taint.ToString.
		s := str(t, "key")
		if v := str(t, "value"); v != "" {
			s += "=" + v
		}
		if e := str(t, "effect"); e != "" {
			s += ":" + e
		}
		d.w(level0, "%s\n", s)
	}
}

func (d *describer) nodeResourceSlices(node string) {
	type pool struct {
		driver, pool    string
		slices, devices int
	}
	pools := map[string]*pool{}
	err := d.opts.src.list(gvrResourceSlices, "", Selectors{Field: "spec.nodeName=" + escapeField(node)}, func(s Object) {
		key := str(s, "spec", "driver") + "/" + str(s, "spec", "pool", "name")
		p := pools[key]
		if p == nil {
			p = &pool{driver: str(s, "spec", "driver"), pool: str(s, "spec", "pool", "name")}
			pools[key] = p
		}
		p.slices++
		p.devices += len(listAt(s, "spec", "devices"))
	})
	if err != nil || len(pools) == 0 {
		return
	}
	d.w(level0, "Node-Local ResourceSlices:\n")
	d.w(level1, "Driver\tPool\tSlices\tDevices\n")
	d.w(level1, "------\t----\t------\t-------\n")
	keys := sortedKeys(pools)
	for i, k := range keys {
		if i >= 10 {
			d.w(level1, "...and %d more pools\n", len(keys)-10)
			break
		}
		p := pools[k]
		d.w(level1, "%s\t%s\t%d\t%d\n", p.driver, p.pool, p.slices, p.devices)
	}
}

// nodeResources is describeNodeResource: the pods table and the totals.
func (d *describer) nodeResources(pods []Object, status map[string]any) {
	d.w(level0, "Non-terminated Pods:\t(%d in total)\n", len(pods))
	d.w(level1, "Namespace\tName\t\tCPU Requests\tCPU Limits\tMemory Requests\tMemory Limits\tAge\n")
	d.w(level1, "---------\t----\t\t------------\t----------\t---------------\t-------------\t---\n")
	allocatable := mapAt(status, "capacity")
	if a := mapAt(status, "allocatable"); len(a) > 0 {
		allocatable = a
	}
	alloc := func(name string) resource.Quantity { return qty(allocatable[name]) }
	pct := func(v, total int64) int64 {
		if total == 0 {
			return 0
		}
		return int64(float64(v) / float64(total) * 100)
	}
	allocCPU, allocMem := alloc("cpu"), alloc("memory")
	totalReqs, totalLimits := resList{}, resList{}
	for _, p := range pods {
		req, lim := podRequests(p), podLimits(p)
		totalReqs.add(req)
		totalLimits.add(lim)
		cpuReq, cpuLim, memReq, memLim := req.get("cpu"), lim.get("cpu"), req.get("memory"), lim.get("memory")
		d.w(level1, "%s\t%s\t\t%s (%d%%)\t%s (%d%%)\t%s (%d%%)\t%s (%d%%)\t%s\n",
			str(p, "metadata", "namespace"), str(p, "metadata", "name"),
			cpuReq.String(), pct(cpuReq.MilliValue(), allocCPU.MilliValue()),
			cpuLim.String(), pct(cpuLim.MilliValue(), allocCPU.MilliValue()),
			memReq.String(), pct(memReq.Value(), allocMem.Value()),
			memLim.String(), pct(memLim.Value(), allocMem.Value()),
			d.since(str(p, "metadata", "creationTimestamp")))
	}
	d.w(level0, "Allocated resources:\n  (Total limits may be over 100 percent, i.e., overcommitted.)\n")
	d.w(level1, "Resource\tRequests\tLimits\n")
	d.w(level1, "--------\t--------\t------\n")
	row := func(name string, milli bool) {
		r, l, a := totalReqs.get(name), totalLimits.get(name), alloc(name)
		rv, lv, av := r.Value(), l.Value(), a.Value()
		if milli {
			rv, lv, av = r.MilliValue(), l.MilliValue(), a.MilliValue()
		}
		d.w(level1, "%s\t%s (%d%%)\t%s (%d%%)\n", name, r.String(), pct(rv, av), l.String(), pct(lv, av))
	}
	row("cpu", true)
	row("memory", false)
	row("ephemeral-storage", false)
	var huge, ext []string
	for name := range allocatable {
		switch {
		case strings.HasPrefix(name, "hugepages-"):
			huge = append(huge, name)
		case name != "cpu" && name != "memory" && name != "ephemeral-storage" && name != "pods":
			ext = append(ext, name)
		}
	}
	slices.Sort(huge)
	slices.Sort(ext)
	for _, name := range huge {
		row(name, false)
	}
	for _, name := range ext {
		r, l := totalReqs.get(name), totalLimits.get(name)
		d.w(level1, "%s\t%s\t%s\n", name, r.String(), l.String())
	}
}

// resList is a corev1.ResourceList of parsed quantities.
type resList map[string]resource.Quantity

func (l resList) get(name string) resource.Quantity { return l[name] }

func (l resList) add(other resList) {
	for k, q := range other {
		if v, ok := l[k]; ok {
			v.Add(q)
			l[k] = v
		} else {
			l[k] = q.DeepCopy()
		}
	}
}

func (l resList) max(other resList) {
	for k, q := range other {
		if v, ok := l[k]; !ok || q.Cmp(v) > 0 {
			l[k] = q.DeepCopy()
		}
	}
}

func toResourceList(m map[string]any) resList {
	out := resList{}
	for k, v := range m {
		if q, err := resource.ParseQuantity(opt(v)); err == nil {
			out[k] = q
		}
	}
	return out
}

// aggregate follows the sidecar formula of component-helpers: the sum of the
// containers and restartable init containers, at least the need of each
// init container (with the sidecars started before it).
func aggregate(pod Object, part string) resList {
	spec := mapAt(pod, "spec")
	result := resList{}
	for _, c := range listAt(spec, "containers") {
		result.add(toResourceList(mapAt(c, "resources", part)))
	}
	sidecars, inits := resList{}, resList{}
	for _, c := range listAt(spec, "initContainers") {
		res := toResourceList(mapAt(c, "resources", part))
		if str(c, "restartPolicy") == "Always" {
			result.add(res)
			sidecars.add(res)
			res = sidecars
		} else {
			combined := resList{}
			combined.add(res)
			combined.add(sidecars)
			res = combined
		}
		inits.max(res)
	}
	result.max(inits)
	return result
}

func podLevel(pod Object, part string) resList {
	out := resList{}
	for k, q := range toResourceList(mapAt(pod, "spec", "resources", part)) {
		if k == "cpu" || k == "memory" || strings.HasPrefix(k, "hugepages-") {
			out[k] = q
		}
	}
	return out
}

// podRequests is resourcehelper.PodRequests with the spec values.
func podRequests(pod Object) resList {
	reqs := aggregate(pod, "requests")
	for k, q := range podLevel(pod, "requests") {
		reqs[k] = q
	}
	reqs.add(toResourceList(mapAt(pod, "spec", "overhead")))
	return reqs
}

// podLimits is resourcehelper.PodLimits with the spec values.
func podLimits(pod Object) resList {
	limits := aggregate(pod, "limits")
	for k, q := range podLevel(pod, "limits") {
		limits[k] = q
	}
	for k, q := range toResourceList(mapAt(pod, "spec", "overhead")) {
		if v, ok := limits[k]; ok && !v.IsZero() {
			v.Add(q)
			limits[k] = v
		}
	}
	return limits
}

// ---- Namespace, ResourceQuota, LimitRange ----

func (d *describer) namespaceObject() {
	var quotas, limits []Object
	quotaErr := d.opts.src.list(gvrResourceQuotas, d.name(), Selectors{}, func(o Object) { quotas = append(quotas, o) })
	limitErr := d.opts.src.list(gvrLimitRanges, d.name(), Selectors{}, func(o Object) { limits = append(limits, o) })
	d.w(level0, "Name:\t%s\n", d.name())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Status:\t%s\n", str(d.obj, "status", "phase"))
	if conds := listAt(d.obj, "status", "conditions"); len(conds) > 0 {
		d.w(level0, "Conditions:\n")
		d.w(level1, "Type\tStatus\tLastTransitionTime\tReason\tMessage\n")
		d.w(level1, "----\t------\t------------------\t------\t-------\n")
		for _, c := range conds {
			d.w(level1, "%v\t%v\t%s\t%v\t%v\n", str(c, "type"), str(c, "status"), d.date(str(c, "lastTransitionTime")), str(c, "reason"), str(c, "message"))
		}
	}
	if quotaErr == nil {
		d.w(level0, "\n")
		d.resourceQuotas(quotas)
	}
	if limitErr == nil {
		d.w(level0, "\n")
		d.limitRanges(limits)
	}
}

func (d *describer) resourceQuotas(quotas []Object) {
	if len(quotas) == 0 {
		d.w(level0, "No resource quota.\n")
		return
	}
	slices.SortStableFunc(quotas, func(a, b Object) int { return strings.Compare(str(a, "metadata", "name"), str(b, "metadata", "name")) })
	d.w(level0, "Resource Quotas\n")
	for _, q := range quotas {
		d.w(level1, "Name:\t%s\n", str(q, "metadata", "name"))
		d.quotaScopes(q, level1, "* ")
		d.w(level1, "Resource\tUsed\tHard\n")
		d.w(level1, "--------\t---\t---\n")
		hard, used := mapAt(q, "status", "hard"), mapAt(q, "status", "used")
		for _, r := range sortedKeys(hard) {
			u := qty(used[r])
			d.w(level1, "%s\t%s\t%s\n", r, u.String(), qtyString(hard[r]))
		}
	}
}

func (d *describer) quotaScopes(q Object, level int, bullet string) {
	scopes := strList(q, "spec", "scopes")
	if len(scopes) == 0 {
		return
	}
	slices.Sort(scopes)
	d.w(level, "Scopes:\t%s\n", strings.Join(scopes, ", "))
	for _, s := range scopes {
		if h := quotaScopeHelp[s]; h != "" {
			d.w(level, "%s%s\n", bullet, h)
		}
	}
}

var quotaScopeHelp = map[string]string{
	"Terminating":    "Matches all pods that have an active deadline. These pods have a limited lifespan on a node before being actively terminated by the system.",
	"NotTerminating": "Matches all pods that do not have an active deadline. These pods usually include long running pods whose container command is not expected to terminate.",
	"BestEffort":     "Matches all pods that do not have resource requirements set. These pods have a best effort quality of service.",
	"NotBestEffort":  "Matches all pods that have at least one resource requirement set. These pods have a burstable or guaranteed quality of service.",
}

func (d *describer) resourceQuota() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.quotaScopes(d.obj, level0, " * ")
	d.w(level0, "Resource\tUsed\tHard\n")
	d.w(level0, "--------\t----\t----\n")
	hard, used := mapAt(d.obj, "status", "hard"), mapAt(d.obj, "status", "used")
	for _, r := range sortedKeys(hard) {
		h, u := qty(hard[r]), qty(used[r])
		if h.Format != u.Format {
			u = *resource.NewQuantity(u.Value(), h.Format)
		}
		d.w(level0, "%v\t%v\t%v\n", r, u.String(), h.String())
	}
}

func (d *describer) limitRanges(lrs []Object) {
	if len(lrs) == 0 {
		d.w(level0, "No LimitRange resource.\n")
		return
	}
	d.w(level0, "Resource Limits\n Type\tResource\tMin\tMax\tDefault Request\tDefault Limit\tMax Limit/Request Ratio\n")
	d.w(level0, " ----\t--------\t---\t---\t---------------\t-------------\t-----------------------\n")
	for _, lr := range lrs {
		d.limitRangeSpec(lr, " ")
	}
}

func (d *describer) limitRangeSpec(lr Object, prefix string) {
	for _, item := range listAt(lr, "spec", "limits") {
		parts := []string{"min", "max", "defaultRequest", "default", "maxLimitRequestRatio"}
		set := map[string]bool{}
		for _, p := range parts {
			for k := range mapAt(item, p) {
				set[k] = true
			}
		}
		// kubectl walks a map here, in random order; k9w sorts.
		for _, k := range sortedKeys(set) {
			v := make([]string, len(parts))
			for i, p := range parts {
				v[i] = "-"
				if x := get(item, p, k); x != nil {
					v[i] = qtyString(x)
				}
			}
			d.w(level0, "%s%s\t%v\t%v\t%v\t%v\t%v\t%v\n", prefix, str(item, "type"), k, v[0], v[1], v[2], v[3], v[4])
		}
	}
}

func (d *describer) limitRange() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.w(level0, "Type\tResource\tMin\tMax\tDefault Request\tDefault Limit\tMax Limit/Request Ratio\n")
	d.w(level0, "----\t--------\t---\t---\t---------------\t-------------\t-----------------------\n")
	d.limitRangeSpec(d.obj, "")
}

// ---- PersistentVolume, PersistentVolumeClaim, StorageClass ----

const betaStorageClass = "volume.beta.kubernetes.io/storage-class"

func pvcClass(pvc any) string {
	if c, ok := get(pvc, "metadata", "annotations", betaStorageClass).(string); ok {
		return c
	}
	return str(pvc, "spec", "storageClassName")
}

// accessModes is GetAccessModesAsString.
func accessModes(modes []string) string {
	var out []string
	for _, m := range []struct{ mode, short string }{
		{"ReadWriteOnce", "RWO"}, {"ReadOnlyMany", "ROX"}, {"ReadWriteMany", "RWX"}, {"ReadWriteOncePod", "RWOP"},
	} {
		if slices.Contains(modes, m.mode) {
			out = append(out, m.short)
		}
	}
	return strings.Join(out, ",")
}

func (d *describer) persistentVolume() {
	spec := mapAt(d.obj, "spec")
	d.w(level0, "Name:\t%s\n", d.name())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Finalizers:\t%v\n", goList(strList(d.obj, "metadata", "finalizers")))
	class := str(spec, "storageClassName")
	if c, ok := get(d.obj, "metadata", "annotations", betaStorageClass).(string); ok {
		class = c
	}
	d.w(level0, "StorageClass:\t%s\n", class)
	if del := str(d.obj, "metadata", "deletionTimestamp"); del != "" {
		d.w(level0, "Status:\tTerminating (lasts %s)\n", d.since(del))
	} else {
		d.w(level0, "Status:\t%v\n", str(d.obj, "status", "phase"))
	}
	if cr := mapAt(spec, "claimRef"); cr != nil && d.opts.hidden(str(cr, "namespace"), str(cr, "name")) {
		d.w(level0, "Claim:\t%s\n", "<hidden>")
	} else if cr != nil {
		d.w(level0, "Claim:\t%s\n", str(cr, "namespace")+"/"+str(cr, "name"))
	} else {
		d.w(level0, "Claim:\t%s\n", "")
	}
	d.w(level0, "Reclaim Policy:\t%v\n", str(spec, "persistentVolumeReclaimPolicy"))
	d.w(level0, "Access Modes:\t%s\n", accessModes(strList(spec, "accessModes")))
	if has(spec, "volumeMode") {
		d.w(level0, "VolumeMode:\t%v\n", str(spec, "volumeMode"))
	}
	c := qty(get(spec, "capacity", "storage"))
	d.w(level0, "Capacity:\t%s\n", c.String())
	d.w(level0, "Node Affinity:\t")
	if req := mapAt(spec, "nodeAffinity", "required"); req == nil {
		d.line("<none>")
	} else {
		d.line("")
		d.w(level1, "Required Terms:\t")
		terms := listAt(req, "nodeSelectorTerms")
		if len(terms) == 0 {
			d.line("<none>")
		} else {
			d.line("")
			for i, t := range terms {
				d.w(level2, "%s:%s", fmt.Sprintf("Term %v", i), "\t")
				exprs := listAt(t, "matchExpressions")
				if len(exprs) == 0 {
					d.line("<none>")
					continue
				}
				for j, e := range exprs {
					if j != 0 {
						d.w(level2, "%s", "\t")
					}
					s := str(e, "key") + " " + strings.ToLower(str(e, "operator"))
					if v := strList(e, "values"); len(v) > 0 {
						s += " [" + strings.Join(v, ", ") + "]"
					}
					d.w(level0, "%s\n", s)
				}
			}
		}
	}
	d.w(level0, "Message:\t%s\n", str(d.obj, "status", "message"))
	d.w(level0, "Source:\n")
	d.volumeSource(spec, true)
}

// pvcFields is printPersistentVolumeClaim; full is false for a template.
func (d *describer) pvcFields(pvc map[string]any, full bool) {
	spec, status := mapAt(pvc, "spec"), mapAt(pvc, "status")
	if full {
		d.w(level0, "Name:\t%s\n", str(pvc, "metadata", "name"))
		d.w(level0, "Namespace:\t%s\n", str(pvc, "metadata", "namespace"))
	}
	d.w(level0, "StorageClass:\t%s\n", pvcClass(pvc))
	if full {
		if del := str(pvc, "metadata", "deletionTimestamp"); del != "" {
			d.w(level0, "Status:\tTerminating (lasts %s)\n", d.since(del))
		} else {
			d.w(level0, "Status:\t%v\n", str(status, "phase"))
		}
	}
	d.w(level0, "Volume:\t%s\n", str(spec, "volumeName"))
	d.labels("Labels", strMap(pvc, "metadata", "labels"))
	d.annotations("Annotations", strMap(pvc, "metadata", "annotations"))
	if full {
		d.w(level0, "Finalizers:\t%v\n", goList(strList(pvc, "metadata", "finalizers")))
	}
	capacity, modes := "", ""
	if str(spec, "volumeName") != "" {
		modes = accessModes(strList(status, "accessModes"))
		c := qty(get(status, "capacity", "storage"))
		capacity = c.String()
	}
	d.w(level0, "Capacity:\t%s\n", capacity)
	d.w(level0, "Access Modes:\t%s\n", modes)
	if has(spec, "volumeMode") {
		d.w(level0, "VolumeMode:\t%v\n", str(spec, "volumeMode"))
	}
	if ds := mapAt(spec, "dataSource"); ds != nil {
		d.w(level0, "DataSource:\n")
		if has(ds, "apiGroup") {
			d.w(level1, "APIGroup:\t%v\n", str(ds, "apiGroup"))
		}
		d.w(level1, "Kind:\t%v\n", str(ds, "kind"))
		d.w(level1, "Name:\t%v\n", str(ds, "name"))
	}
}

func (d *describer) persistentVolumeClaim() {
	name := d.name()
	var users []string
	owners := map[string]bool{}
	for _, o := range listAt(d.obj, "metadata", "ownerReferences") {
		if str(o, "kind") == "Pod" {
			owners[str(o, "uid")] = true
		}
	}
	podsErr := d.opts.src.list(gvrPods, d.namespace(), Selectors{}, func(p Object) {
		uses := false
		for _, v := range listAt(p, "spec", "volumes") {
			if has(v, "persistentVolumeClaim") && str(v, "persistentVolumeClaim", "claimName") == name {
				// kubectl lists a pod once per volume that uses the claim.
				users = append(users, str(p, "metadata", "name"))
				uses = true
			}
		}
		if !uses && owners[str(p, "metadata", "uid")] {
			users = append(users, str(p, "metadata", "name"))
		}
	})
	d.pvcFields(d.obj, true)
	if podsErr == nil {
		slices.Sort(users)
		d.w(level0, "%s%s:%s", "", "Used By", "\t")
		if len(users) == 0 {
			d.line("<none>")
		}
		for i, u := range users {
			if i != 0 {
				d.w(level0, "%s", "")
				d.w(level0, "%s", "\t")
			}
			d.w(level0, "%s\n", u)
		}
	}
	if conds := listAt(d.obj, "status", "conditions"); len(conds) > 0 {
		d.w(level0, "Conditions:\n")
		d.w(level1, "Type\tStatus\tLastProbeTime\tLastTransitionTime\tReason\tMessage\n")
		d.w(level1, "----\t------\t-----------------\t------------------\t------\t-------\n")
		for _, c := range conds {
			d.w(level1, "%v \t%v \t%s \t%s \t%v \t%v\n", str(c, "type"), str(c, "status"),
				d.date(str(c, "lastProbeTime")), d.date(str(c, "lastTransitionTime")), str(c, "reason"), str(c, "message"))
		}
	}
}

func (d *describer) storageClass() {
	ann := d.metaAnnotations()
	isDefault := "No"
	if ann["storageclass.kubernetes.io/is-default-class"] == "true" || ann["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
		isDefault = "Yes"
	}
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "IsDefaultClass:\t%s\n", isDefault)
	d.w(level0, "Annotations:\t%s\n", formatLabels(ann))
	d.w(level0, "Provisioner:\t%s\n", str(d.obj, "provisioner"))
	d.w(level0, "Parameters:\t%s\n", formatLabels(strMap(d.obj, "parameters")))
	d.w(level0, "AllowVolumeExpansion:\t%s\n", boolPtr(d.obj, "allowVolumeExpansion"))
	if opts := strList(d.obj, "mountOptions"); len(opts) == 0 {
		d.w(level0, "MountOptions:\t<none>\n")
	} else {
		d.w(level0, "MountOptions:\n")
		for _, o := range opts {
			d.w(level1, "%s\n", o)
		}
	}
	if has(d.obj, "reclaimPolicy") {
		d.w(level0, "ReclaimPolicy:\t%s\n", str(d.obj, "reclaimPolicy"))
	}
	if has(d.obj, "volumeBindingMode") {
		d.w(level0, "VolumeBindingMode:\t%s\n", str(d.obj, "volumeBindingMode"))
	}
	if topo, ok := get(d.obj, "allowedTopologies").([]any); ok {
		d.w(level0, "AllowedTopologies:\t")
		if len(topo) == 0 {
			d.line("<none>")
		} else {
			d.line("")
			for i, t := range topo {
				d.w(level1, "%s:%s", fmt.Sprintf("Term %d", i), "\t")
				reqs := listAt(t, "matchLabelExpressions")
				if len(reqs) == 0 {
					d.line("<none>")
					continue
				}
				for j, r := range reqs {
					if j != 0 {
						d.w(level1, "%s", "\t")
					}
					s := str(r, "key") + " in"
					if v := strList(r, "values"); len(v) > 0 {
						s += " [" + strings.Join(v, ", ") + "]"
					}
					d.w(level0, "%s\n", s)
				}
			}
		}
	}
}

func (d *describer) priorityClass() {
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Value:\t%v\n", num(d.obj, "value"))
	d.w(level0, "GlobalDefault:\t%v\n", boolAt(d.obj, "globalDefault"))
	d.w(level0, "PreemptionPolicy:\t%s\n", str(d.obj, "preemptionPolicy"))
	d.w(level0, "Description:\t%s\n", str(d.obj, "description"))
	d.w(level0, "Annotations:\t%s\n", formatLabels(d.metaAnnotations()))
}
