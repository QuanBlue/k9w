package kube

// Ported from k8s.io/kubectl/pkg/describe (workload and autoscaling
// describers) and k8s.io/kubectl/pkg/util/deployment, Copyright The
// Kubernetes Authors, Apache License 2.0.

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/duration"
)

var (
	gvrPods        = GVR{Version: "v1", Resource: "pods"}
	gvrReplicaSets = GVR{Group: "apps", Version: "v1", Resource: "replicasets"}
)

// podStatusCounts is getPodStatusForController: the phases of the pods that
// match selector and are controlled by uid.
func (d *describer) podStatusCounts(selector map[string]any, plain map[string]string) (running, waiting, succeeded, failed int, err error) {
	var sel string
	if plain != nil {
		sel = formatLabelsSelector(plain)
	} else if sel, err = selectorString(selector); err != nil {
		return
	}
	uid := str(d.obj, "metadata", "uid")
	err = d.opts.src.list(gvrPods, d.namespace(), Selectors{Label: sel}, func(p Object) {
		if controllerUID(p) != uid {
			return
		}
		switch str(p, "status", "phase") {
		case "Running":
			running++
		case "Pending":
			waiting++
		case "Succeeded":
			succeeded++
		case "Failed":
			failed++
		}
	})
	return
}

// formatLabelsSelector is labels.SelectorFromSet(m).String().
func formatLabelsSelector(m map[string]string) string {
	parts := make([]string, 0, len(m))
	for _, k := range sortedKeys(m) {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ",")
}

func (d *describer) podsStatus(selector map[string]any, plain map[string]string) {
	running, waiting, succeeded, failed, err := d.podStatusCounts(selector, plain)
	if err != nil {
		// kubectl fails the whole describe here; leave the line out.
		return
	}
	d.w(level0, "Pods Status:\t%d Running / %d Waiting / %d Succeeded / %d Failed\n", running, waiting, succeeded, failed)
}

func (d *describer) simpleConditions() {
	if conds := listAt(d.obj, "status", "conditions"); len(conds) > 0 {
		d.w(level0, "Conditions:\n  Type\tStatus\tReason\n")
		d.w(level1, "----\t------\t------\n")
		for _, c := range conds {
			d.w(level1, "%v \t%v\t%v\n", str(c, "type"), str(c, "status"), str(c, "reason"))
		}
	}
}

func (d *describer) deployment() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	sel, err := selectorString(get(spec, "selector"))
	if err != nil {
		d.generic()
		return
	}
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.w(level0, "CreationTimestamp:\t%s\n", d.date(str(d.obj, "metadata", "creationTimestamp")))
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Selector:\t%s\n", sel)
	d.w(level0, "Replicas:\t%d desired | %d updated | %d total | %d available | %d unavailable\n",
		num(spec, "replicas"), num(status, "updatedReplicas"), num(status, "replicas"), num(status, "availableReplicas"), num(status, "unavailableReplicas"))
	d.w(level0, "StrategyType:\t%s\n", str(spec, "strategy", "type"))
	d.w(level0, "MinReadySeconds:\t%d\n", num(spec, "minReadySeconds"))
	if ru := mapAt(spec, "strategy", "rollingUpdate"); ru != nil {
		d.w(level0, "RollingUpdateStrategy:\t%s max unavailable, %s max surge\n", str(ru, "maxUnavailable"), str(ru, "maxSurge"))
	}
	d.podTemplate(mapAt(spec, "template"))
	d.simpleConditions()
	if oldRSs, newRS, err := d.replicaSetsOf(sel); err == nil && (len(oldRSs) > 0 || newRS != nil) {
		var newRSs []Object
		if newRS != nil {
			newRSs = []Object{newRS}
		}
		d.w(level0, "OldReplicaSets:\t%s\n", replicaSetsByLabels(oldRSs))
		d.w(level0, "NewReplicaSet:\t%s\n", replicaSetsByLabels(newRSs))
	}
}

// replicaSetsOf is GetAllReplicaSets: the replica sets the deployment
// controls, the new one (same pod template) and the old ones with replicas.
func (d *describer) replicaSetsOf(sel string) (old []Object, newRS Object, err error) {
	uid := str(d.obj, "metadata", "uid")
	var owned []Object
	err = d.opts.src.list(gvrReplicaSets, d.namespace(), Selectors{Label: sel}, func(rs Object) {
		if controllerUID(rs) == uid {
			owned = append(owned, rs)
		}
	})
	if err != nil {
		return nil, nil, err
	}
	slices.SortStableFunc(owned, func(a, b Object) int {
		ta, _ := parseTime(str(a, "metadata", "creationTimestamp"))
		tb, _ := parseTime(str(b, "metadata", "creationTimestamp"))
		if c := ta.Compare(tb); c != 0 {
			return c
		}
		return strings.Compare(str(a, "metadata", "name"), str(b, "metadata", "name"))
	})
	tpl := mapAt(d.obj, "spec", "template")
	for _, rs := range owned {
		if equalIgnoreHash(mapAt(rs, "spec", "template"), tpl) {
			newRS = rs
			break
		}
	}
	for _, rs := range owned {
		if newRS != nil && str(rs, "metadata", "uid") == str(newRS, "metadata", "uid") {
			continue
		}
		if num(rs, "spec", "replicas") != 0 {
			old = append(old, rs)
		}
	}
	return old, newRS, nil
}

// equalIgnoreHash compares pod templates without the pod-template-hash label.
func equalIgnoreHash(a, b map[string]any) bool {
	strip := func(t map[string]any) map[string]any {
		t = maps.Clone(t)
		meta := maps.Clone(mapAt(t, "metadata"))
		if l := mapAt(meta, "labels"); l != nil {
			l = maps.Clone(l)
			delete(l, "pod-template-hash")
			if len(l) == 0 {
				delete(meta, "labels")
			} else {
				meta["labels"] = l
			}
		}
		if meta != nil {
			t["metadata"] = meta
		}
		return t
	}
	return reflect.DeepEqual(strip(a), strip(b))
}

func replicaSetsByLabels(rss []Object) string {
	parts := make([]string, 0, len(rss))
	for _, rs := range rss {
		parts = append(parts, fmt.Sprintf("%s (%d/%d replicas created)", str(rs, "metadata", "name"), num(rs, "status", "replicas"), num(rs, "spec", "replicas")))
	}
	return stringOrNone(strings.Join(parts, ", "))
}

func (d *describer) replicaSet() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.w(level0, "Selector:\t%s\n", formatLabelSelector(get(spec, "selector")))
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	if c := controller(d.obj); c != "" {
		d.w(level0, "Controlled By:\t%s\n", c)
	}
	d.w(level0, "Replicas:\t%d current / %d desired\n", num(status, "replicas"), num(spec, "replicas"))
	d.w(level0, "Pods Status:\t")
	if running, waiting, succeeded, failed, err := d.podStatusCounts(mapAt(spec, "selector"), nil); err != nil {
		d.w(level0, "error in fetching pods: %s\n", statusMessage(err))
	} else {
		d.w(level0, "%d Running / %d Waiting / %d Succeeded / %d Failed\n", running, waiting, succeeded, failed)
	}
	d.podTemplate(mapAt(spec, "template"))
	d.simpleConditions()
}

func statusMessage(err error) string {
	if se, ok := AsStatus(err); ok {
		return se.Message
	}
	return err.Error()
}

func (d *describer) replicationController() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	sel := strMap(spec, "selector")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.w(level0, "Selector:\t%s\n", formatLabels(sel))
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Replicas:\t%d current / %d desired\n", num(status, "replicas"), num(spec, "replicas"))
	if sel == nil {
		sel = map[string]string{}
	}
	d.podsStatus(nil, sel)
	d.podTemplate(mapAt(spec, "template"))
	d.simpleConditions()
}

func (d *describer) statefulSet() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	sel, err := selectorString(get(spec, "selector"))
	if err != nil {
		d.generic()
		return
	}
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.w(level0, "CreationTimestamp:\t%s\n", d.date(str(d.obj, "metadata", "creationTimestamp")))
	d.w(level0, "Selector:\t%s\n", sel)
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	if s := str(spec, "serviceName"); s != "" {
		d.w(level0, "Service Name:\t%s\n", s)
	}
	if s := str(spec, "podManagementPolicy"); s != "" {
		d.w(level0, "Pod Management Policy:\t%s\n", s)
	}
	d.w(level0, "Replicas:\t%d desired | %d total\n", num(spec, "replicas"), num(status, "replicas"))
	d.w(level0, "Update Strategy:\t%s\n", str(spec, "updateStrategy", "type"))
	if ru := mapAt(spec, "updateStrategy", "rollingUpdate"); ru != nil && has(ru, "partition") {
		d.w(level1, "Partition:\t%d\n", num(ru, "partition"))
		if has(ru, "maxUnavailable") {
			d.w(level1, "MaxUnavailable:\t%s\n", str(ru, "maxUnavailable"))
		}
	}
	if p := mapAt(spec, "persistentVolumeClaimRetentionPolicy"); p != nil {
		d.w(level0, "Persistent Volume Claim Retention Policy:\n")
		d.w(level1, "WhenDeleted:\t%s\n", str(p, "whenDeleted"))
		d.w(level1, "WhenScaled:\t%s\n", str(p, "whenScaled"))
	}
	d.podsStatus(mapAt(spec, "selector"), nil)
	d.podTemplate(mapAt(spec, "template"))
	d.volumeClaimTemplates(listAt(spec, "volumeClaimTemplates"))
}

func (d *describer) volumeClaimTemplates(templates []any) {
	if len(templates) == 0 {
		d.w(level0, "Volume Claims:\t<none>\n")
		return
	}
	d.w(level0, "Volume Claims:\n")
	for _, pvc := range templates {
		d.w(level1, "Name:\t%s\n", str(pvc, "metadata", "name"))
		d.w(level1, "StorageClass:\t%s\n", pvcClass(pvc))
		d.labelsMultiline("  ", "Labels", "\t", strMap(pvc, "metadata", "labels"))
		d.labelsMultiline("  ", "Annotations", "\t", strMap(pvc, "metadata", "annotations"))
		if c := get(pvc, "spec", "resources", "requests", "storage"); c != nil {
			d.w(level1, "Capacity:\t%s\n", qtyString(c))
		} else {
			d.w(level1, "Capacity:\t%s\n", "<default>")
		}
		d.w(level1, "Access Modes:\t%s\n", goList(strList(pvc, "spec", "accessModes")))
	}
}

func (d *describer) daemonSet() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	sel, err := selectorString(get(spec, "selector"))
	if err != nil {
		d.generic()
		return
	}
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.w(level0, "Selector:\t%s\n", sel)
	d.w(level0, "Node-Selector:\t%s\n", formatLabels(strMap(spec, "template", "spec", "nodeSelector")))
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Desired Number of Nodes Scheduled: %d\n", num(status, "desiredNumberScheduled"))
	d.w(level0, "Current Number of Nodes Scheduled: %d\n", num(status, "currentNumberScheduled"))
	d.w(level0, "Number of Nodes Scheduled with Up-to-date Pods: %d\n", num(status, "updatedNumberScheduled"))
	d.w(level0, "Number of Nodes Scheduled with Available Pods: %d\n", num(status, "numberAvailable"))
	d.w(level0, "Number of Nodes Misscheduled: %d\n", num(status, "numberMisscheduled"))
	d.podsStatus(mapAt(spec, "selector"), nil)
	d.podTemplate(mapAt(spec, "template"))
}

func (d *describer) job() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	if sel, err := selectorString(get(spec, "selector")); err == nil {
		d.w(level0, "Selector:\t%s\n", sel)
	} else {
		d.w(level0, "Selector:\tFailed to get selector: %s\n", err)
	}
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	if c := controller(d.obj); c != "" {
		d.w(level0, "Controlled By:\t%s\n", c)
	}
	if has(spec, "parallelism") {
		d.w(level0, "Parallelism:\t%d\n", num(spec, "parallelism"))
	}
	if has(spec, "completions") {
		d.w(level0, "Completions:\t%d\n", num(spec, "completions"))
	} else {
		d.w(level0, "Completions:\t<unset>\n")
	}
	if s := str(spec, "completionMode"); s != "" {
		d.w(level0, "Completion Mode:\t%s\n", s)
	}
	if has(spec, "suspend") {
		d.w(level0, "Suspend:\t%v\n", boolAt(spec, "suspend"))
	}
	if has(spec, "backoffLimit") {
		d.w(level0, "Backoff Limit:\t%v\n", num(spec, "backoffLimit"))
	}
	if has(spec, "ttlSecondsAfterFinished") {
		d.w(level0, "TTL Seconds After Finished:\t%v\n", num(spec, "ttlSecondsAfterFinished"))
	}
	start, startOK := parseTime(str(status, "startTime"))
	done, doneOK := parseTime(str(status, "completionTime"))
	if startOK {
		d.w(level0, "Start Time:\t%s\n", d.date(str(status, "startTime")))
	}
	if doneOK {
		d.w(level0, "Completed At:\t%s\n", d.date(str(status, "completionTime")))
	}
	if startOK && doneOK {
		d.w(level0, "Duration:\t%s\n", duration.HumanDuration(done.Sub(start)))
	}
	if has(spec, "activeDeadlineSeconds") {
		d.w(level0, "Active Deadline Seconds:\t%ds\n", num(spec, "activeDeadlineSeconds"))
	}
	if !has(status, "ready") {
		d.w(level0, "Pods Statuses:\t%d Active / %d Succeeded / %d Failed\n", num(status, "active"), num(status, "succeeded"), num(status, "failed"))
	} else {
		d.w(level0, "Pods Statuses:\t%d Active (%d Ready) / %d Succeeded / %d Failed\n", num(status, "active"), num(status, "ready"), num(status, "succeeded"), num(status, "failed"))
	}
	if str(spec, "completionMode") == "Indexed" {
		d.w(level0, "Completed Indexes:\t%s\n", capIndexes(str(status, "completedIndexes"), 50))
	}
	d.podTemplate(mapAt(spec, "template"))
}

func capIndexes(indexes string, softLimit int) string {
	if indexes == "" {
		return "<none>"
	}
	ix := softLimit
	for ; ix < len(indexes); ix++ {
		if indexes[ix] == ',' {
			break
		}
	}
	if ix >= len(indexes) {
		return indexes
	}
	return indexes[:ix+1] + "..."
}

func (d *describer) cronJob() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "Schedule:\t%s\n", str(spec, "schedule"))
	d.w(level0, "Concurrency Policy:\t%s\n", str(spec, "concurrencyPolicy"))
	d.w(level0, "Suspend:\t%s\n", boolPtr(spec, "suspend"))
	optional := func(title, key, unit string) {
		if has(spec, key) {
			d.w(level0, "%s:\t%d%s\n", title, num(spec, key), unit)
		} else {
			d.w(level0, "%s:\t<unset>\n", title)
		}
	}
	if has(spec, "timeZone") {
		d.w(level0, "Time Zone:\t%s\n", str(spec, "timeZone"))
	} else {
		d.w(level0, "Time Zone:\t<unset>\n")
	}
	optional("Successful Job History Limit", "successfulJobsHistoryLimit", "")
	optional("Failed Job History Limit", "failedJobsHistoryLimit", "")
	optional("Starting Deadline Seconds", "startingDeadlineSeconds", "s")
	jt := mapAt(spec, "jobTemplate", "spec")
	if has(jt, "selector") {
		if sel, err := selectorString(get(jt, "selector")); err == nil {
			d.w(level0, "Selector:\t%s\n", sel)
		} else {
			d.w(level0, "Selector:\tFailed to get selector: %s\n", err)
		}
	} else {
		d.w(level0, "Selector:\t<unset>\n")
	}
	for _, f := range []struct{ title, key string }{{"Parallelism", "parallelism"}, {"Completions", "completions"}} {
		if has(jt, f.key) {
			d.w(level0, "%s:\t%d\n", f.title, num(jt, f.key))
		} else {
			d.w(level0, "%s:\t<unset>\n", f.title)
		}
	}
	if has(jt, "activeDeadlineSeconds") {
		d.w(level0, "Active Deadline Seconds:\t%ds\n", num(jt, "activeDeadlineSeconds"))
	}
	d.podTemplate(mapAt(jt, "template"))
	if s := str(status, "lastScheduleTime"); s != "" {
		d.w(level0, "Last Schedule Time:\t%s\n", d.date(s))
	} else {
		d.w(level0, "Last Schedule Time:\t<unset>\n")
	}
	d.w(level0, "%s:\t", "Active Jobs")
	active := listAt(status, "active")
	if len(active) == 0 {
		d.line("<none>")
	} else {
		for i, j := range active {
			if i != 0 {
				d.w(level0, ", ")
			}
			d.w(level0, "%s", str(j, "name"))
		}
		d.line("")
	}
}

// qtyPtr prints an optional quantity like a nil *Quantity: <nil>.
func qtyPtr(v any) string {
	if v == nil {
		return "<nil>"
	}
	return qtyString(v)
}

func (d *describer) hpa() {
	if str(d.obj, "apiVersion") == "autoscaling/v1" {
		d.hpaV1()
		return
	}
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "CreationTimestamp:\t%s\n", d.date(str(d.obj, "metadata", "creationTimestamp")))
	d.w(level0, "Reference:\t%s/%s\n", str(spec, "scaleTargetRef", "kind"), str(spec, "scaleTargetRef", "name"))
	d.w(level0, "Metrics:\t( current / target )\n")
	current := listAt(status, "currentMetrics")
	cur := func(i int, path ...string) any {
		if i < len(current) {
			return get(current[i], path...)
		}
		return nil
	}
	for i, m := range listAt(spec, "metrics") {
		switch t := str(m, "type"); t {
		case "External":
			name := str(m, "external", "metric", "name")
			if has(m, "external", "target", "averageValue") {
				c := "<unknown>"
				if v := cur(i, "external", "current", "averageValue"); v != nil {
					c = qtyString(v)
				}
				d.w(level1, "%q (target average value):\t%s / %s\n", name, c, qtyString(get(m, "external", "target", "averageValue")))
			} else {
				c := "<unknown>"
				if cur(i, "external") != nil {
					c = qtyPtr(cur(i, "external", "current", "value"))
				}
				d.w(level1, "%q (target value):\t%s / %s\n", name, c, qtyPtr(get(m, "external", "target", "value")))
			}
		case "Pods":
			c := "<unknown>"
			if cur(i, "pods") != nil {
				c = qtyPtr(cur(i, "pods", "current", "averageValue"))
			}
			d.w(level1, "%q on pods:\t%s / %s\n", str(m, "pods", "metric", "name"), c, qtyPtr(get(m, "pods", "target", "averageValue")))
		case "Object":
			d.w(level1, "\"%s\" on %s/%s ", str(m, "object", "metric", "name"), str(m, "object", "describedObject", "kind"), str(m, "object", "describedObject", "name"))
			c := "<unknown>"
			if str(m, "object", "target", "type") == "AverageValue" {
				if cur(i, "object") != nil {
					c = qtyPtr(cur(i, "object", "current", "averageValue"))
				}
				d.w(level0, "(target average value):\t%s / %s\n", c, qtyPtr(get(m, "object", "target", "averageValue")))
			} else {
				if cur(i, "object") != nil {
					c = qtyPtr(cur(i, "object", "current", "value"))
				}
				d.w(level0, "(target value):\t%s / %s\n", c, qtyPtr(get(m, "object", "target", "value")))
			}
		case "Resource", "ContainerResource":
			key := "resource"
			if t == "Resource" {
				d.w(level1, "resource %s on pods", str(m, key, "name"))
			} else {
				key = "containerResource"
				d.w(level1, "resource %s of container \"%s\" on pods", str(m, key, "name"), str(m, key, "container"))
			}
			if has(m, key, "target", "averageValue") {
				c := "<unknown>"
				if cur(i, key) != nil {
					c = qtyPtr(cur(i, key, "current", "averageValue"))
				}
				d.w(level0, ":\t%s / %s\n", c, qtyString(get(m, key, "target", "averageValue")))
			} else {
				c := "<unknown>"
				if cur(i, key) != nil && cur(i, key, "current", "averageUtilization") != nil {
					c = fmt.Sprintf("%d%% (%s)", num(current[i], key, "current", "averageUtilization"), qtyPtr(cur(i, key, "current", "averageValue")))
				}
				target := "<auto>"
				if has(m, key, "target", "averageUtilization") {
					target = fmt.Sprintf("%d%%", num(m, key, "target", "averageUtilization"))
				}
				d.w(level1, "(as a percentage of request):\t%s / %s\n", c, target)
			}
		default:
			d.w(level1, "<unknown metric type %q>\n", t)
		}
	}
	minReplicas := "<unset>"
	if has(spec, "minReplicas") {
		minReplicas = fmt.Sprint(num(spec, "minReplicas"))
	}
	d.w(level0, "Min replicas:\t%s\n", minReplicas)
	d.w(level0, "Max replicas:\t%d\n", num(spec, "maxReplicas"))
	if b := mapAt(spec, "behavior"); b != nil {
		d.w(level0, "Behavior:\n")
		d.scalingRules("Scale Up", mapAt(b, "scaleUp"))
		d.scalingRules("Scale Down", mapAt(b, "scaleDown"))
	}
	d.w(level0, "%s pods:\t", str(spec, "scaleTargetRef", "kind"))
	d.w(level0, "%d current / %d desired\n", num(status, "currentReplicas"), num(status, "desiredReplicas"))
	if conds := listAt(status, "conditions"); len(conds) > 0 {
		d.w(level0, "Conditions:\n")
		d.w(level1, "Type\tStatus\tReason\tMessage\n")
		d.w(level1, "----\t------\t------\t-------\n")
		for _, c := range conds {
			d.w(level1, "%v\t%v\t%v\t%v\n", str(c, "type"), str(c, "status"), str(c, "reason"), str(c, "message"))
		}
	}
}

func (d *describer) scalingRules(direction string, rules map[string]any) {
	if rules == nil {
		return
	}
	d.w(level1, "%s:\n", direction)
	if has(rules, "stabilizationWindowSeconds") {
		d.w(level2, "Stabilization Window: %d seconds\n", num(rules, "stabilizationWindowSeconds"))
	}
	if pols := listAt(rules, "policies"); len(pols) > 0 {
		d.w(level2, "Select Policy: %s\n", stringOrDefault(str(rules, "selectPolicy"), "Max"))
		d.w(level2, "Policies:\n")
		for _, p := range pols {
			d.w(level3, "- Type: %s\tValue: %d\tPeriod: %d seconds\n", str(p, "type"), num(p, "value"), num(p, "periodSeconds"))
		}
	}
}

func (d *describer) hpaV1() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	d.labels("Labels", d.metaLabels())
	d.annotations("Annotations", d.metaAnnotations())
	d.w(level0, "CreationTimestamp:\t%s\n", d.date(str(d.obj, "metadata", "creationTimestamp")))
	d.w(level0, "Reference:\t%s/%s\n", str(spec, "scaleTargetRef", "kind"), str(spec, "scaleTargetRef", "name"))
	if has(spec, "targetCPUUtilizationPercentage") {
		d.w(level0, "Target CPU utilization:\t%d%%\n", num(spec, "targetCPUUtilizationPercentage"))
		c := "<unknown>"
		if has(status, "currentCPUUtilizationPercentage") {
			c = fmt.Sprint(num(status, "currentCPUUtilizationPercentage"))
		}
		d.w(level0, "Current CPU utilization:\t%s%%\n", c)
	}
	minReplicas := "<unset>"
	if has(spec, "minReplicas") {
		minReplicas = fmt.Sprint(num(spec, "minReplicas"))
	}
	d.w(level0, "Min replicas:\t%s\n", minReplicas)
	d.w(level0, "Max replicas:\t%d\n", num(spec, "maxReplicas"))
	d.w(level0, "%s pods:\t", str(spec, "scaleTargetRef", "kind"))
	d.w(level0, "%d current / %d desired\n", num(status, "currentReplicas"), num(status, "desiredReplicas"))
}

func (d *describer) podDisruptionBudget() {
	spec, status := mapAt(d.obj, "spec"), mapAt(d.obj, "status")
	d.w(level0, "Name:\t%s\n", d.name())
	d.w(level0, "Namespace:\t%s\n", d.namespace())
	if has(spec, "minAvailable") {
		d.w(level0, "Min available:\t%s\n", str(spec, "minAvailable"))
	} else if has(spec, "maxUnavailable") {
		d.w(level0, "Max unavailable:\t%s\n", str(spec, "maxUnavailable"))
	}
	if has(spec, "selector") {
		d.w(level0, "Selector:\t%s\n", formatLabelSelector(get(spec, "selector")))
	} else {
		d.w(level0, "Selector:\t<unset>\n")
	}
	d.w(level0, "Status:\n")
	d.w(level2, "Allowed disruptions:\t%d\n", num(status, "disruptionsAllowed"))
	d.w(level2, "Current:\t%d\n", num(status, "currentHealthy"))
	d.w(level2, "Desired:\t%d\n", num(status, "desiredHealthy"))
	d.w(level2, "Total:\t%d\n", num(status, "expectedPods"))
}
