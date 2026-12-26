package alerts

import (
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// alertNames is the alertname of each built-in rule (ADR 0029).
var alertNames = map[string]string{
	KindCrashLoop:           "K9wCrashLoop",
	KindOOM:                 "K9wOOMKilled",
	KindPodFailed:           "K9wPodFailed",
	KindImagePull:           "K9wImagePull",
	KindPodPending:          "K9wPodPending",
	KindWorkloadUnavailable: "K9wWorkloadUnavailable",
	KindHPAMaxed:            "K9wHPAMaxed",
	KindJobFailed:           "K9wJobFailed",
	KindCronJobMissed:       "K9wCronJobMissed",
	KindNodeNotReady:        "K9wNodeNotReady",
	KindNodePressure:        "K9wNodePressure",
	KindPVCUsage:            "K9wPVCUsage",
	KindPVCPending:          "K9wPVCPending",
	KindCertExpiry:          "K9wCertExpiry",
	KindSecurity:            "K9wSecurity",
	KindSecurityFinding:     "K9wSecurityFinding",
	KindRolloutStuck:        "K9wRolloutStuck",
	KindServiceNoEndpoints:  "K9wServiceNoEndpoints",
	KindDiskFillForecast:    "K9wDiskFillForecast",
	KindClusterUnreachable:  "K9wClusterUnreachable",
	KindBackupFailed:        "K9wBackupFailed",
	KindAlertSourceSilent:   "K9wAlertSourceSilent",
}

// objectLabels is the label that names the object of a resource, as
// kube-state-metrics and kube-prometheus name it.
var objectLabels = map[string]string{
	"pods":                     "pod",
	"deployments":              "deployment",
	"statefulsets":             "statefulset",
	"daemonsets":               "daemonset",
	"replicasets":              "replicaset",
	"jobs":                     "job_name", // kube-state-metrics; "job" is the scrape job in Prometheus
	"cronjobs":                 "cronjob",
	"nodes":                    "node",
	"persistentvolumeclaims":   "persistentvolumeclaim",
	"services":                 "service",
	"horizontalpodautoscalers": "horizontalpodautoscaler",
	"secrets":                  "secret",
}

// objectLabel is the label naming the object of an alert of kind on resource
// ("" resource: the kind's own); "" when the object is no Kubernetes object.
func objectLabel(kind, ns, resource string) string {
	switch kind {
	case KindClusterUnreachable:
		return am.LabelCluster
	case KindSecurity, KindSecurityFinding, KindBackupFailed, KindAlertSourceSilent:
		return ""
	}
	return objectLabels[alertItem{ns: ns, resource: resource}.resourceFor(kind)]
}

// labelsOf are the labels of the alert of a finding. Detail is no label:
// it changes while the condition lasts.
func labelsOf(kind, ns, name, resource string, st Settings) model.LabelSet {
	ls := model.LabelSet{
		am.LabelAlertname: model.LabelValue(alertNames[kind]),
		am.LabelKind:      model.LabelValue(kind),
		am.LabelSource:    am.SourceBuiltin,
		am.LabelSeverity:  model.LabelValue(st.Rules[kind].severity(kind)),
		am.LabelName:      model.LabelValue(name),
	}
	if ns != "" {
		ls[am.LabelNamespace] = model.LabelValue(ns)
	}
	if l := objectLabel(kind, ns, resource); l != "" {
		ls[model.LabelName(l)] = model.LabelValue(name)
	}
	return ls
}

// builtinFP is the fingerprint of the alert of an open condition. The
// severity is a label, so a changed severity is a new alert.
func builtinFP(o *Open, st Settings) model.Fingerprint {
	return labelsOfOpen(o, st).Fingerprint()
}

// alertOf is the alert of an open condition at now. A condition in force
// ends after endsIn unless a later check sees it again; a resolved one ended
// when it was resolved. A security event ends after a minute once told.
func alertOf(o *Open, st Settings, now time.Time, endsIn time.Duration) *alert.Alert {
	a := model.Alert{
		Labels: labelsOfOpen(o, st),
		Annotations: model.LabelSet{
			am.AnnotationSummary: model.LabelValue(kindTitles[o.Kind]),
		},
		StartsAt: o.FirstSeen,
	}
	if o.Detail != "" {
		a.Annotations[am.AnnotationDescription] = model.LabelValue(o.Detail)
	}
	switch {
	case o.Resolved:
		a.EndsAt = o.ResolvedAt
		if a.EndsAt.IsZero() || a.EndsAt.After(now) {
			a.EndsAt = now
		}
	case oneTimeKind(o.Kind):
		a.EndsAt = now.Add(time.Minute)
	default:
		a.EndsAt = now.Add(endsIn)
	}
	if a.StartsAt.IsZero() || a.StartsAt.After(a.EndsAt) {
		a.StartsAt = a.EndsAt
	}
	return alert.New(a, now, false)
}

// externalKey is the key of an external alert in a message.
func externalKey(fp model.Fingerprint) string { return "ext|" + fp.String() }

// labelsOfOpen are the labels of the alert of an open condition: those of
// its object, and the node of a pod when the check saw it.
const labelFindingID = "k9w_finding_id"

func labelsOfOpen(o *Open, st Settings) model.LabelSet {
	ls := labelsOf(o.Kind, o.Namespace, o.Name, o.Resource, st)
	if o.FindingID != "" {
		ls[labelFindingID] = model.LabelValue(o.FindingID)
	}
	if o.Node != "" && ls["pod"] != "" {
		ls["node"] = model.LabelValue(o.Node)
	}
	return ls
}
