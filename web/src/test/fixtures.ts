// Discovery fixture for tests, shaped like a real cluster's /api/resources.

import type { ApiResource } from "../api";

const v = ["get", "list", "watch"];
const r = (group: string, version: string, resource: string, kind: string, shortNames: string[], namespaced = true): ApiResource => ({
  group,
  version,
  resource,
  kind,
  shortNames,
  namespaced,
  verbs: v,
});

export const DISCOVERY: ApiResource[] = [
  r("", "v1", "pods", "Pod", ["po"]),
  r("", "v1", "pods/log", "Pod", []),
  r("", "v1", "services", "Service", ["svc"]),
  r("", "v1", "configmaps", "ConfigMap", ["cm"]),
  r("", "v1", "secrets", "Secret", []),
  r("", "v1", "namespaces", "Namespace", ["ns"], false),
  r("", "v1", "nodes", "Node", ["no"], false),
  r("", "v1", "persistentvolumeclaims", "PersistentVolumeClaim", ["pvc"]),
  r("", "v1", "persistentvolumes", "PersistentVolume", ["pv"], false),
  r("", "v1", "serviceaccounts", "ServiceAccount", ["sa"]),
  r("", "v1", "events", "Event", ["ev"]),
  r("apps", "v1", "deployments", "Deployment", ["deploy"]),
  r("apps", "v1", "replicasets", "ReplicaSet", ["rs"]),
  r("apps", "v1", "statefulsets", "StatefulSet", ["sts"]),
  r("apps", "v1", "daemonsets", "DaemonSet", ["ds"]),
  r("batch", "v1", "jobs", "Job", []),
  r("batch", "v1", "cronjobs", "CronJob", ["cj"]),
  r("networking.k8s.io", "v1", "ingresses", "Ingress", ["ing"]),
  r("events.k8s.io", "v1", "events", "Event", ["ev"]),
  r("apiextensions.k8s.io", "v1", "customresourcedefinitions", "CustomResourceDefinition", ["crd", "crds"], false),
  r("cert-manager.io", "v1", "certificates", "Certificate", ["cert", "certs"]),
  r("acme.example.io", "v1", "certificates", "Certificate", []),
];
