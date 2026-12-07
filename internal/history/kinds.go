// Package history keeps how Kubernetes objects changed over time: who, when
// and what (docs/security.md "Object change history"). Changes made through
// k9w are recorded with the account; changes made outside k9w come from a
// watch with k9w's own credentials and have no author. Only the cluster k9w
// runs in is recorded.
//
// Values of Secrets are never stored: only their key names and a keyed hash per
// value. And Secrets are recorded only once an administrator turns that on.
package history

import "github.com/QuanBlue/k9w/internal/kube"

// Kind is one resource whose changes are recorded.
type Kind struct {
	GVR  kube.GVR
	Name string // the Kubernetes kind
}

func kind(group, version, resource, name string) Kind {
	return Kind{GVR: kube.GVR{Group: group, Version: version, Resource: resource}, Name: name}
}

const rbacGroup = "rbac.authorization.k8s.io"

// Kinds are the recorded resources. ReplicaSets and Pods are left out: they
// are made by what is recorded here.
var Kinds = []Kind{
	kind("apps", "v1", "deployments", "Deployment"),
	kind("apps", "v1", "statefulsets", "StatefulSet"),
	kind("apps", "v1", "daemonsets", "DaemonSet"),
	kind("batch", "v1", "cronjobs", "CronJob"),
	kind("batch", "v1", "jobs", "Job"),
	kind("", "v1", "configmaps", "ConfigMap"),
	kind("", "v1", "secrets", "Secret"),
	kind("", "v1", "services", "Service"),
	kind("", "v1", "serviceaccounts", "ServiceAccount"),
	kind("", "v1", "persistentvolumeclaims", "PersistentVolumeClaim"),
	kind("networking.k8s.io", "v1", "ingresses", "Ingress"),
	kind("networking.k8s.io", "v1", "networkpolicies", "NetworkPolicy"),
	kind("autoscaling", "v2", "horizontalpodautoscalers", "HorizontalPodAutoscaler"),
	kind(rbacGroup, "v1", "roles", "Role"),
	kind(rbacGroup, "v1", "rolebindings", "RoleBinding"),
	kind(rbacGroup, "v1", "clusterroles", "ClusterRole"),
	kind(rbacGroup, "v1", "clusterrolebindings", "ClusterRoleBinding"),
}

// Tracked returns the recorded kind of gvr, whatever version it is asked with.
func Tracked(gvr kube.GVR) (Kind, bool) {
	for _, k := range Kinds {
		if k.GVR.Group == gvr.Group && k.GVR.Resource == gvr.Resource {
			return k, true
		}
	}
	return Kind{}, false
}

// IsSecret reports whether k is the core Secret.
func (k Kind) IsSecret() bool { return k.GVR.Group == "" && k.GVR.Resource == "secrets" }

// key names one object in the store.
func (k Kind) key(ns, name string) string {
	return k.GVR.Group + "/" + k.GVR.Resource + "/" + ns + "/" + name
}
