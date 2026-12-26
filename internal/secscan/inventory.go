package secscan

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const (
	appsAPI = "/apis/apps/v1/"
	coreAPI = "/api/v1/"
	rbacAPI = "/apis/rbac.authorization.k8s.io/v1/"
)

type metadata struct {
	Name, Namespace, UID string
	Labels, Annotations  map[string]string
	OwnerReferences      []struct {
		Kind, Name string
		Controller bool
	}
}

func (m metadata) key() namespaced { return namespaced{m.Namespace, m.Name} }

type namespaced struct{ ns, name string }

type numberedService struct {
	namespaced
	port int
}

type namedRef struct{ Name string }

type valueRef struct {
	Name, Key string
}

type valueFrom struct {
	SecretKeyRef, ConfigMapKeyRef *valueRef
}

type envVar struct {
	Name, Value string
	ValueFrom   *valueFrom
}

type envSource struct {
	Prefix                  string
	SecretRef, ConfigMapRef *namedRef
}

type volumeSource struct {
	Secret    *struct{ SecretName string }
	ConfigMap *namedRef
	HostPath  *struct{}
	Projected *struct {
		Sources []struct {
			Secret, ConfigMap   *namedRef
			ServiceAccountToken *struct{}
		}
	}
}

type credentialsContext struct {
	RunAsNonRoot *bool
	RunAsUser    *int64
}

type containerContext struct {
	credentialsContext
	Privileged, AllowPrivilegeEscalation *bool
	Capabilities                         *struct{ Add, Drop []string }
}

type containerPort struct {
	Name, Protocol string
	ContainerPort  int
}

type container struct {
	Name, Image                                 string
	Env                                         []envVar
	EnvFrom                                     []envSource
	Ports                                       []containerPort
	SecurityContext                             containerContext
	StartupProbe, LivenessProbe, ReadinessProbe *struct {
		HTTPGet *struct {
			Path, Scheme string
			Port         json.RawMessage
		}
	}
}

type podSpec struct {
	Containers, InitContainers, EphemeralContainers []container
	Volumes                                         []volumeSource
	HostNetwork, HostPID, HostIPC                   bool
	ServiceAccountName                              string
	AutomountServiceAccountToken                    *bool
	SecurityContext                                 credentialsContext
}

func (p *podSpec) forContainers(fn func(container)) {
	for _, group := range [][]container{p.Containers, p.InitContainers, p.EphemeralContainers} {
		for _, c := range group {
			fn(c)
		}
	}
}

type pod struct {
	Metadata metadata
	Spec     podSpec
	Status   struct {
		Phase, PodIP string
		PodIPs       []struct{ IP string }
	}
}

type template struct{ Spec podSpec }

type controller struct {
	Metadata metadata
	Spec     struct {
		Template    template
		JobTemplate struct {
			Spec struct{ Template template }
		}
	}
}

type workload struct {
	ref  ObjectRef
	spec *podSpec
}

type service struct {
	Metadata metadata
	Spec     struct {
		Type, ClusterIP string
		ClusterIPs      []string
		Selector        map[string]string
		Ports           []servicePort
	}
}

type servicePort struct {
	Name, Protocol, AppProtocol string
	Port, NodePort              int
	TargetPort                  json.RawMessage
}

func (s service) ref() ObjectRef {
	return ObjectRef{Kind: "Service", Namespace: s.Metadata.Namespace, Name: s.Metadata.Name}
}

type endpointRef struct{ Kind, Name, Namespace, UID string }

type endpointSlice struct {
	Metadata    metadata
	AddressType string
	Ports       []struct {
		Name, Protocol string
		Port           int
	}
	Endpoints []struct {
		Addresses  []string
		Conditions struct{ Ready, Terminating *bool }
		TargetRef  endpointRef
	}
}

type backend struct {
	workload ObjectRef
	port     int
	addrs    []string
}

type numberedWorkload struct {
	workload ObjectRef
	port     int
}

type serviceBackends struct {
	groups []backend
	unsafe bool
}

type configMap struct {
	Data map[string]string
}

type account struct {
	Metadata                     metadata
	AutomountServiceAccountToken *bool
}

type policyRule struct {
	Verbs, APIGroups, Resources, NonResourceURLs, ResourceNames []string
}

type role struct {
	Metadata metadata
	Rules    []policyRule
}

type subject struct{ Kind, Name, Namespace string }

type binding struct {
	Metadata metadata
	RoleRef  struct{ Kind, Name string }
	Subjects []subject
}

type inventory struct {
	reader              Reader
	read                int
	gaps                []Gap
	pods                map[namespaced]*pod
	owners              map[ObjectRef]ObjectRef
	podSpecs            map[ObjectRef][]*podSpec
	workloads           map[ObjectRef]workload
	services            map[namespaced]service
	backends            map[numberedService]serviceBackends
	workloadPorts       map[numberedWorkload]bool
	images              map[string][]ObjectRef
	apiAddrs            map[netip.Addr]bool
	podHosts            map[netip.Addr]bool
	ingresses           []ingress
	httpRoutes          []httpRoute
	configs             map[namespaced]*configMap
	netPolicies         map[string]bool
	networkPoliciesRead bool
	accounts            map[namespaced]account
	roles               map[ObjectRef]role
	bindings            []binding
}

func appendGap(gaps *[]Gap, category Category, code, message string, object *ObjectRef) {
	*gaps = append(*gaps, Gap{Category: category, Code: code, Text: message, Object: object})
}

func readInventory(ctx context.Context, reader Reader) *inventory {
	i := &inventory{reader: reader,
		podSpecs: make(map[ObjectRef][]*podSpec), pods: make(map[namespaced]*pod), owners: make(map[ObjectRef]ObjectRef),
		workloads: make(map[ObjectRef]workload), services: make(map[namespaced]service),
		backends: make(map[numberedService]serviceBackends), workloadPorts: make(map[numberedWorkload]bool), images: make(map[string][]ObjectRef), apiAddrs: make(map[netip.Addr]bool),
		podHosts: make(map[netip.Addr]bool), configs: make(map[namespaced]*configMap),
		netPolicies: make(map[string]bool), accounts: make(map[namespaced]account),
		roles: make(map[ObjectRef]role),
	}
	for _, resource := range []struct{ path, group, kind string }{
		{appsAPI + "deployments", "apps", "Deployment"},
		{appsAPI + "statefulsets", "apps", "StatefulSet"},
		{appsAPI + "daemonsets", "apps", "DaemonSet"},
		{"/apis/batch/v1/cronjobs", "batch", "CronJob"},
	} {
		list(ctx, i, resource.path, resource.group, resource.kind, CategoryConfig, func(c controller) {
			ref := object(resource.group, resource.kind, c.Metadata)
			spec := &c.Spec.Template.Spec
			if ref.Kind == "CronJob" {
				spec = &c.Spec.JobTemplate.Spec.Template.Spec
			}
			i.workloads[ref] = workload{ref, spec}
		})
	}
	for _, resource := range []struct{ path, group, kind string }{
		{appsAPI + "replicasets", "apps", "ReplicaSet"},
		{"/apis/batch/v1/jobs", "batch", "Job"},
	} {
		list(ctx, i, resource.path, resource.group, resource.kind, CategoryConfig, func(c struct{ Metadata metadata }) {
			own := owner(c.Metadata)
			if own.Kind != "" {
				i.owners[object(resource.group, resource.kind, c.Metadata)] = own
			}
		})
	}
	list(ctx, i, coreAPI+"pods", "", "Pod", CategoryEndpoint, func(p pod) {
		ref := i.podOwner(p.Metadata)
		if _, ok := i.workloads[ref]; !ok {
			i.workloads[ref] = workload{ref, &p.Spec}
		}
		if p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed" {
			if !reflect.DeepEqual(i.workloads[ref].spec, &p.Spec) &&
				!slices.ContainsFunc(i.podSpecs[ref], func(existing *podSpec) bool { return reflect.DeepEqual(existing, &p.Spec) }) {
				i.podSpecs[ref] = append(i.podSpecs[ref], &p.Spec)
			}
			p.Spec.forContainers(func(c container) {
				if c.Image != "" && !slices.Contains(i.images[c.Image], ref) {
					i.images[c.Image] = append(i.images[c.Image], ref)
				}
			})
			if p.Spec.HostNetwork {
				for _, addr := range podIPs(&p) {
					i.podHosts[addr] = true
				}
			}
			// The template supplies checks and configuration for controller-managed pods.
			// Keep only the fields needed to validate an endpoint's identity.
			i.pods[p.Metadata.key()] = &pod{Metadata: metadata{
				Name: p.Metadata.Name, Namespace: p.Metadata.Namespace, UID: p.Metadata.UID,
				OwnerReferences: p.Metadata.OwnerReferences,
			}, Spec: podSpec{HostNetwork: p.Spec.HostNetwork}, Status: p.Status}
		}
	})
	list(ctx, i, coreAPI+"services", "", "Service", CategoryEndpoint, func(s service) {
		i.services[s.Metadata.key()] = s
		if s.Metadata.key() == apiService {
			for _, raw := range append(s.Spec.ClusterIPs, s.Spec.ClusterIP) {
				if addr, ok := parseIP(raw); ok {
					i.apiAddrs[addr] = true
				}
			}
		}
	})
	list(ctx, i, "/apis/discovery.k8s.io/v1/endpointslices", "discovery.k8s.io", "EndpointSlice", CategoryEndpoint, i.addSlice)
	list(ctx, i, "/apis/networking.k8s.io/v1/ingresses", "networking.k8s.io", "Ingress", CategoryEndpoint, func(v ingress) {
		i.ingresses = append(i.ingresses, v)
	})
	addHTTPRoute := func(v httpRoute) { i.httpRoutes = append(i.httpRoutes, v) }
	gapStart := len(i.gaps)
	notServed := func() bool { return len(i.gaps) == gapStart+1 && i.gaps[gapStart].Code == "not_served" }
	list(ctx, i, "/apis/gateway.networking.k8s.io/v1/httproutes", "gateway.networking.k8s.io", "HTTPRoute", CategoryEndpoint, addHTTPRoute)
	if notServed() {
		i.gaps = i.gaps[:gapStart]
		list(ctx, i, "/apis/gateway.networking.k8s.io/v1beta1/httproutes", "gateway.networking.k8s.io", "HTTPRoute", CategoryEndpoint, addHTTPRoute)
		if notServed() { // no Gateway API in this cluster, so no route to miss
			i.gaps = i.gaps[:gapStart]
		}
	}
	i.networkPoliciesRead = list(ctx, i, "/apis/networking.k8s.io/v1/networkpolicies", "networking.k8s.io", "NetworkPolicy", CategoryConfig, func(v struct{ Metadata metadata }) {
		i.netPolicies[v.Metadata.Namespace] = true
	})
	list(ctx, i, coreAPI+"serviceaccounts", "", "ServiceAccount", CategoryAccess, func(v account) {
		i.accounts[v.Metadata.key()] = v
	})
	for _, resource := range []struct{ path, kind string }{
		{"roles", "Role"}, {"clusterroles", "ClusterRole"},
	} {
		list(ctx, i, rbacAPI+resource.path, "rbac.authorization.k8s.io", resource.kind, CategoryAccess, func(v role) {
			i.roles[object("rbac.authorization.k8s.io", resource.kind, v.Metadata)] = v
		})
	}
	for _, resource := range []struct{ path, kind string }{
		{"rolebindings", "RoleBinding"}, {"clusterrolebindings", "ClusterRoleBinding"},
	} {
		list(ctx, i, rbacAPI+resource.path, "rbac.authorization.k8s.io", resource.kind, CategoryAccess, func(v binding) {
			i.bindings = append(i.bindings, v)
		})
	}
	return i
}

func list[T any](ctx context.Context, i *inventory, path, group, kind string, category Category, add func(T)) bool {
	q := url.Values{"limit": {"200"}}
	seen := make(map[string]bool)
	ref := ObjectRef{Group: group, Kind: kind}
	for ctx.Err() == nil {
		data, err := i.reader.Get(ctx, path, q)
		if err != nil {
			readGap(&i.gaps, category, &ref, err)
			return false
		}
		var page struct {
			Metadata struct{ Continue string }
			Items    []T
		}
		if json.Unmarshal(data, &page) != nil || page.Items == nil {
			appendGap(&i.gaps, category, "invalid_inventory", "The API returned an unreadable list.", &ref)
			return false
		}
		i.read++
		for _, item := range page.Items {
			add(item)
		}
		next := page.Metadata.Continue
		if next == "" {
			return true
		}
		if seen[next] {
			appendGap(&i.gaps, category, "incomplete_inventory", "The API repeated a page token.", &ref)
			return false
		}
		seen[next] = true
		q.Set("continue", next)
	}
	return false
}

func readGap(gaps *[]Gap, category Category, ref *ObjectRef, err error) {
	switch {
	case apierrors.IsForbidden(err):
		appendGap(gaps, category, "read_forbidden", "The cluster credential cannot read this resource.", ref)
	case apierrors.IsNotFound(err):
		appendGap(gaps, category, "not_served", "The API does not serve this resource, or the resource is missing.", ref)
	default:
		appendGap(gaps, category, "read_failed", "The cluster API could not read this resource.", ref)
	}
}

func object(group, kind string, m metadata) ObjectRef {
	return ObjectRef{Group: group, Kind: kind, Namespace: m.Namespace, Name: m.Name}
}

func owner(m metadata) ObjectRef {
	for _, r := range m.OwnerReferences {
		if !r.Controller {
			continue
		}
		group := ""
		switch r.Kind {
		case "ReplicaSet", "Deployment", "StatefulSet", "DaemonSet":
			group = "apps"
		case "Job", "CronJob":
			group = "batch"
		}
		return ObjectRef{Group: group, Kind: r.Kind, Namespace: m.Namespace, Name: r.Name}
	}
	return ObjectRef{}
}

func (i *inventory) podOwner(m metadata) ObjectRef {
	ref := owner(m)
	if ref.Kind == "" {
		return object("", "Pod", m)
	}
	if parent, ok := i.owners[ref]; ok {
		return parent
	}
	return ref
}

var apiService = namespaced{"default", "kubernetes"}

func podIPs(p *pod) []netip.Addr {
	var result []netip.Addr
	for _, ip := range p.Status.PodIPs {
		if a, ok := parseIP(ip.IP); ok {
			result = append(result, a)
		}
	}
	if a, ok := parseIP(p.Status.PodIP); ok && !slices.Contains(result, a) {
		result = append(result, a)
	}
	return result
}

func parseIP(raw string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(raw)
	return a.Unmap(), err == nil && a.Zone() == ""
}

func (i *inventory) endpointPod(ns, raw string, ref endpointRef) *pod {
	if ref.Kind != "Pod" || (ref.Namespace != "" && ref.Namespace != ns) {
		return nil
	}
	p := i.pods[namespaced{ns, ref.Name}]
	addr, ok := parseIP(raw)
	if !ok || p == nil || p.Spec.HostNetwork || i.podHosts[addr] ||
		(ref.UID != "" && ref.UID != p.Metadata.UID) || !slices.Contains(podIPs(p), addr) {
		return nil
	}
	return p
}

func (i *inventory) addSlice(slice endpointSlice) {
	key := namespaced{slice.Metadata.Namespace, slice.Metadata.Labels["kubernetes.io/service-name"]}
	if key == apiService {
		for _, ep := range slice.Endpoints {
			for _, raw := range ep.Addresses {
				if addr, ok := parseIP(raw); ok {
					i.apiAddrs[addr] = true
				}
			}
		}
		return
	}
	svc, ok := i.services[key]
	if !ok || svc.Spec.Type == "ExternalName" {
		return
	}
	for _, sp := range svc.Spec.Ports {
		if !isTCP(sp.Protocol) {
			continue
		}
		for _, port := range slice.Ports {
			if port.Name != sp.Name || !isTCP(port.Protocol) || !validPort(port.Port) {
				continue
			}
			number := numberedService{key, sp.Port}
			targets := i.backends[number]
			for _, ep := range slice.Endpoints {
				if (ep.Conditions.Ready != nil && !*ep.Conditions.Ready) || yes(ep.Conditions.Terminating) {
					continue
				}
				for _, addr := range ep.Addresses {
					p := i.endpointPod(key.ns, addr, ep.TargetRef)
					if p == nil || (slice.AddressType != "" && slice.AddressType != "IPv4" && slice.AddressType != "IPv6") {
						targets.unsafe = true
						continue
					}
					ref := i.podOwner(p.Metadata)
					targets.add(ref, port.Port, addr)
					i.workloadPorts[numberedWorkload{ref, port.Port}] = true
				}
			}
			i.backends[number] = targets
		}
	}
}

func (s *serviceBackends) add(ref ObjectRef, port int, addr string) {
	for idx := range s.groups {
		b := &s.groups[idx]
		if b.workload == ref && b.port == port {
			b.addrs = append(b.addrs, addr)
			return
		}
	}
	s.groups = append(s.groups, backend{ref, port, []string{addr}})
}

func yes(v *bool) bool           { return v != nil && *v }
func isTCP(protocol string) bool { return protocol == "" || protocol == "TCP" }
func validPort(p int) bool       { return p > 0 && p <= 65535 }

func (i *inventory) config(ctx context.Context, ns, name string) *configMap {
	key := namespaced{ns, name}
	if result, ok := i.configs[key]; ok {
		return result
	}
	ref := ObjectRef{Kind: "ConfigMap", Namespace: ns, Name: name}
	if !dnsName(ns) || !dnsName(name) {
		appendGap(&i.gaps, CategoryConfig, "invalid_reference", "A ConfigMap reference was invalid.", nil)
		return nil
	}
	data, err := i.reader.Get(ctx, coreAPI+"namespaces/"+ns+"/configmaps/"+name, nil)
	i.configs[key] = nil
	var result configMap
	if err != nil {
		readGap(&i.gaps, CategoryConfig, &ref, err)
	} else if json.Unmarshal(data, &result) != nil {
		appendGap(&i.gaps, CategoryConfig, "invalid_inventory", "The API returned an unreadable ConfigMap.", &ref)
	} else {
		i.configs[key] = &result
		return &result
	}
	return nil
}

func configRefs(p *podSpec, ns string) []ObjectRef {
	refs := make(map[ObjectRef]bool)
	add := func(kind, name string) {
		if name != "" {
			refs[ObjectRef{Kind: kind, Namespace: ns, Name: name}] = true
		}
	}
	p.forContainers(func(c container) {
		for _, e := range c.Env {
			if e.ValueFrom == nil {
				continue
			}
			if r := e.ValueFrom.SecretKeyRef; r != nil {
				add("Secret", r.Name)
			}
			if r := e.ValueFrom.ConfigMapKeyRef; r != nil {
				add("ConfigMap", r.Name)
			}
		}
		for _, s := range c.EnvFrom {
			if s.SecretRef != nil {
				add("Secret", s.SecretRef.Name)
			}
			if s.ConfigMapRef != nil {
				add("ConfigMap", s.ConfigMapRef.Name)
			}
		}
	})
	for _, v := range p.Volumes {
		if v.Secret != nil {
			add("Secret", v.Secret.SecretName)
		}
		if v.ConfigMap != nil {
			add("ConfigMap", v.ConfigMap.Name)
		}
		if v.Projected == nil {
			continue
		}
		for _, s := range v.Projected.Sources {
			if s.Secret != nil {
				add("Secret", s.Secret.Name)
			}
			if s.ConfigMap != nil {
				add("ConfigMap", s.ConfigMap.Name)
			}
		}
	}
	out := make([]ObjectRef, 0, len(refs))
	for ref := range refs {
		out = append(out, ref)
	}
	sortObjects(out)
	return out
}

func sortObjects(out []ObjectRef) {
	slices.SortFunc(out, func(a, b ObjectRef) int { return strings.Compare(objectKey(a), objectKey(b)) })
}

func objectKey(o ObjectRef) string {
	return o.Group + "\x00" + o.Kind + "\x00" + o.Namespace + "\x00" + o.Name
}

var errInventory = errors.New("secscan: no cluster inventory could be read")
