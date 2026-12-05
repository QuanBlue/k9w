package kube

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestActionsWriteAndClientHelpers(t *testing.T) {
	if !IsNodes(NodesGVR) || IsNodes(PodsGVR) {
		t.Fatal("IsNodes unexpected")
	}
	cronGVR := GVR{Group: "batch", Version: "v1", Resource: "cronjobs"}
	if !IsCronJobs(cronGVR) || IsCronJobs(PodsGVR) {
		t.Fatal("IsCronJobs unexpected")
	}
	if got := PodsGVR.String(); got != "v1/pods" {
		t.Fatalf("PodsGVR.String = %q", got)
	}
	if got := cronGVR.String(); got != "batch/v1/cronjobs" {
		t.Fatalf("cronGVR.String = %q", got)
	}
	if !ValidPodName("pod-1") || ValidPodName("") {
		t.Fatal("ValidPodName unexpected")
	}
	if !ValidContainerName("app") || ValidContainerName("bad name!") {
		t.Fatal("ValidContainerName unexpected")
	}

	// PodSpecPath
	for _, gvr := range []GVR{
		PodsGVR,
		{Group: "apps", Version: "v1", Resource: "deployments"},
		{Group: "apps", Version: "v1", Resource: "statefulsets"},
		{Group: "apps", Version: "v1", Resource: "daemonsets"},
		{Group: "apps", Version: "v1", Resource: "replicasets"},
		cronGVR,
	} {
		if path, ok := PodSpecPath(gvr); !ok || len(path) == 0 {
			t.Fatalf("PodSpecPath(%v) = %v %v", gvr, path, ok)
		}
	}
	if _, ok := PodSpecPath(jobsGVR); ok {
		t.Fatal("jobs should not have PodSpecPath")
	}

	// Restartable
	for _, res := range []string{"deployments", "statefulsets", "daemonsets"} {
		if !Restartable(GVR{Group: "apps", Version: "v1", Resource: res}) {
			t.Fatalf("%s should be restartable", res)
		}
	}
	if Restartable(PodsGVR) || Restartable(GVR{Group: "apps", Version: "v1", Resource: "replicasets"}) {
		t.Fatal("unexpected Restartable true")
	}

	// RevealSecret
	RevealSecret(Object{})
	sec := Object{
		"metadata": map[string]any{
			"name":          "s1",
			"managedFields": []any{"x"},
			"annotations":   map[string]any{lastApplied: "{}"},
		},
	}
	RevealSecret(sec)
	meta := sec["metadata"].(map[string]any)
	if _, ok := meta["managedFields"]; ok {
		t.Fatal("managedFields not removed")
	}
	if _, ok := meta["annotations"]; ok {
		t.Fatal("empty annotations not removed")
	}

	// HasMaskedValue
	if !HasMaskedValue(MaskedValue) || !HasMaskedValue(map[string]any{"a": []any{MaskedValue}}) || HasMaskedValue(map[string]any{"a": "plain"}) {
		t.Fatal("HasMaskedValue unexpected")
	}

	// IsFieldConflict
	if IsFieldConflict(errors.New("plain")) {
		t.Fatal("plain error is not field conflict")
	}
	if IsFieldConflict(&StatusError{Code: http.StatusNotFound}) {
		t.Fatal("404 is not field conflict")
	}
	if IsFieldConflict(&StatusError{Code: http.StatusConflict}) {
		t.Fatal("409 without cause is not field conflict")
	}
	if !IsFieldConflict(&StatusError{Code: http.StatusConflict, Causes: []StatusCause{{Type: "FieldManagerConflict"}}}) {
		t.Fatal("409 with FieldManagerConflict should be true")
	}

	// ManualJob
	if _, err := ManualJob(Object{}, "m1"); err == nil {
		t.Fatal("expected ManualJob error without template")
	}
	cj := Object{
		"metadata": map[string]any{"name": "nightly", "namespace": "default", "uid": "u1"},
		"spec": map[string]any{
			"jobTemplate": map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{"a": "1"},
					"labels":      map[string]any{"l": "2"},
				},
				"spec": map[string]any{"backoffLimit": 1},
			},
		},
	}
	job, err := ManualJob(cj, "nightly-manual-12345")
	if err != nil || job["kind"] != "Job" {
		t.Fatalf("ManualJob = %+v %v", job, err)
	}

	// ImagePatch
	if _, err := ImagePatch(Object{}, []string{"spec"}, []ImageChange{{Name: "app", Image: "img:2"}}); !errors.Is(err, ErrUnknownContainer) {
		t.Fatalf("ImagePatch missing spec = %v", err)
	}
	podObj := Object{
		"spec": map[string]any{
			"containers":     []any{map[string]any{"name": "app", "image": "img:1"}},
			"initContainers": []any{map[string]any{"name": "init", "image": "busybox:1"}},
		},
	}
	if _, err := ImagePatch(podObj, []string{"spec"}, []ImageChange{{Name: "missing", Image: "img:2"}}); !errors.Is(err, ErrUnknownContainer) {
		t.Fatalf("ImagePatch missing container = %v", err)
	}
	patchBytes, err := ImagePatch(podObj, []string{"spec"}, []ImageChange{
		{Name: "app", Image: "img:2"},
		{Name: "init", Image: "busybox:2", Init: true},
	})
	if err != nil || !strings.Contains(string(patchBytes), "/spec/initContainers/0/image") {
		t.Fatalf("ImagePatch = %s %v", patchBytes, err)
	}

	// HTTP write actions via mock API server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "selfsubjectaccessreviews"):
			_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
		case strings.HasSuffix(r.URL.Path, "/scale"):
			if strings.Contains(r.URL.Path, "echo") {
				_, _ = io.WriteString(w, `{"spec":{}}`)
				return
			}
			_, _ = io.WriteString(w, `{"spec":{"replicas":5}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()

	c, err := NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).For(DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.SetUnschedulable(ctx, "node-1", true); err != nil {
		t.Fatalf("SetUnschedulable: %v", err)
	}
	if err := c.SetSuspend(ctx, cronGVR, "default", "nightly", true); err != nil {
		t.Fatalf("SetSuspend: %v", err)
	}
	if err := c.CreateJob(ctx, "default", job); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if err := c.SetImages(ctx, PodsGVR, "default", "p1", patchBytes); err != nil {
		t.Fatalf("SetImages: %v", err)
	}
	depGVR := GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	if n, err := c.Scale(ctx, depGVR, "default", "web", 5); err != nil || n != 5 {
		t.Fatalf("Scale = %d %v", n, err)
	}
	if n, err := c.Scale(ctx, depGVR, "default", "echo", 3); err != nil || n != 3 {
		t.Fatalf("Scale echo = %d %v", n, err)
	}
	if err := c.Restart(ctx, depGVR, "default", "web", time.Now()); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if err := c.CanList(ctx, PodsGVR, "default"); err != nil {
		t.Fatalf("CanList = %v", err)
	}
}

func TestDescribeAllKinds(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-5 * time.Minute).Format(time.RFC3339)

	cases := []struct {
		name string
		obj  Object
		want string
	}{
		{
			name: "ConfigMap",
			obj: Object{
				"apiVersion": "v1", "kind": "ConfigMap",
				"metadata":   map[string]any{"name": "cm1", "namespace": "default", "labels": map[string]any{"a": "1"}, "annotations": map[string]any{"k": "v"}},
				"data":       map[string]any{"app.conf": "hello=1\n"},
				"binaryData": map[string]any{"bin": base64.StdEncoding.EncodeToString([]byte("abc"))},
			},
			want: "app.conf",
		},
		{
			name: "Service",
			obj: Object{
				"apiVersion": "v1", "kind": "Service",
				"metadata": map[string]any{"name": "svc1", "namespace": "default"},
				"spec": map[string]any{
					"type": "LoadBalancer", "clusterIP": "10.0.0.1", "clusterIPs": []any{"10.0.0.1"},
					"externalIPs": []any{"1.2.3.4"}, "selector": map[string]any{"app": "web"},
					"sessionAffinity": "ClientIP", "externalTrafficPolicy": "Local",
					"ports": []any{map[string]any{"name": "http", "protocol": "TCP", "port": json.Number("80"), "targetPort": json.Number("8080"), "nodePort": json.Number("30080")}},
				},
				"status": map[string]any{"loadBalancer": map[string]any{"ingress": []any{map[string]any{"ip": "5.6.7.8"}}}},
			},
			want: "LoadBalancer",
		},
		{
			name: "Endpoints",
			obj: Object{
				"apiVersion": "v1", "kind": "Endpoints",
				"metadata": map[string]any{"name": "ep1", "namespace": "default"},
				"subsets": []any{map[string]any{
					"addresses":         []any{map[string]any{"ip": "10.1.0.1"}},
					"notReadyAddresses": []any{map[string]any{"ip": "10.1.0.2"}},
					"ports":             []any{map[string]any{"name": "http", "port": json.Number("80"), "protocol": "TCP"}},
				}},
			},
			want: "10.1.0.1",
		},
		{
			name: "EndpointSlice",
			obj: Object{
				"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice",
				"metadata":    map[string]any{"name": "es1", "namespace": "default"},
				"addressType": "IPv4",
				"ports":       []any{map[string]any{"name": "http", "port": json.Number("80"), "protocol": "TCP"}},
				"endpoints": []any{map[string]any{
					"addresses":  []any{"10.1.0.1"},
					"conditions": map[string]any{"ready": true},
					"nodeName":   "node-1",
					"zone":       "us-east-1a",
				}},
			},
			want: "IPv4",
		},
		{
			name: "Ingress",
			obj: Object{
				"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
				"metadata": map[string]any{"name": "ing1", "namespace": "default"},
				"spec": map[string]any{
					"ingressClassName": "nginx",
					"defaultBackend":   map[string]any{"service": map[string]any{"name": "def", "port": map[string]any{"number": json.Number("80")}}},
					"tls":              []any{map[string]any{"hosts": []any{"a.example"}, "secretName": "tls-sec"}},
					"rules": []any{map[string]any{
						"host": "a.example",
						"http": map[string]any{"paths": []any{map[string]any{
							"path": "/api", "pathType": "Prefix",
							"backend": map[string]any{"service": map[string]any{"name": "api", "port": map[string]any{"name": "http"}}},
						}}},
					}},
				},
			},
			want: "a.example",
		},
		{
			name: "IngressClass",
			obj: Object{
				"apiVersion": "networking.k8s.io/v1", "kind": "IngressClass",
				"metadata": map[string]any{"name": "nginx"},
				"spec":     map[string]any{"controller": "k8s.io/ingress-nginx"},
			},
			want: "k8s.io/ingress-nginx",
		},
		{
			name: "ServiceAccount",
			obj: Object{
				"apiVersion": "v1", "kind": "ServiceAccount",
				"metadata":         map[string]any{"name": "sa1", "namespace": "default"},
				"secrets":          []any{map[string]any{"name": "sa-tok"}},
				"imagePullSecrets": []any{map[string]any{"name": "regcred"}},
			},
			want: "regcred",
		},
		{
			name: "Role",
			obj: Object{
				"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
				"metadata": map[string]any{"name": "r1", "namespace": "default"},
				"rules": []any{
					map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{"get", "list"}},
					map[string]any{"nonResourceURLs": []any{"/healthz"}, "verbs": []any{"get"}},
				},
			},
			want: "pods",
		},
		{
			name: "RoleBinding",
			obj: Object{
				"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
				"metadata": map[string]any{"name": "rb1", "namespace": "default"},
				"roleRef":  map[string]any{"kind": "Role", "name": "r1"},
				"subjects": []any{map[string]any{"kind": "User", "name": "alice", "namespace": "default"}},
			},
			want: "alice",
		},
		{
			name: "Deployment",
			obj: Object{
				"apiVersion": "apps/v1", "kind": "Deployment",
				"metadata": map[string]any{"name": "web", "namespace": "default", "creationTimestamp": ts},
				"spec": map[string]any{
					"replicas": json.Number("2"),
					"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}},
					"strategy": map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxUnavailable": "25%", "maxSurge": "25%"}},
					"template": map[string]any{
						"metadata": map[string]any{"labels": map[string]any{"app": "web"}},
						"spec":     map[string]any{"containers": []any{map[string]any{"name": "app", "image": "nginx:1"}}},
					},
				},
				"status": map[string]any{"replicas": json.Number("2"), "updatedReplicas": json.Number("2"), "readyReplicas": json.Number("2"), "availableReplicas": json.Number("2")},
			},
			want: "RollingUpdate",
		},
		{
			name: "StatefulSet",
			obj: Object{
				"apiVersion": "apps/v1", "kind": "StatefulSet",
				"metadata": map[string]any{"name": "db", "namespace": "default"},
				"spec": map[string]any{
					"serviceName": "db-hl", "replicas": json.Number("1"),
					"selector": map[string]any{"matchLabels": map[string]any{"app": "db"}},
					"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "pg", "image": "postgres:16"}}}},
				},
				"status": map[string]any{"replicas": json.Number("1"), "readyReplicas": json.Number("1")},
			},
			want: "postgres:16",
		},
		{
			name: "DaemonSet",
			obj: Object{
				"apiVersion": "apps/v1", "kind": "DaemonSet",
				"metadata": map[string]any{"name": "agent", "namespace": "kube-system"},
				"spec": map[string]any{
					"selector": map[string]any{"matchLabels": map[string]any{"app": "agent"}},
					"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "a", "image": "agent:1"}}}},
				},
				"status": map[string]any{"desiredNumberScheduled": json.Number("3"), "currentNumberScheduled": json.Number("3"), "numberReady": json.Number("3")},
			},
			want: "agent:1",
		},
		{
			name: "ReplicaSet",
			obj: Object{
				"apiVersion": "apps/v1", "kind": "ReplicaSet",
				"metadata": map[string]any{"name": "web-abc", "namespace": "default"},
				"spec": map[string]any{
					"replicas": json.Number("1"),
					"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}},
					"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "nginx:1"}}}},
				},
				"status": map[string]any{"replicas": json.Number("1"), "readyReplicas": json.Number("1")},
			},
			want: "nginx:1",
		},
		{
			name: "ReplicationController",
			obj: Object{
				"apiVersion": "v1", "kind": "ReplicationController",
				"metadata": map[string]any{"name": "rc1", "namespace": "default"},
				"spec": map[string]any{
					"replicas": json.Number("1"),
					"selector": map[string]any{"app": "rc"},
					"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "busybox"}}}},
				},
				"status": map[string]any{"replicas": json.Number("1"), "readyReplicas": json.Number("1")},
			},
			want: "busybox",
		},
		{
			name: "Job",
			obj: Object{
				"apiVersion": "batch/v1", "kind": "Job",
				"metadata": map[string]any{"name": "j1", "namespace": "default"},
				"spec": map[string]any{
					"parallelism": json.Number("1"), "completions": json.Number("1"),
					"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "w", "image": "worker:1"}}}},
				},
				"status": map[string]any{"succeeded": json.Number("1"), "startTime": ts, "completionTime": ts},
			},
			want: "worker:1",
		},
		{
			name: "CronJob",
			obj: Object{
				"apiVersion": "batch/v1", "kind": "CronJob",
				"metadata": map[string]any{"name": "cj1", "namespace": "default"},
				"spec": map[string]any{
					"schedule": "*/5 * * * *", "concurrencyPolicy": "Forbid", "suspend": false,
					"jobTemplate": map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "w", "image": "worker:1"}}}}}},
				},
			},
			want: "*/5 * * * *",
		},
		{
			name: "HPA",
			obj: Object{
				"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscaler",
				"metadata": map[string]any{"name": "hpa1", "namespace": "default"},
				"spec": map[string]any{
					"scaleTargetRef": map[string]any{"kind": "Deployment", "name": "web"},
					"minReplicas":    json.Number("1"), "maxReplicas": json.Number("5"),
				},
				"status": map[string]any{"currentReplicas": json.Number("2"), "desiredReplicas": json.Number("2")},
			},
			want: "Deployment/web",
		},
		{
			name: "StorageClass",
			obj: Object{
				"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass",
				"metadata":             map[string]any{"name": "fast"},
				"provisioner":          "ebs.csi.aws.com",
				"reclaimPolicy":        "Delete",
				"volumeBindingMode":    "WaitForFirstConsumer",
				"allowVolumeExpansion": true,
				"parameters":           map[string]any{"type": "gp3"},
			},
			want: "ebs.csi.aws.com",
		},
		{
			name: "PDB",
			obj: Object{
				"apiVersion": "policy/v1", "kind": "PodDisruptionBudget",
				"metadata": map[string]any{"name": "pdb1", "namespace": "default"},
				"spec":     map[string]any{"minAvailable": json.Number("1"), "selector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
				"status":   map[string]any{"currentHealthy": json.Number("2"), "desiredHealthy": json.Number("1"), "disruptionsAllowed": json.Number("1"), "expectedPods": json.Number("2")},
			},
			want: "pdb1",
		},
		{
			name: "PriorityClass",
			obj: Object{
				"apiVersion": "scheduling.k8s.io/v1", "kind": "PriorityClass",
				"metadata":      map[string]any{"name": "high"},
				"value":         json.Number("1000"),
				"globalDefault": false,
				"description":   "high priority",
			},
			want: "high priority",
		},
		{
			name: "LimitRange",
			obj: Object{
				"apiVersion": "v1", "kind": "LimitRange",
				"metadata": map[string]any{"name": "lr1", "namespace": "default"},
				"spec": map[string]any{"limits": []any{map[string]any{
					"type": "Container", "default": map[string]any{"cpu": "500m"}, "defaultRequest": map[string]any{"cpu": "100m"},
				}}},
			},
			want: "Container",
		},
		{
			name: "ResourceQuota",
			obj: Object{
				"apiVersion": "v1", "kind": "ResourceQuota",
				"metadata": map[string]any{"name": "rq1", "namespace": "default"},
				"status":   map[string]any{"hard": map[string]any{"pods": "10"}, "used": map[string]any{"pods": "3"}},
			},
			want: "pods",
		},
		{
			name: "PersistentVolume",
			obj: Object{
				"apiVersion": "v1", "kind": "PersistentVolume",
				"metadata": map[string]any{"name": "pv1"},
				"spec": map[string]any{
					"capacity":                      map[string]any{"storage": "10Gi"},
					"accessModes":                   []any{"ReadWriteOnce"},
					"persistentVolumeReclaimPolicy": "Retain",
					"storageClassName":              "fast",
					"claimRef":                      map[string]any{"namespace": "default", "name": "pvc1"},
				},
				"status": map[string]any{"phase": "Bound"},
			},
			want: "10Gi",
		},
		{
			name: "PersistentVolumeClaim",
			obj: Object{
				"apiVersion": "v1", "kind": "PersistentVolumeClaim",
				"metadata": map[string]any{"name": "pvc1", "namespace": "default"},
				"spec":     map[string]any{"volumeName": "pv1", "storageClassName": "fast", "accessModes": []any{"ReadWriteOnce"}},
				"status":   map[string]any{"phase": "Bound", "capacity": map[string]any{"storage": "10Gi"}},
			},
			want: "pv1",
		},
		{
			name: "Namespace",
			obj: Object{
				"apiVersion": "v1", "kind": "Namespace",
				"metadata": map[string]any{"name": "prod"},
				"status":   map[string]any{"phase": "Active"},
			},
			want: "Active",
		},
		{
			name: "GenericCRD",
			obj: Object{
				"apiVersion": "example.io/v1", "kind": "Widget",
				"metadata": map[string]any{"name": "w1", "namespace": "default"},
				"spec":     map[string]any{"size": json.Number("3"), "tags": []any{"a", "b"}, "enabled": true},
			},
			want: "Widget",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := renderDescribe(tc.obj, describeOptions{now: now, loc: time.UTC, withEvents: true})
			if !strings.Contains(out, tc.want) {
				t.Fatalf("describe %s missing %q:\n%s", tc.name, tc.want, out)
			}
		})
	}
}
