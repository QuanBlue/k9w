package secscan

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scan checks the cluster inventory, observes permitted Service endpoints and
// combines the results with the configured image source.
func Scan(ctx context.Context, in Input) (Result, error) {
	if in.Reader == nil {
		return Result{}, errInventory
	}
	progress(ctx, PhaseInventory, 0, 0)
	i := readInventory(ctx, in.Reader)
	if i.read == 0 {
		return Result{}, errInventory
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	result := Result{Findings: []Finding{}, Gaps: []Gap{}, Checked: map[string]int{
		"workloads": len(i.workloads), "services": len(i.services), "routes": 0, "probes": 0, "images": 0,
	}}
	progress(ctx, PhaseSettings, 0, 0)
	runner := checkRunner{now: now, inv: i}
	runner.access()
	springs := make(map[ObjectRef][]springConfig)
	rotate := make(map[ObjectRef][]ObjectRef)
	configExposure := make(map[ObjectRef]Exposure)
	for _, ref := range workloadRefs(i.workloads) {
		w := i.workloads[ref]
		refs := configRefs(w.spec, ref.Namespace)
		for _, spec := range i.podSpecs[ref] {
			refs = append(refs, configRefs(spec, ref.Namespace)...)
		}
		sortObjects(refs)
		refs = slices.Compact(refs)
		rotate[ref] = refs
		configs := make(map[string]*configMap)
		for _, resource := range refs {
			if resource.Kind == "ConfigMap" {
				configs[resource.Name] = i.config(ctx, resource.Namespace, resource.Name)
				if _, ok := configExposure[resource]; !ok {
					configExposure[resource] = ExposureNone
				}
			}
		}
		for _, spec := range append([]*podSpec{w.spec}, i.podSpecs[ref]...) {
			files := configFiles(spec)
			for _, c := range spec.Containers {
				cfg := parseSpring(c, configs, files, ref.Namespace)
				cfg.container, cfg.containerCount = c, len(spec.Containers)
				if slices.ContainsFunc(springs[ref], func(known springConfig) bool { return reflect.DeepEqual(known, cfg) }) {
					continue
				}
				springs[ref] = append(springs[ref], cfg)
				result.Checked["routes"] += len(cfg.routes)
				if cfg.unknown {
					owner := ref
					appendGap(&i.gaps, CategoryEndpoint, "spring_configuration_incomplete", "Some Spring configuration, predicates or filters could not be interpreted.", &owner)
				}
			}
		}
	}
	for _, route := range i.httpRoutes {
		result.Checked["routes"] += len(route.Spec.Rules)
	}
	for _, ing := range i.ingresses {
		if ing.Spec.DefaultBackend != nil {
			result.Checked["routes"]++
		}
		for _, rule := range ing.Spec.Rules {
			if rule.HTTP != nil {
				result.Checked["routes"] += len(rule.HTTP.Paths)
			}
		}
	}

	graph := buildExposure(i, springs)
	workloadExposure := make(map[ObjectRef]Exposure)
	for service, backends := range i.backends {
		exposed := graph.exposure(service, "").exposure
		for _, b := range backends.groups {
			workloadExposure[b.workload] = moreExposed(workloadExposure[b.workload], exposed)
		}
	}
	refsInUse := i.images
	if refsInUse == nil {
		refsInUse = make(map[string][]ObjectRef)
	}
	for _, ref := range workloadRefs(i.workloads) {
		w := i.workloads[ref]
		exposed := workloadExposure[ref]
		runner.workload(w, exposed)
		for _, spec := range i.podSpecs[ref] {
			runner.workload(workload{ref, spec}, exposed)
		}
		for _, m := range rotate[ref] {
			if m.Kind == "ConfigMap" {
				configExposure[m] = moreExposed(configExposure[m], exposed)
			}
		}
		w.spec.forContainers(func(c container) {
			if c.Image != "" {
				refsInUse[c.Image] = append(refsInUse[c.Image], ref)
			}
		})
	}
	for ref, exposed := range configExposure {
		runner.configMap(ref, i.configs[namespaced{ref.Namespace, ref.Name}], exposed)
	}
	result.Findings = append(result.Findings, runner.findings...)

	if in.Prober == nil {
		appendGap(&i.gaps, CategoryEndpoint, "not_probed", "Endpoint probing is unavailable for this cluster.", nil)
	} else {
		plans := makePlans(i, graph, springs, in.SkipNamespaces)
		observed := runPlans(ctx, in.Prober, plans, graph, rotate, now)
		result.Checked["probes"] = observed.checked
		result.Findings = append(result.Findings, observed.findings...)
		result.Answered = observed.answered
		i.gaps = append(i.gaps, observed.gaps...)
	}
	progress(ctx, PhaseImages, 0, 0)
	result.ImageRefs = slices.Sorted(maps.Keys(refsInUse))
	reports := imageReports(ctx, in, result.ImageRefs, &i.gaps)
	for _, ref := range result.ImageRefs {
		if report, ok := reports[ref]; ok && report.Error == "" {
			result.Checked["images"]++
		}
	}
	result.Findings = append(result.Findings, ImageFindings(refsInUse, reports, workloadExposure, now)...)
	if ctx.Err() != nil {
		appendGap(&i.gaps, CategoryEndpoint, "scan_interrupted", "The scan ended before all checks could finish.", nil)
	}
	sortFindings(result.Findings)
	seen := make(map[string]bool, len(result.Findings))
	result.Findings = slices.DeleteFunc(result.Findings, func(f Finding) bool {
		duplicate := seen[f.ID]
		seen[f.ID] = true
		return duplicate
	})
	if len(result.Findings) > MaxFindings {
		result.Truncated = len(result.Findings) - MaxFindings
		result.Findings = slices.Clone(result.Findings[:MaxFindings])
	}
	result.Gaps = append(result.Gaps, mergeGaps(i.gaps)...)
	return result, nil
}

func workloadRefs(workloads map[ObjectRef]workload) []ObjectRef {
	refs := slices.Collect(maps.Keys(workloads))
	sortObjects(refs)
	return refs
}

func configFiles(p *podSpec) map[string]bool {
	result := make(map[string]bool)
	for _, v := range p.Volumes {
		if v.ConfigMap != nil {
			result[v.ConfigMap.Name] = true
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.ConfigMap != nil {
					result[s.ConfigMap.Name] = true
				}
			}
		}
	}
	p.forContainers(func(c container) {
		for _, s := range c.EnvFrom {
			if s.ConfigMapRef != nil {
				result[s.ConfigMapRef.Name] = true
			}
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil {
				result[e.ValueFrom.ConfigMapKeyRef.Name] = true
			}
		}
	})
	return result
}

func imageReports(ctx context.Context, in Input, refs []string, gaps *[]Gap) map[string]ImageReport {
	if len(refs) == 0 {
		return nil
	}
	var reports map[string]ImageReport
	if in.Images != nil {
		var extra []Gap
		var err error
		reports, extra, err = in.Images.Images(ctx, in.Cluster, refs)
		*gaps = append(*gaps, extra...)
		if err != nil {
			appendGap(gaps, CategoryImage, "image_source_failed", "The image scanner reports could not be read.", nil)
		}
	}
	missing := 0
	for _, ref := range refs {
		if report, ok := reports[ref]; !ok || report.Error != "" {
			missing++
		}
	}
	if missing > 0 {
		*gaps = append(*gaps, Gap{Category: CategoryImage, Code: "images_not_scanned", Text: "Some images have no successful scan report.", Count: missing})
	}
	return reports
}

func mergeGaps(gaps []Gap) []Gap {
	key := func(g Gap) string {
		value := string(g.Category) + "\x00" + g.Code + "\x00" + g.Text
		if g.Object != nil {
			value += "\x00" + objectKey(*g.Object)
		}
		return value
	}
	slices.SortFunc(gaps, func(a, b Gap) int { return strings.Compare(key(a), key(b)) })
	out := make([]Gap, 0, len(gaps))
	for _, gap := range gaps {
		n := len(out)
		if n > 0 && key(out[n-1]) == key(gap) {
			out[n-1].Count = max(1, out[n-1].Count) + max(1, gap.Count)
		} else {
			out = append(out, gap)
		}
	}
	return out
}

func makePlans(i *inventory, g exposureGraph, springs map[ObjectRef][]springConfig, skip []string) []*probePlan {
	var plans []*probePlan
	for _, svcKey := range slices.SortedFunc(maps.Keys(i.services), func(a, b namespaced) int {
		return strings.Compare(a.ns+"/"+a.name, b.ns+"/"+b.name)
	}) {
		svc := i.services[svcKey]
		ref := svc.ref()
		if svcKey == apiService || slices.Contains(skip, svcKey.ns) {
			continue
		}
		for _, port := range svc.Spec.Ports {
			if !validPort(port.Port) || !isTCP(port.Protocol) {
				continue
			}
			key := numberedService{svcKey, port.Port}
			backends := i.backends[key]
			if backends.unsafe || len(backends.groups) == 0 {
				appendGap(&i.gaps, CategoryEndpoint, "unsafe_or_missing_endpoints", "A Service port has missing or unverified ready Pod addresses.", &ref)
			}
			for _, b := range backends.groups {
				cfgs := springs[b.workload]
				sortAndCompact := slices.Clone(b.addrs)
				slices.Sort(sortAndCompact)
				b.addrs = slices.Compact(sortAndCompact)
				options := make(map[probeLocation]bool)
				var gateways []springConfig
				for _, cfg := range cfgs {
					c := cfg.container
					if !servesPort(c, b.port, cfg.containerCount) {
						continue
					}
					if cfg.gateway && !separateManagement(cfg, b.port) {
						gateways = append(gateways, cfg)
					}
					for _, loc := range locations(i, g, key, c, cfg, b) {
						options[loc] = true
					}
				}

				for _, loc := range slices.SortedFunc(maps.Keys(options), func(a, b probeLocation) int {
					return strings.Compare(a.base+"\x00"+a.actuator, b.base+"\x00"+b.actuator)
				}) {
					var random [16]byte
					rand.Read(random[:])
					plan := &probePlan{
						target:   Target{Namespace: svcKey.ns, Service: svcKey.name, Port: port.Port, Addrs: b.addrs, TLS: serviceTLS(port, loc.tls || g.usesTLS(key))},
						workload: b.workload, backendPort: b.port, apiAddrs: i.apiAddrs, base: loc.base,
						actuatorBase: loc.actuator, control: "/k9w-control-" + hex.EncodeToString(random[:]),
						portName: port.Name, gateways: gateways, proxySafe: !backends.unsafe && len(backends.groups) == 1,
					}
					plan.readEndpoints = func(ctx context.Context) bool { return i.verifyLegacyEndpoints(ctx, plan) }
					plans = append(plans, plan)
				}
			}
		}
	}
	return plans
}

func separateManagement(cfg springConfig, port int) bool {
	raw := cfg.properties["management.server.port"]
	if raw == "" {
		raw = cfg.properties["management.port"]
	}
	management, err := strconv.Atoi(raw)
	if err != nil || management != port {
		return false
	}
	app, err := strconv.Atoi(cfg.properties["server.port"])
	if err != nil {
		app = 8080
	}
	return port != app
}

type probeLocation struct {
	base, actuator string
	tls            bool
}

func servesPort(c container, port, count int) bool {
	if len(c.Ports) == 0 || count == 1 {
		return true
	}
	for _, p := range c.Ports {
		if p.ContainerPort == port && isTCP(p.Protocol) {
			return true
		}
	}
	return false
}

func serviceTLS(port servicePort, probeTLS bool) bool {
	return probeTLS || port.Port == 443 || port.AppProtocol == "https" || port.Name == "https" || strings.HasPrefix(port.Name, "https-")
}

func locations(i *inventory, g exposureGraph, key numberedService, c container, cfg springConfig, b backend) []probeLocation {
	props := cfg.properties
	base := props["server.servlet.contextpath"]
	if base == "" {
		base = props["spring.webflux.basepath"]
	}
	actuator := props["management.endpoints.web.basepath"]
	if actuator == "" {
		actuator = "/actuator"
	}
	if base == "/" {
		base = ""
	}
	if actuator == "/" {
		actuator = ""
	}
	management := props["management.server.port"]
	if management == "" {
		management = props["management.port"]
	}
	mport, err := strconv.Atoi(management)
	portConfigured := management != ""
	ref := b.workload
	if portConfigured && (err != nil || mport == 0 || mport < -1 || mport > 65535) {
		appendGap(&i.gaps, CategoryEndpoint, "invalid_management_port", "The Spring management port could not be interpreted.", &ref)
	}
	if validPort(mport) && !i.workloadHasPort(b.workload, mport) {
		appendGap(&i.gaps, CategoryEndpoint, "management_port_not_served", "The Spring management port is absent from the workload's ready Service endpoints.", &ref)
	}
	if !safePrefix(base) || !safePrefix(actuator) {
		appendGap(&i.gaps, CategoryEndpoint, "invalid_probe_prefix", "Spring configuration contains an unsafe or unresolved probe prefix.", &ref)
		return nil
	}
	bases := []string{base}
	if base == "" {
		bases = append(bases, g.prefixes(key)...)
	}
	tls := props["server.ssl.enabled"] == "true"
	if separateManagement(cfg, b.port) {
		tls = props["management.server.ssl.enabled"] == "true" ||
			(props["management.server.ssl.enabled"] == "" && tls)
	}
	var inferredActuator []string
	for _, p := range []*struct {
		HTTPGet *struct {
			Path, Scheme string
			Port         json.RawMessage
		}
	}{c.StartupProbe, c.LivenessProbe, c.ReadinessProbe} {
		if p == nil || p.HTTPGet == nil {
			continue
		}
		probe := p.HTTPGet
		if !portMatch(probe.Port, b.port, c.Ports) {
			continue
		}
		tls = tls || probe.Scheme == "HTTPS"
		for _, suffix := range []string{"/health/liveness", "/health/readiness", "/health", "/info"} {
			prefix, ok := strings.CutSuffix(probe.Path, suffix)
			if !ok || !safePrefix(prefix) {
				continue
			}
			if props["management.endpoints.web.basepath"] == "" && prefix != "" {
				inferredActuator = append(inferredActuator, prefix)
			}
			if app, ok := strings.CutSuffix(prefix, actuator); actuator != "" && ok && base == "" && safePrefix(app) {
				bases = append(bases, app)
			}
			break
		}
	}
	var result []probeLocation
	for _, prefix := range bases {
		managementBase := prefix + actuator
		if separateManagement(cfg, b.port) {
			managementBase = strings.TrimSuffix(props["management.server.basepath"], "/") + actuator
		}
		if !safePrefix(managementBase) {
			continue
		}
		result = append(result, probeLocation{prefix, managementBase, tls})
	}
	for _, prefix := range inferredActuator {
		result = append(result, probeLocation{base, prefix, tls})
	}
	return result
}

func portMatch(raw json.RawMessage, port int, ports []containerPort) bool {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n == port
	}
	var name string
	if json.Unmarshal(raw, &name) != nil {
		return false
	}
	for _, p := range ports {
		if p.Name == name && p.ContainerPort == port {
			return true
		}
	}
	return false
}

func (i *inventory) workloadHasPort(ref ObjectRef, port int) bool {
	return i.workloadPorts[numberedWorkload{ref, port}]
}

func (i *inventory) verifyLegacyEndpoints(ctx context.Context, p *probePlan) bool {
	ns, service := p.target.Namespace, p.target.Service
	if !dnsName(ns) || !dnsName(service) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	data, err := i.reader.Get(ctx, coreAPI+"namespaces/"+ns+"/endpoints/"+service, nil)
	var ep struct {
		Subsets []struct {
			Addresses []struct {
				IP        string
				TargetRef endpointRef
			}
			Ports []struct {
				Name     string
				Port     int
				Protocol string
			}
		}
	}
	if err != nil || json.Unmarshal(data, &ep) != nil {
		return false
	}
	ready := make(map[netip.Addr]bool)
	for _, raw := range p.target.Addrs {
		addr, ok := parseIP(raw)
		if !ok {
			return false
		}
		ready[addr] = true
	}
	var matched bool
	for _, subset := range ep.Subsets {
		for _, port := range subset.Ports {
			if port.Name != p.portName {
				continue
			}
			if port.Port != p.backendPort || !isTCP(port.Protocol) {
				return false
			}
			for _, a := range subset.Addresses {
				addr, ok := parseIP(a.IP)
				pod := i.endpointPod(ns, a.IP, a.TargetRef)
				if !ok || !ready[addr] || pod == nil || i.podOwner(pod.Metadata) != p.workload {
					return false
				}
				matched = true
			}
		}
	}
	return matched
}

type probeResults struct {
	checked  int
	answered map[string]bool
	findings []Finding
	gaps     []Gap
}

func runPlans(ctx context.Context, p Prober, plans []*probePlan, g exposureGraph, rotate map[ObjectRef][]ObjectRef, now time.Time) probeResults {
	jobs := make(chan *probePlan)
	results := make(chan probeResults, 4)
	var workers sync.WaitGroup
	for worker := 0; worker < min(4, len(plans)); worker++ {
		workers.Go(func() {
			for plan := range jobs {
				results <- runPlan(ctx, p, plan, g, rotate[plan.workload], now)
			}
		})
	}
	go func() {
		defer close(jobs)
		for _, plan := range plans {
			select {
			case <-ctx.Done():
				return
			case jobs <- plan:
			}
		}
	}()
	go func() { workers.Wait(); close(results) }()
	result := probeResults{answered: make(map[string]bool)}
	done := 0
	progress(ctx, PhaseEndpoints, done, len(plans))
	for r := range results {
		done++
		progress(ctx, PhaseEndpoints, done, len(plans))
		result.checked += r.checked
		maps.Copy(result.answered, r.answered)
		result.gaps = append(result.gaps, r.gaps...)
		result.findings = append(result.findings, r.findings...)
	}
	return result
}

func runPlan(ctx context.Context, p Prober, plan *probePlan, g exposureGraph, rotate []ObjectRef, now time.Time) probeResults {
	key := numberedService{namespaced{plan.target.Namespace, plan.target.Service}, plan.target.Port}
	ref := g.services[key.namespaced].ref()
	result := probeResults{answered: make(map[string]bool)}
	forwarding := func() {
		appendGap(&result.gaps, CategoryEndpoint, "gateway_forwarding_port", "A gateway path was skipped because the gateway could rewrite it to an unknown path.", &ref)
	}
	if !plan.forwardsSafely(plan.control) {
		forwarding()
		return result
	}
	ctx = context.WithValue(ctx, probeScopeKey{}, plan)
	probe := func(path string) (Observation, error) {
		target := plan.target
		target.Path = path
		target.Addrs = slices.Clone(target.Addrs)
		obs, err := p.Probe(ctx, target)
		if err == nil {
			result.checked++
		}
		return obs, err
	}
	control, err := probe(plan.control)
	if err != nil {
		result.gap(ref, err)
		return result
	}
	// A refused control says nothing about the fixed paths: an application that
	// asks for a login everywhere except /actuator/** is the case to find.
	for _, spec := range probeSpecs {
		path := plan.path(spec)
		if !plan.forwardsSafely(path) {
			forwarding()
			continue
		}
		obs, err := probe(path)
		if err != nil {
			result.gap(ref, err)
			if errors.Is(err, ErrNotProbed) || ctx.Err() != nil {
				break
			}
			continue
		}
		if obs.Status >= 500 || obs.Status == http.StatusTooManyRequests {
			appendGap(&result.gaps, CategoryEndpoint, "probe_inconclusive", "An endpoint answered with a temporary error.", &ref)
			continue
		}
		result.answered[endpointKey(key.ns, key.name, key.port, path)] = true
		if obs.Status != 200 || obs.Fingerprint != spec.fingerprint || obs.Fingerprint == control.Fingerprint {
			continue
		}
		if spec.rule != "actuator-index" {
			f := endpointFinding(spec.rule, spec.title, obs.Fingerprint, path, obs.Status, true, plan.workload, key, g, rotate, now)
			result.findings = append(result.findings, f)
			continue
		}
		for _, item := range indexOnly {
			if !slices.Contains(obs.Links, item.name) {
				continue
			}
			indexedPath := plan.actuatorBase + "/" + item.name
			f := endpointFinding(item.rule, item.title, obs.Fingerprint, indexedPath, obs.Status, false, plan.workload, key, g, rotate, now)
			f.Endpoint.Path = path
			f.Evidence = append(f.Evidence, "listed in the index, not requested")
			result.findings = append(result.findings, f)
		}
	}
	return result
}

func (r *probeResults) gap(ref ObjectRef, err error) {
	if errors.Is(err, ErrNotProbed) {
		appendGap(&r.gaps, CategoryEndpoint, "not_probed", "The cluster service proxy is unavailable or its destination could not be verified.", &ref)
	} else if errors.Is(err, errUnsafeTarget) {
		appendGap(&r.gaps, CategoryEndpoint, "probe_target_refused", "The prober refused an unverified target address or path.", &ref)
	} else {
		appendGap(&r.gaps, CategoryEndpoint, "probe_failed", "An endpoint could not be checked from inside the cluster.", &ref)
	}
}

func endpointKey(ns, service string, port int, path string) string {
	return ns + "/" + service + ":" + strconv.Itoa(port) + path
}

func endpointFinding(rule, title, fingerprint, path string, status int, confirmed bool, ref ObjectRef, key numberedService, g exposureGraph, rotate []ObjectRef, now time.Time) Finding {
	reached := g.exposure(key, path)
	detail := endpointKey(key.ns, key.name, key.port, path)
	f := newFinding(rule, CategoryEndpoint, endpointSeverity(rule, reached.exposure, confirmed), reached.exposure, ref, detail, now)
	f.Confirmed, f.Title, f.Rotate = confirmed, title, rotate
	f.Endpoint = &Endpoint{Service: key.name, Port: key.port, Path: path, PublicPath: reached.path, Via: reached.via, Status: status, Fingerprint: fingerprint}

	f.Evidence = append(f.Evidence, "Exposure is derived from the cluster configuration.")
	f.Evidence = append(f.Evidence, reached.evidence...)
	return f
}
