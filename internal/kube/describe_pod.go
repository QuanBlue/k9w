package kube

// Ported from k8s.io/kubectl/pkg/describe (pods, containers, volumes, pod
// templates) and k8s.io/kubectl/pkg/util/qos, Copyright The Kubernetes
// Authors, Apache License 2.0.

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

func (d *describer) pod() {
	pod := d.obj
	spec, status := mapAt(pod, "spec"), mapAt(pod, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	if has(spec, "priority") {
		d.w(level0, "Priority:\t%d\n", num(spec, "priority"))
	}
	if s := str(spec, "priorityClassName"); s != "" {
		d.w(level0, "Priority Class Name:\t%s\n", s)
	}
	if s := str(spec, "runtimeClassName"); s != "" {
		d.w(level0, "Runtime Class Name:\t%s\n", s)
	}
	if s := str(spec, "serviceAccountName"); s != "" {
		d.w(level0, "Service Account:\t%s\n", s)
	}
	if n := str(spec, "nodeName"); n == "" {
		d.w(level0, "Node:\t<none>\n")
	} else {
		d.w(level0, "Node:\t%s\n", n+"/"+str(status, "hostIP"))
	}
	if s := str(status, "startTime"); s != "" {
		d.w(level0, "Start Time:\t%s\n", d.date(s))
	}
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	phase := str(status, "phase")
	if del := str(pod, "metadata", "deletionTimestamp"); del != "" && phase != "Failed" && phase != "Succeeded" {
		d.w(level0, "Status:\tTerminating (lasts %s)\n", d.since(del))
		d.w(level0, "Termination Grace Period:\t%ds\n", num(pod, "metadata", "deletionGracePeriodSeconds"))
	} else {
		d.w(level0, "Status:\t%s\n", phase)
	}
	if s := str(status, "reason"); s != "" {
		d.w(level0, "Reason:\t%s\n", s)
	}
	if s := str(status, "message"); s != "" {
		d.w(level0, "Message:\t%s\n", s)
	}
	if sp := mapAt(spec, "securityContext", "seccompProfile"); sp != nil {
		d.w(level0, "SeccompProfile:\t%s\n", str(sp, "type"))
		if str(sp, "type") == "Localhost" {
			d.w(level0, "LocalhostProfile:\t%s\n", str(sp, "localhostProfile"))
		}
	}
	d.w(level0, "IP:\t%s\n", str(status, "podIP"))
	if ips := listAt(status, "podIPs"); len(ips) == 0 {
		d.w(level0, "IPs:\t<none>\n")
	} else {
		d.w(level0, "IPs:\n")
		for _, ip := range ips {
			d.w(level1, "IP:\t%s\n", str(ip, "ip"))
		}
	}
	if c := controller(pod); c != "" {
		d.w(level0, "Controlled By:\t%s\n", c)
	}
	if s := str(status, "nominatedNodeName"); s != "" {
		d.w(level0, "NominatedNodeName:\t%s\n", s)
	}
	if res := mapAt(spec, "resources"); res != nil {
		d.w(level0, "Resources:\n")
		d.resources(res, level1)
	}
	resolve := func(e map[string]any) string {
		// kubectl resolves only the fields its scheme can convert.
		switch str(e, "valueFrom", "fieldRef", "fieldPath") {
		case "metadata.name":
			return d.name()
		case "metadata.namespace":
			return d.namespace()
		}
		return ""
	}
	if len(listAt(spec, "initContainers")) > 0 {
		d.containers("Init Containers", listAt(spec, "initContainers"), listAt(status, "initContainerStatuses"), resolve, "")
	}
	d.containers("Containers", listAt(spec, "containers"), listAt(status, "containerStatuses"), resolve, "")
	if ec := listAt(spec, "ephemeralContainers"); len(ec) > 0 {
		d.containers("Ephemeral Containers", ec, listAt(status, "ephemeralContainerStatuses"), resolve, "")
	}
	if gates := listAt(spec, "readinessGates"); len(gates) > 0 {
		d.w(level0, "Readiness Gates:\n  Type\tStatus\n")
		for _, g := range gates {
			st := "<none>"
			for _, c := range listAt(status, "conditions") {
				if str(c, "type") == str(g, "conditionType") {
					st = str(c, "status")
					break
				}
			}
			d.w(level1, "%v \t%v \n", str(g, "conditionType"), st)
		}
	}
	if conds := listAt(status, "conditions"); len(conds) > 0 {
		d.w(level0, "Conditions:\n  Type\tStatus\n")
		for _, c := range conds {
			d.w(level1, "%v \t%v \n", str(c, "type"), str(c, "status"))
		}
	}
	d.volumes(listAt(spec, "volumes"), "")
	d.w(level0, "QoS Class:\t%s\n", podQOS(pod))
	d.labels("Node-Selectors", strMap(spec, "nodeSelector"))
	d.tolerations("Tolerations", listAt(spec, "tolerations"))
	d.topologySpread(listAt(spec, "topologySpreadConstraints"), "")
	if sg := mapAt(spec, "schedulingGroup"); sg != nil {
		d.w(level0, "SchedulingGroup:\n")
		d.w(level1, "PodGroupName:\t%s\n", str(sg, "podGroupName"))
	}
}

// tolerations is printTolerationsMultilineWithIndent.
func (d *describer) tolerations(title string, tols []any) {
	d.w(level0, "%s:\t", title)
	if len(tols) == 0 {
		d.line("<none>")
		return
	}
	tols = slices.Clone(tols)
	slices.SortStableFunc(tols, func(a, b any) int { return strings.Compare(str(a, "key"), str(b, "key")) })
	for i, t := range tols {
		if i != 0 {
			d.w(level0, "%s", "")
			d.w(level0, "%s", "\t")
		}
		key, value, effect := str(t, "key"), str(t, "value"), str(t, "effect")
		d.w(level0, "%s", key)
		if value != "" {
			d.w(level0, "=%s", value)
		}
		if effect != "" {
			d.w(level0, ":%s", effect)
		}
		// "operator: Exists" alone tolerates everything.
		if str(t, "operator") == "Exists" && value == "" {
			if key != "" || effect != "" {
				d.w(level0, " op=Exists")
			} else {
				d.w(level0, "op=Exists")
			}
		}
		if has(t, "tolerationSeconds") {
			d.w(level0, " for %ds", num(t, "tolerationSeconds"))
		}
		d.w(level0, "\n")
	}
}

func (d *describer) topologySpread(tscs []any, space string) {
	if len(tscs) == 0 {
		return
	}
	tscs = slices.Clone(tscs)
	slices.SortStableFunc(tscs, func(a, b any) int { return strings.Compare(str(a, "topologyKey"), str(b, "topologyKey")) })
	d.w(level0, "%sTopology Spread Constraints:\t", space)
	for i, t := range tscs {
		if i != 0 {
			d.w(level0, "%s", space)
			d.w(level0, "%s", "\t")
		}
		d.w(level0, "%s:", str(t, "topologyKey"))
		d.w(level0, "%v", str(t, "whenUnsatisfiable"))
		d.w(level0, " when max skew %d is exceeded", num(t, "maxSkew"))
		if has(t, "labelSelector") {
			d.w(level0, " for selector %s", formatLabelSelector(get(t, "labelSelector")))
		}
		d.w(level0, "\n")
	}
}

// podTemplate is DescribePodTemplate.
func (d *describer) podTemplate(tpl map[string]any) {
	d.w(level0, "Pod Template:\n")
	if tpl == nil {
		d.w(level1, "<unset>")
		return
	}
	spec := mapAt(tpl, "spec")
	d.labels("  Labels", strMap(tpl, "metadata", "labels"))
	if ann := strMap(tpl, "metadata", "annotations"); len(ann) > 0 {
		d.annotations("  Annotations", ann)
	}
	if s := str(spec, "serviceAccountName"); s != "" {
		d.w(level1, "Service Account:\t%s\n", s)
	}
	if ic := listAt(spec, "initContainers"); len(ic) > 0 {
		d.containers("Init Containers", ic, nil, nil, "  ")
	}
	d.containers("Containers", listAt(spec, "containers"), nil, nil, "  ")
	d.volumes(listAt(spec, "volumes"), "  ")
	d.topologySpread(listAt(spec, "topologySpreadConstraints"), "  ")
	if s := str(spec, "priorityClassName"); s != "" {
		d.w(level1, "Priority Class Name:\t%s\n", s)
	}
	d.labels("  Node-Selectors", strMap(spec, "nodeSelector"))
	d.tolerations("  Tolerations", listAt(spec, "tolerations"))
	if sg := mapAt(spec, "schedulingGroup"); sg != nil {
		d.w(level0, "  SchedulingGroup:\n")
		d.w(level1, "PodGroupName:\t%s\n", str(sg, "podGroupName"))
	}
}

func (d *describer) containers(label string, containers, statuses []any, resolve func(map[string]any) string, space string) {
	byName := map[string]map[string]any{}
	for _, s := range statuses {
		if m, ok := s.(map[string]any); ok {
			byName[str(m, "name")] = m
		}
	}
	none := ""
	if len(containers) == 0 {
		none = " <none>"
	}
	d.w(level0, "%s%s:%s\n", space, label, none)
	for _, c := range containers {
		cm, _ := c.(map[string]any)
		st, ok := byName[str(cm, "name")]
		nameIndent := ""
		if space != "" {
			nameIndent = " "
		}
		d.w(level1, "%s%v:\n", nameIndent, str(cm, "name"))
		if ok {
			d.w(level2, "Container ID:\t%s\n", str(st, "containerID"))
		}
		d.w(level2, "Image:\t%s\n", str(cm, "image"))
		if ok {
			d.w(level2, "Image ID:\t%s\n", str(st, "imageID"))
		}
		ports, hostPorts := containerPorts(listAt(cm, "ports"))
		if strings.Contains(ports, ",") {
			d.w(level2, "Ports:\t%s\n", ports)
		} else {
			d.w(level2, "Port:\t%s\n", stringOrNone(ports))
		}
		if strings.Contains(hostPorts, ",") {
			d.w(level2, "Host Ports:\t%s\n", hostPorts)
		} else {
			d.w(level2, "Host Port:\t%s\n", stringOrNone(hostPorts))
		}
		if sp := mapAt(cm, "securityContext", "seccompProfile"); sp != nil {
			d.w(level2, "SeccompProfile:\t%s\n", str(sp, "type"))
			if str(sp, "type") == "Localhost" {
				d.w(level3, "LocalhostProfile:\t%s\n", str(sp, "localhostProfile"))
			}
		}
		for _, part := range []struct{ key, title string }{{"command", "Command"}, {"args", "Args"}} {
			if l := strList(cm, part.key); len(l) > 0 {
				d.w(level2, "%s:\n", part.title)
				for _, c := range l {
					for _, s := range strings.Split(c, "\n") {
						d.w(level3, "%s\n", s)
					}
				}
			}
		}
		if ok {
			d.containerState("State", mapAt(st, "state"))
			if has(st, "lastState", "terminated") {
				d.containerState("Last State", mapAt(st, "lastState"))
			}
			d.w(level2, "Ready:\t%v\n", printBool(boolAt(st, "ready")))
			d.w(level2, "Restart Count:\t%d\n", num(st, "restartCount"))
		}
		d.resources(mapAt(cm, "resources"), level2)
		for _, p := range []struct{ key, title string }{{"livenessProbe", "Liveness"}, {"readinessProbe", "Readiness"}, {"startupProbe", "Startup"}} {
			if pr := mapAt(cm, p.key); pr != nil {
				d.w(level2, "%s:\t%s\n", p.title, describeProbe(pr))
			}
		}
		if ef := listAt(cm, "envFrom"); len(ef) > 0 {
			d.envFrom(ef)
		}
		d.env(cm, resolve)
		d.mounts(cm)
	}
}

func containerPorts(ports []any) (string, string) {
	var cp, hp []string
	for _, p := range ports {
		proto := str(p, "protocol")
		if proto == "" {
			proto = "TCP" // the API server's default, which kubectl shows
		}
		suffix := ""
		if n := str(p, "name"); n != "" {
			suffix = " (" + n + ")"
		}
		cp = append(cp, fmt.Sprintf("%d/%s%s", num(p, "containerPort"), proto, suffix))
		hp = append(hp, fmt.Sprintf("%d/%s%s", num(p, "hostPort"), proto, suffix))
	}
	return strings.Join(cp, ", "), strings.Join(hp, ", ")
}

func (d *describer) containerState(name string, state map[string]any) {
	switch {
	case has(state, "running"):
		d.w(level2, "%s:\tRunning\n", name)
		d.w(level3, "Started:\t%v\n", d.date(str(state, "running", "startedAt")))
	case has(state, "waiting"):
		d.w(level2, "%s:\tWaiting\n", name)
		if r := str(state, "waiting", "reason"); r != "" {
			d.w(level3, "Reason:\t%s\n", r)
		}
	case has(state, "terminated"):
		t := mapAt(state, "terminated")
		d.w(level2, "%s:\tTerminated\n", name)
		if r := str(t, "reason"); r != "" {
			d.w(level3, "Reason:\t%s\n", r)
		}
		if m := str(t, "message"); m != "" {
			d.w(level3, "Message:\t%s\n", m)
		}
		d.w(level3, "Exit Code:\t%d\n", num(t, "exitCode"))
		if s := num(t, "signal"); s > 0 {
			d.w(level3, "Signal:\t%d\n", s)
		}
		d.w(level3, "Started:\t%s\n", d.date(str(t, "startedAt")))
		d.w(level3, "Finished:\t%s\n", d.date(str(t, "finishedAt")))
	default:
		d.w(level2, "%s:\tWaiting\n", name)
	}
}

// resources is describeResources: limits, then requests.
func (d *describer) resources(res map[string]any, level int) {
	for _, part := range []struct{ key, title string }{{"limits", "Limits"}, {"requests", "Requests"}} {
		m := mapAt(res, part.key)
		if len(m) > 0 {
			d.w(level, "%s:\n", part.title)
		}
		for _, k := range sortedKeys(m) {
			d.w(level+1, "%s:\t%s\n", k, qtyString(m[k]))
		}
	}
}

// describeProbe is DescribeProbe.
func describeProbe(p map[string]any) string {
	attrs := fmt.Sprintf("delay=%ds timeout=%ds period=%ds successThreshold=%d failureThreshold=%d",
		num(p, "initialDelaySeconds"), num(p, "timeoutSeconds"), num(p, "periodSeconds"),
		num(p, "successThreshold"), num(p, "failureThreshold"))
	switch {
	case has(p, "exec"):
		return fmt.Sprintf("exec %v %s", goList(strList(p, "exec", "command")), attrs)
	case has(p, "httpGet"):
		h := mapAt(p, "httpGet")
		u := &url.URL{Scheme: strings.ToLower(str(h, "scheme"))}
		if port := str(h, "port"); port != "" {
			u.Host = net.JoinHostPort(str(h, "host"), port)
		} else {
			u.Host = str(h, "host")
		}
		u.Path = str(h, "path")
		return fmt.Sprintf("http-get %s %s", u.String(), attrs)
	case has(p, "tcpSocket"):
		return fmt.Sprintf("tcp-socket %s:%s %s", str(p, "tcpSocket", "host"), str(p, "tcpSocket", "port"), attrs)
	case has(p, "grpc"):
		return fmt.Sprintf("grpc <pod>:%d %s %s", num(p, "grpc", "port"), str(p, "grpc", "service"), attrs)
	}
	return "unknown " + attrs
}

func (d *describer) envFrom(list []any) {
	d.w(level2, "Environment Variables from:\n")
	for _, e := range list {
		from, name, optional := "", "", false
		if r := mapAt(e, "configMapRef"); r != nil {
			from, name, optional = "ConfigMap", str(r, "name"), boolAt(r, "optional")
		} else if r := mapAt(e, "secretRef"); r != nil {
			from, name, optional = "Secret", str(r, "name"), boolAt(r, "optional")
		}
		if p := str(e, "prefix"); p == "" {
			d.w(level3, "%s\t%s\tOptional: %t\n", name, from, optional)
		} else {
			d.w(level3, "%s\t%s with prefix '%s'\tOptional: %t\n", name, from, p, optional)
		}
	}
}

func (d *describer) env(c map[string]any, resolve func(map[string]any) string) {
	env := listAt(c, "env")
	none := ""
	if len(env) == 0 {
		none = "\t<none>"
	}
	d.w(level2, "Environment:%s\n", none)
	for _, x := range env {
		e, _ := x.(map[string]any)
		name := str(e, "name")
		vf := mapAt(e, "valueFrom")
		if vf == nil {
			for i, s := range strings.Split(str(e, "value"), "\n") {
				if i == 0 {
					d.w(level3, "%s:\t%s\n", name, s)
				} else {
					d.w(level3, "\t%s\n", s)
				}
			}
			continue
		}
		switch {
		case has(vf, "fieldRef"):
			v := ""
			if resolve != nil {
				v = resolve(e)
			}
			d.w(level3, "%s:\t%s (%s:%s)\n", name, v, str(vf, "fieldRef", "apiVersion"), str(vf, "fieldRef", "fieldPath"))
		case has(vf, "resourceFieldRef"):
			r := mapAt(vf, "resourceFieldRef")
			v := containerResourceValue(r, c)
			res := str(r, "resource")
			if v == "0" && (res == "limits.cpu" || res == "limits.memory") {
				v = "node allocatable"
			}
			d.w(level3, "%s:\t%s (%s)\n", name, v, res)
		case has(vf, "secretKeyRef"):
			r := mapAt(vf, "secretKeyRef")
			d.w(level3, "%s:\t<set to the key '%s' in secret '%s'>\tOptional: %t\n", name, str(r, "key"), str(r, "name"), boolAt(r, "optional"))
		case has(vf, "configMapKeyRef"):
			r := mapAt(vf, "configMapKeyRef")
			d.w(level3, "%s:\t<set to the key '%s' of config map '%s'>\tOptional: %t\n", name, str(r, "key"), str(r, "name"), boolAt(r, "optional"))
		}
	}
}

// containerResourceValue is ExtractContainerResourceValue: the ceiling of
// the container's request or limit over the divisor.
func containerResourceValue(ref map[string]any, c map[string]any) string {
	divisor := qty(get(ref, "divisor"))
	if divisor.IsZero() {
		divisor = resource.MustParse("1")
	}
	part, name, ok := strings.Cut(str(ref, "resource"), ".")
	if !ok || (part != "limits" && part != "requests") {
		return ""
	}
	q := qty(get(c, "resources", part, name))
	switch {
	case name == "cpu":
		return strconv.FormatInt(int64(math.Ceil(float64(q.MilliValue())/float64(divisor.MilliValue()))), 10)
	case name == "memory" || name == "ephemeral-storage" || strings.HasPrefix(name, "hugepages-"):
		return strconv.FormatInt(int64(math.Ceil(float64(q.Value())/float64(divisor.Value()))), 10)
	}
	return ""
}

func (d *describer) mounts(c map[string]any) {
	mounts := slices.Clone(listAt(c, "volumeMounts"))
	none := ""
	if len(mounts) == 0 {
		none = "\t<none>"
	}
	d.w(level2, "Mounts:%s\n", none)
	slices.SortStableFunc(mounts, func(a, b any) int { return strings.Compare(str(a, "mountPath"), str(b, "mountPath")) })
	for _, m := range mounts {
		flags := []string{"rw"}
		if boolAt(m, "readOnly") {
			flags[0] = "ro"
		}
		if sp := str(m, "subPath"); sp != "" {
			flags = append(flags, fmt.Sprintf("path=%q", sp))
		}
		d.w(level3, "%s from %s (%s)\n", str(m, "mountPath"), str(m, "name"), strings.Join(flags, ","))
	}
	if devs := slices.Clone(listAt(c, "volumeDevices")); len(devs) > 0 {
		d.w(level2, "Devices:%s\n", none)
		slices.SortStableFunc(devs, func(a, b any) int { return strings.Compare(str(a, "devicePath"), str(b, "devicePath")) })
		for _, dv := range devs {
			d.w(level3, "%s from %s\n", str(dv, "devicePath"), str(dv, "name"))
		}
	}
}

// volumes is describeVolumes.
func (d *describer) volumes(vols []any, space string) {
	if len(vols) == 0 {
		d.w(level0, "%sVolumes:\t<none>\n", space)
		return
	}
	d.w(level0, "%sVolumes:\n", space)
	for _, v := range vols {
		nameIndent := ""
		if space != "" {
			nameIndent = " "
		}
		d.w(level1, "%s%v:\n", nameIndent, str(v, "name"))
		d.volumeSource(v.(map[string]any), false)
	}
}

// volumeSource prints a pod volume or a persistent volume source.
func (d *describer) volumeSource(v map[string]any, pv bool) {
	src := func(k string) map[string]any { return mapAt(v, k) }
	switch {
	case src("hostPath") != nil:
		s := src("hostPath")
		hostPathType := "<none>"
		if has(s, "type") {
			hostPathType = str(s, "type")
		}
		d.w(level2, "Type:\tHostPath (bare host directory volume)\n"+
			"    Path:\t%v\n"+
			"    HostPathType:\t%v\n", str(s, "path"), hostPathType)
	case src("emptyDir") != nil:
		s := src("emptyDir")
		limit := "<unset>"
		if q := qty(get(s, "sizeLimit")); has(s, "sizeLimit") && q.Sign() > 0 {
			limit = q.String()
		}
		d.w(level2, "Type:\tEmptyDir (a temporary directory that shares a pod's lifetime)\n"+
			"    Medium:\t%v\n"+
			"    SizeLimit:\t%v\n", str(s, "medium"), limit)
	case src("gcePersistentDisk") != nil:
		s := src("gcePersistentDisk")
		d.w(level2, "Type:\tGCEPersistentDisk (a Persistent Disk resource in Google Compute Engine)\n"+
			"    PDName:\t%v\n"+
			"    FSType:\t%v\n"+
			"    Partition:\t%v\n"+
			"    ReadOnly:\t%v\n", str(s, "pdName"), str(s, "fsType"), num(s, "partition"), boolAt(s, "readOnly"))
	case src("awsElasticBlockStore") != nil:
		s := src("awsElasticBlockStore")
		d.w(level2, "Type:\tAWSElasticBlockStore (a Persistent Disk resource in AWS)\n"+
			"    VolumeID:\t%v\n"+
			"    FSType:\t%v\n"+
			"    Partition:\t%v\n"+
			"    ReadOnly:\t%v\n", str(s, "volumeID"), str(s, "fsType"), num(s, "partition"), boolAt(s, "readOnly"))
	case src("gitRepo") != nil:
		s := src("gitRepo")
		d.w(level2, "Type:\tGitRepo (a volume that is pulled from git when the pod is created)\n"+
			"    Repository:\t%v\n"+
			"    Revision:\t%v\n", str(s, "repository"), str(s, "revision"))
	case src("secret") != nil:
		s := src("secret")
		d.w(level2, "Type:\tSecret (a volume populated by a Secret)\n"+
			"    SecretName:\t%v\n"+
			"    Optional:\t%v\n", str(s, "secretName"), boolAt(s, "optional"))
	case src("configMap") != nil:
		s := src("configMap")
		d.w(level2, "Type:\tConfigMap (a volume populated by a ConfigMap)\n"+
			"    Name:\t%v\n"+
			"    Optional:\t%v\n", str(s, "name"), boolAt(s, "optional"))
	case src("nfs") != nil:
		s := src("nfs")
		d.w(level2, "Type:\tNFS (an NFS mount that lasts the lifetime of a pod)\n"+
			"    Server:\t%v\n"+
			"    Path:\t%v\n"+
			"    ReadOnly:\t%v\n", str(s, "server"), str(s, "path"), boolAt(s, "readOnly"))
	case src("glusterfs") != nil:
		s := src("glusterfs")
		if pv {
			d.w(level2, "Type:\tGlusterfs (a Glusterfs mount on the host that shares a pod's lifetime)\n"+
				"    EndpointsName:\t%v\n"+
				"    EndpointsNamespace:\t%v\n"+
				"    Path:\t%v\n"+
				"    ReadOnly:\t%v\n", str(s, "endpoints"), stringOrDefault(str(s, "endpointsNamespace"), "<unset>"), str(s, "path"), boolAt(s, "readOnly"))
		} else {
			d.w(level2, "Type:\tGlusterfs (a Glusterfs mount on the host that shares a pod's lifetime)\n"+
				"    EndpointsName:\t%v\n"+
				"    Path:\t%v\n"+
				"    ReadOnly:\t%v\n", str(s, "endpoints"), str(s, "path"), boolAt(s, "readOnly"))
		}
	case src("persistentVolumeClaim") != nil:
		s := src("persistentVolumeClaim")
		d.w(level2, "Type:\tPersistentVolumeClaim (a reference to a PersistentVolumeClaim in the same namespace)\n"+
			"    ClaimName:\t%v\n"+
			"    ReadOnly:\t%v\n", str(s, "claimName"), boolAt(s, "readOnly"))
	case src("ephemeral") != nil:
		d.w(level2, "Type:\tEphemeralVolume (an inline specification for a volume that gets created and deleted with the pod)\n")
		if t := mapAt(v, "ephemeral", "volumeClaimTemplate"); t != nil {
			d.nest += level2
			d.pvcFields(t, false)
			d.nest -= level2
		}
	case src("quobyte") != nil:
		s := src("quobyte")
		d.w(level2, "Type:\tQuobyte (a Quobyte mount on the host that shares a pod's lifetime)\n"+
			"    Registry:\t%v\n"+
			"    Volume:\t%v\n"+
			"    ReadOnly:\t%v\n", str(s, "registry"), str(s, "volume"), boolAt(s, "readOnly"))
	case src("downwardAPI") != nil:
		d.w(level2, "Type:\tDownwardAPI (a volume populated by information about the pod)\n    Items:\n")
		for _, it := range listAt(v, "downwardAPI", "items") {
			if has(it, "fieldRef") {
				d.w(level3, "%v -> %v\n", str(it, "fieldRef", "fieldPath"), str(it, "path"))
			}
			if has(it, "resourceFieldRef") {
				d.w(level3, "%v -> %v\n", str(it, "resourceFieldRef", "resource"), str(it, "path"))
			}
		}
	case src("vsphereVolume") != nil:
		s := src("vsphereVolume")
		d.w(level2, "Type:\tvSphereVolume (a Persistent Disk resource in vSphere)\n"+
			"    VolumePath:\t%v\n"+
			"    FSType:\t%v\n"+
			"    StoragePolicyName:\t%v\n", str(s, "volumePath"), str(s, "fsType"), str(s, "storagePolicyName"))
	case src("photonPersistentDisk") != nil:
		s := src("photonPersistentDisk")
		d.w(level2, "Type:\tPhotonPersistentDisk (a Persistent Disk resource in photon platform)\n"+
			"    PdID:\t%v\n"+
			"    FSType:\t%v\n", str(s, "pdID"), str(s, "fsType"))
	case src("portworxVolume") != nil:
		d.w(level2, "Type:\tPortworxVolume (a Portworx Volume resource)\n"+
			"    VolumeID:\t%v\n", str(v, "portworxVolume", "volumeID"))
	case src("local") != nil:
		d.w(level2, "Type:\tLocalVolume (a persistent volume backed by local storage on a node)\n"+
			"    Path:\t%v\n", str(v, "local", "path"))
	case src("fc") != nil:
		s := src("fc")
		lun := "<none>"
		if has(s, "lun") {
			lun = strconv.FormatInt(num(s, "lun"), 10)
		}
		d.w(level2, "Type:\tFC (a Fibre Channel disk)\n"+
			"    TargetWWNs:\t%v\n"+
			"    LUN:\t%v\n"+
			"    FSType:\t%v\n"+
			"    ReadOnly:\t%v\n", strings.Join(strList(s, "targetWWNs"), ", "), lun, str(s, "fsType"), boolAt(s, "readOnly"))
	case src("azureFile") != nil:
		s := src("azureFile")
		if pv {
			d.w(level2, "Type:\tAzureFile (an Azure File Service mount on the host and bind mount to the pod)\n"+
				"    SecretName:\t%v\n"+
				"    SecretNamespace:\t%v\n"+
				"    ShareName:\t%v\n"+
				"    ReadOnly:\t%v\n", str(s, "secretName"), str(s, "secretNamespace"), str(s, "shareName"), boolAt(s, "readOnly"))
		} else {
			d.w(level2, "Type:\tAzureFile (an Azure File Service mount on the host and bind mount to the pod)\n"+
				"    SecretName:\t%v\n"+
				"    ShareName:\t%v\n"+
				"    ReadOnly:\t%v\n", str(s, "secretName"), str(s, "shareName"), boolAt(s, "readOnly"))
		}
	case src("flocker") != nil:
		s := src("flocker")
		d.w(level2, "Type:\tFlocker (a Flocker volume mounted by the Flocker agent)\n"+
			"    DatasetName:\t%v\n"+
			"    DatasetUUID:\t%v\n", str(s, "datasetName"), str(s, "datasetUUID"))
	case src("projected") != nil:
		d.w(level2, "Type:\tProjected (a volume that contains injected data from multiple sources)\n")
		for _, s := range listAt(v, "projected", "sources") {
			switch {
			case has(s, "secret"):
				d.w(level2, "SecretName:\t%v\n"+
					"    Optional:\t%v\n", str(s, "secret", "name"), boolAt(s, "secret", "optional"))
			case has(s, "downwardAPI"):
				d.w(level2, "DownwardAPI:\ttrue\n")
			case has(s, "configMap"):
				d.w(level2, "ConfigMapName:\t%v\n"+
					"    Optional:\t%v\n", str(s, "configMap", "name"), boolAt(s, "configMap", "optional"))
			case has(s, "serviceAccountToken"):
				d.w(level2, "TokenExpirationSeconds:\t%d\n", num(s, "serviceAccountToken", "expirationSeconds"))
			}
		}
	case src("csi") != nil:
		s := src("csi")
		if pv {
			d.w(level2, "Type:\tCSI (a Container Storage Interface (CSI) volume source)\n"+
				"    Driver:\t%v\n"+
				"    FSType:\t%v\n"+
				"    VolumeHandle:\t%v\n"+
				"    ReadOnly:\t%v\n", str(s, "driver"), str(s, "fsType"), str(s, "volumeHandle"), boolAt(s, "readOnly"))
		} else {
			d.w(level2, "Type:\tCSI (a Container Storage Interface (CSI) volume source)\n"+
				"    Driver:\t%v\n"+
				"    FSType:\t%v\n"+
				"    ReadOnly:\t%v\n", str(s, "driver"), str(s, "fsType"), boolAt(s, "readOnly"))
		}
		d.csiAttributes(strMap(s, "volumeAttributes"))
	case src("image") != nil && !pv:
		d.w(level2, "Type:\tImage (a container image or OCI artifact)\n"+
			"    Reference:\t%v\n"+
			"    PullPolicy:\t%v\n", str(v, "image", "reference"), str(v, "image", "pullPolicy"))
	default:
		d.w(level1, "<unknown>\n")
	}
}

// csiAttributes is printCSIPersistentVolumeAttributesMultilineIndent, with
// its odd indentation kept.
func (d *describer) csiAttributes(attrs map[string]string) {
	d.w(level2, "%s%s:%s", "", "VolumeAttributes", "\t")
	if len(attrs) == 0 {
		d.line("<none>")
		return
	}
	for i, k := range sortedKeys(attrs) {
		if i != 0 {
			d.w(level2, "%s", "")
			d.w(level2, "%s", "\t")
		}
		line := k + "=" + attrs[k]
		if len(line) > maxAnnotationLen {
			d.w(level2, "%s...\n", line[:maxAnnotationLen])
		} else {
			d.w(level2, "%s\n", line)
		}
	}
}

// ---- QoS (k8s.io/kubectl/pkg/util/qos) ----

func podQOS(pod Object) string {
	if q := str(pod, "status", "qosClass"); q != "" {
		return q
	}
	spec := mapAt(pod, "spec")
	if res := mapAt(spec, "resources"); res != nil && (hasPodLevel(mapAt(res, "requests")) || hasPodLevel(mapAt(res, "limits"))) {
		return requirementsQOS(res)
	}
	qos := ""
	for _, c := range append(slices.Clone(listAt(spec, "initContainers")), listAt(spec, "containers")...) {
		cq := requirementsQOS(mapAt(c, "resources"))
		switch {
		case cq == "Burstable":
			return cq
		case qos == "":
			qos = cq
		case qos != cq:
			return "Burstable"
		}
	}
	return stringOrDefault(qos, "BestEffort")
}

func hasPodLevel(m map[string]any) bool { return m["cpu"] != nil || m["memory"] != nil }

func requirementsQOS(res map[string]any) string {
	if len(mapAt(res, "requests")) == 0 && len(mapAt(res, "limits")) == 0 {
		return "BestEffort"
	}
	qos := ""
	for _, name := range []string{"cpu", "memory"} {
		req, lim := qty(get(res, "requests", name)), qty(get(res, "limits", name))
		rq := "Guaranteed"
		switch {
		case !req.Equal(lim):
			rq = "Burstable"
		case req.IsZero():
			rq = "BestEffort"
		}
		switch {
		case rq == "Burstable":
			return rq
		case qos == "":
			qos = rq
		case qos != rq:
			return "Burstable"
		}
	}
	return qos
}

// ---- quantities, selectors ----

// qty parses a quantity; a missing or bad one is zero.
func qty(v any) resource.Quantity {
	q, err := resource.ParseQuantity(opt(v))
	if err != nil {
		return resource.Quantity{}
	}
	return q
}

// qtyString is the canonical form of a quantity, as kubectl prints it.
func qtyString(v any) string {
	q, err := resource.ParseQuantity(opt(v))
	if err != nil {
		return opt(v)
	}
	return q.String()
}

func labelSelector(v any) (*metav1.LabelSelector, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var ls metav1.LabelSelector
	if err := json.Unmarshal(b, &ls); err != nil {
		return nil, err
	}
	return &ls, nil
}

// formatLabelSelector is metav1.FormatLabelSelector.
func formatLabelSelector(v any) string {
	ls, err := labelSelector(v)
	if err != nil {
		return "<error>"
	}
	return metav1.FormatLabelSelector(ls)
}

// selectorString is the selector as kubectl prints a labels.Selector ("" for
// none), and the error of a bad one.
func selectorString(v any) (string, error) {
	ls, err := labelSelector(v)
	if err != nil {
		return "", err
	}
	sel, err := metav1.LabelSelectorAsSelector(ls)
	if err != nil {
		return "", err
	}
	return sel.String(), nil
}

// formatLabels is labels.FormatLabels: "k=v,..." or <none>.
func formatLabels(m map[string]string) string { return labels.FormatLabels(m) }
