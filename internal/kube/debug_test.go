package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"
)

func TestDebugProfileTable(t *testing.T) {
	if !ValidDebugMode("ephemeral") || !ValidDebugMode("copy") || !ValidDebugMode("node") || ValidDebugMode("other") {
		t.Fatal("ValidDebugMode mismatch")
	}
	for _, p := range []string{"general", "baseline", "restricted", "netadmin", "sysadmin"} {
		if !ValidDebugProfile(p) {
			t.Fatalf("ValidDebugProfile(%q) = false", p)
		}
	}
	if ValidDebugProfile("legacy") {
		t.Fatal("ValidDebugProfile(legacy) = true")
	}
	if got := DebugProfiles(false); !slices.Equal(got, []string{"general", "baseline", "restricted", "netadmin"}) {
		t.Fatalf("DebugProfiles(false) = %v", got)
	}
	if got := DebugProfiles(true); !slices.Equal(got, []string{"general", "baseline", "restricted", "netadmin", "sysadmin"}) {
		t.Fatalf("DebugProfiles(true) = %v", got)
	}

	profiles := []DebugProfile{ProfileGeneral, ProfileBaseline, ProfileRestricted, ProfileNetadmin, ProfileSysadmin}
	modes := []DebugMode{DebugModeEphemeral, DebugModeCopy, DebugModeNode}

	hasHostMount := func(p *corev1.Pod, cname string) bool {
		hasVol, hasMount := false, false
		for _, v := range p.Spec.Volumes {
			if v.Name == hostRootVolumeName && v.HostPath != nil && v.HostPath.Path == "/" {
				hasVol = true
			}
		}
		for _, c := range p.Spec.Containers {
			if c.Name != cname {
				continue
			}
			for _, m := range c.VolumeMounts {
				if m.Name == hostRootVolumeName && m.MountPath == "/host" {
					hasMount = true
				}
			}
		}
		return hasVol && hasMount
	}

	checkSecCtx := func(t *testing.T, p DebugProfile, sc *corev1.SecurityContext) {
		t.Helper()
		switch p {
		case ProfileGeneral, ProfileBaseline:
			if sc != nil {
				t.Errorf("%s: SecurityContext = %+v, want nil", p, sc)
			}
		case ProfileRestricted:
			if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation != false ||
				sc.RunAsNonRoot == nil || *sc.RunAsNonRoot != true ||
				sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) ||
				sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
				t.Errorf("restricted: unexpected SecurityContext %+v", sc)
			}
		case ProfileNetadmin:
			if sc == nil || sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Add, []corev1.Capability{"NET_ADMIN", "NET_RAW"}) {
				t.Errorf("netadmin: unexpected SecurityContext %+v", sc)
			}
		case ProfileSysadmin:
			if sc == nil || sc.Privileged == nil || !*sc.Privileged {
				t.Errorf("sysadmin: unexpected SecurityContext %+v", sc)
			}
		}
	}

	for _, p := range profiles {
		for _, m := range modes {
			t.Run(string(p)+"/"+string(m), func(t *testing.T) {
				if m == DebugModeEphemeral {
					ec := &corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg"}}
					if err := ApplyEphemeralProfile(ec, p); err != nil {
						t.Fatal(err)
					}
					checkSecCtx(t, p, ec.SecurityContext)
					return
				}
				pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "dbg"}}}}
				if err := ApplyDebugProfile(pod, "dbg", p, m); err != nil {
					t.Fatal(err)
				}
				checkSecCtx(t, p, pod.Spec.Containers[0].SecurityContext)
				if m == DebugModeCopy {
					if pod.Spec.HostNetwork || pod.Spec.HostPID || pod.Spec.HostIPC || hasHostMount(pod, "dbg") {
						t.Errorf("copy mode should not set host namespaces or /host mount: %+v", pod.Spec)
					}
					return
				}
				// Node mode expectations mirroring kubectl v1.32 profiles.go.
				wantHostNet := p == ProfileGeneral || p == ProfileNetadmin || p == ProfileSysadmin
				wantHostPID := p == ProfileGeneral || p == ProfileSysadmin
				wantHostIPC := p == ProfileGeneral || p == ProfileSysadmin
				wantMount := p == ProfileGeneral || p == ProfileSysadmin
				if pod.Spec.HostNetwork != wantHostNet || pod.Spec.HostPID != wantHostPID || pod.Spec.HostIPC != wantHostIPC || hasHostMount(pod, "dbg") != wantMount {
					t.Errorf("node/%s: net=%v pid=%v ipc=%v mount=%v, want %v/%v/%v/%v",
						p, pod.Spec.HostNetwork, pod.Spec.HostPID, pod.Spec.HostIPC, hasHostMount(pod, "dbg"),
						wantHostNet, wantHostPID, wantHostIPC, wantMount)
				}
			})
		}
	}

	// Re-applying baseline after general on a node pod strips /host mount and host namespaces.
	nodePod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "dbg"}}}}
	if err := ApplyDebugProfile(nodePod, "dbg", ProfileGeneral, DebugModeNode); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDebugProfile(nodePod, "dbg", ProfileBaseline, DebugModeNode); err != nil {
		t.Fatal(err)
	}
	if nodePod.Spec.HostNetwork || nodePod.Spec.HostPID || nodePod.Spec.HostIPC || len(nodePod.Spec.Volumes) != 0 || len(nodePod.Spec.Containers[0].VolumeMounts) != 0 {
		t.Fatalf("baseline did not clear host settings: %+v", nodePod.Spec)
	}

	// Error paths.
	if err := ApplyEphemeralProfile(&corev1.EphemeralContainer{}, "bogus"); err == nil {
		t.Fatal("expected error for invalid ephemeral profile")
	}
	if err := ApplyDebugProfile(nodePod, "dbg", ProfileGeneral, DebugModeEphemeral); err == nil {
		t.Fatal("expected error for ApplyDebugProfile in ephemeral mode")
	}
	if err := ApplyDebugProfile(nodePod, "missing", ProfileGeneral, DebugModeCopy); err == nil {
		t.Fatal("expected error for missing container")
	}
}

func TestBuildDebugCopy(t *testing.T) {
	longName := strings.Repeat("a", 58)
	src := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            longName,
			Namespace:       "prod",
			UID:             "uid-1",
			ResourceVersion: "42",
			GenerateName:    "app-",
			OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rs-1"}},
			Labels:          map[string]string{"app": "web", "tier": "fe"},
			Annotations:     map[string]string{"keep": "yes"},
		},
		Spec: corev1.PodSpec{
			NodeName:      "node-1",
			RestartPolicy: corev1.RestartPolicyAlways,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: "regcred"},
				{Name: "internal-registry"},
			},
			InitContainers: []corev1.Container{
				{
					Name:          "init",
					Image:         "init:1",
					LivenessProbe: &corev1.Probe{},
				},
			},
			Containers: []corev1.Container{
				{
					Name:           "app",
					Image:          "app:1",
					Command:        []string{"/app"},
					Args:           []string{"--serve"},
					LivenessProbe:  &corev1.Probe{},
					ReadinessProbe: &corev1.Probe{},
					StartupProbe:   &corev1.Probe{},
				},
			},
			EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "old-eph", Image: "x"}}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.5"},
	}

	dst, ctr, err := BuildDebugCopy(src, CopyOptions{
		Image:          "busybox:1.36",
		Profile:        ProfileNetadmin,
		Command:        []string{"sh"},
		Username:       "alice",
		ShareProcesses: true,
		StripLabels:    true,
		StripProbes:    true,
		SetImage:       map[string]string{"app": "alpine:3.21", "init": "busybox:1.36"},
		ReplaceCommand: &ReplaceCommand{Container: "app", Command: []string{"sleep", "infinity"}},
		PodTTL:         30 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Name truncation <= 63 chars.
	if len(dst.Name) > 63 || !strings.HasPrefix(dst.Name, "aaa") {
		t.Fatalf("bad copy pod name %q (len %d)", dst.Name, len(dst.Name))
	}
	if !strings.HasPrefix(ctr, "debugger-") {
		t.Fatalf("unexpected container name %q", ctr)
	}
	// Dropped metadata & status fields.
	if dst.UID != "" || dst.ResourceVersion != "" || dst.GenerateName != "" || len(dst.OwnerReferences) != 0 ||
		dst.Status.Phase != "" || dst.Spec.NodeName != "" || len(dst.Spec.EphemeralContainers) != 0 {
		t.Fatalf("fields not dropped: meta=%+v status=%+v node=%q eph=%d", dst.ObjectMeta, dst.Status, dst.Spec.NodeName, len(dst.Spec.EphemeralContainers))
	}
	// Labels stripped, debug labels + annotations set.
	if dst.Labels["app"] != "" || dst.Labels[DebugLabel] != "copy" || dst.Labels[DebugManagedByLabel] != FieldManager {
		t.Fatalf("labels = %v", dst.Labels)
	}
	if dst.Annotations[DebugUserAnnotation] != "alice" || dst.Annotations[DebugSourceAnnotation] != longName || dst.Annotations["keep"] != "yes" {
		t.Fatalf("annotations = %v", dst.Annotations)
	}
	// Process sharing, restart policy, TTL.
	if dst.Spec.ShareProcessNamespace == nil || !*dst.Spec.ShareProcessNamespace {
		t.Fatal("ShareProcessNamespace not enabled")
	}
	if dst.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatalf("RestartPolicy = %q", dst.Spec.RestartPolicy)
	}
	if dst.Spec.ActiveDeadlineSeconds == nil || *dst.Spec.ActiveDeadlineSeconds != 1800 {
		t.Fatalf("ActiveDeadlineSeconds = %v", dst.Spec.ActiveDeadlineSeconds)
	}
	// Probes stripped, setImage + replaceCommand applied (args cleared).
	appC := dst.Spec.Containers[0]
	if appC.Image != "alpine:3.21" || !slices.Equal(appC.Command, []string{"sleep", "infinity"}) || appC.Args != nil ||
		appC.LivenessProbe != nil || appC.ReadinessProbe != nil || appC.StartupProbe != nil {
		t.Fatalf("app container = %+v", appC)
	}
	if dst.Spec.InitContainers[0].Image != "busybox:1.36" || dst.Spec.InitContainers[0].LivenessProbe != nil {
		t.Fatalf("init container = %+v", dst.Spec.InitContainers[0])
	}
	// Added debug container has profile applied.
	if len(dst.Spec.Containers) != 2 {
		t.Fatalf("containers len = %d", len(dst.Spec.Containers))
	}
	dbgC := dst.Spec.Containers[1]
	if dbgC.Name != ctr || dbgC.Image != "busybox:1.36" || !dbgC.Stdin || !dbgC.TTY ||
		dbgC.SecurityContext == nil || dbgC.SecurityContext.Capabilities == nil || len(dbgC.SecurityContext.Capabilities.Add) != 2 {
		t.Fatalf("debug container = %+v", dbgC)
	}
	// Source pod's imagePullSecrets are preserved (and deep-copied, not aliased).
	wantPullSecrets := []corev1.LocalObjectReference{{Name: "regcred"}, {Name: "internal-registry"}}
	if !slices.Equal(dst.Spec.ImagePullSecrets, wantPullSecrets) {
		t.Fatalf("ImagePullSecrets = %+v, want %+v", dst.Spec.ImagePullSecrets, wantPullSecrets)
	}
	dst.Spec.ImagePullSecrets[0].Name = "mutated"
	if src.Spec.ImagePullSecrets[0].Name != "regcred" {
		t.Fatal("mutating copy ImagePullSecrets mutated source pod")
	}
	// Source pod was not mutated.
	if src.Spec.Containers[0].Image != "app:1" || src.Spec.Containers[0].LivenessProbe == nil || len(src.Spec.Containers) != 1 || src.Spec.NodeName != "node-1" {
		t.Fatal("source pod was mutated")
	}

	// Keep labels, keep probes, SameNode, AttachTo existing container (no extra container added).
	dst2, ctr2, err := BuildDebugCopy(src, CopyOptions{
		Profile:        ProfileGeneral,
		Username:       "bob",
		ShareProcesses: false,
		StripLabels:    false,
		StripProbes:    false,
		SameNode:       true,
		AttachTo:       "app",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ctr2 != "app" || len(dst2.Spec.Containers) != 1 {
		t.Fatalf("attachTo=app: ctr=%q containers=%d", ctr2, len(dst2.Spec.Containers))
	}
	if !dst2.Spec.Containers[0].Stdin || !dst2.Spec.Containers[0].TTY {
		t.Fatal("attachTo=app did not enable stdin/tty")
	}
	if dst2.Labels["app"] != "web" || dst2.Labels[DebugLabel] != "copy" || dst2.Spec.NodeName != "node-1" ||
		dst2.Spec.ShareProcessNamespace != nil || dst2.Spec.Containers[0].LivenessProbe == nil {
		t.Fatalf("keep options mismatch: labels=%v node=%q share=%v probe=%v",
			dst2.Labels, dst2.Spec.NodeName, dst2.Spec.ShareProcessNamespace, dst2.Spec.Containers[0].LivenessProbe)
	}

	// Error cases.
	if _, _, err := BuildDebugCopy(nil, CopyOptions{}); err == nil {
		t.Fatal("expected error for nil source pod")
	}
	if _, _, err := BuildDebugCopy(src, CopyOptions{SetImage: map[string]string{"nope": "busybox:1.36"}, Profile: ProfileGeneral}); err == nil {
		t.Fatal("expected error for unknown setImage container")
	}
	if _, _, err := BuildDebugCopy(src, CopyOptions{ReplaceCommand: &ReplaceCommand{Container: "nope", Command: []string{"sh"}}, Profile: ProfileGeneral}); err == nil {
		t.Fatal("expected error for unknown replaceCommand container")
	}
	if _, _, err := BuildDebugCopy(src, CopyOptions{AttachTo: "nope", Profile: ProfileGeneral}); err == nil {
		t.Fatal("expected error for unknown attachTo container")
	}
}

func TestBuildNodeDebugPod(t *testing.T) {
	node := "Worker-01.us-east-1.compute.internal.very-long-hostname-example"
	pod, ctr, err := BuildNodeDebugPod("ops", node, NodeOptions{
		Image:    "busybox:1.36",
		Profile:  ProfileSysadmin,
		Command:  []string{"sh"},
		Username: "admin",
		PodTTL:   2 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pod.Name) > 63 || strings.Contains(pod.Name, ".") || strings.ToLower(pod.Name) != pod.Name {
		t.Fatalf("invalid node debug pod name %q (len %d)", pod.Name, len(pod.Name))
	}
	if pod.Namespace != "ops" || pod.Spec.NodeName != node || pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatalf("pod = %+v", pod)
	}
	if pod.Labels[DebugLabel] != "node" || pod.Labels[DebugManagedByLabel] != FieldManager ||
		pod.Annotations[DebugUserAnnotation] != "admin" || pod.Annotations[DebugSourceAnnotation] != node {
		t.Fatalf("meta = %+v", pod.ObjectMeta)
	}
	if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds != 7200 {
		t.Fatalf("TTL = %v", pod.Spec.ActiveDeadlineSeconds)
	}
	if len(pod.Spec.Tolerations) != 1 || pod.Spec.Tolerations[0].Operator != corev1.TolerationOpExists {
		t.Fatalf("tolerations = %+v", pod.Spec.Tolerations)
	}
	if len(pod.Spec.ImagePullSecrets) != 0 {
		t.Fatalf("node debug pod must have no imagePullSecrets, got %+v", pod.Spec.ImagePullSecrets)
	}
	if !pod.Spec.HostNetwork || !pod.Spec.HostPID || !pod.Spec.HostIPC || len(pod.Spec.Volumes) != 1 ||
		pod.Spec.Containers[0].Name != ctr || pod.Spec.Containers[0].SecurityContext == nil || !*pod.Spec.Containers[0].SecurityContext.Privileged {
		t.Fatalf("sysadmin profile not applied: %+v", pod.Spec)
	}

	// Restricted node pod has no host namespaces and no /host mount.
	rPod, _, err := BuildNodeDebugPod("default", "n1", NodeOptions{Image: "busybox:1.36", Profile: ProfileRestricted})
	if err != nil {
		t.Fatal(err)
	}
	if rPod.Spec.HostNetwork || rPod.Spec.HostPID || rPod.Spec.HostIPC || len(rPod.Spec.Volumes) != 0 {
		t.Fatalf("restricted node pod got host settings: %+v", rPod.Spec)
	}

	if _, _, err := BuildNodeDebugPod("", "n1", NodeOptions{Profile: ProfileGeneral}); err == nil {
		t.Fatal("expected error for empty ns")
	}
	if _, _, err := BuildNodeDebugPod("default", "", NodeOptions{Profile: ProfileGeneral}); err == nil {
		t.Fatal("expected error for empty node")
	}
}

func TestAddEphemeralContainerConflictRetry(t *testing.T) {
	var puts atomic.Int32
	var lastPod corev1.Pod
	var failAll atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/default/pods/web-0":
			_ = json.NewEncoder(w).Encode(corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "web-0", Namespace: "default", ResourceVersion: "10"},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/namespaces/default/pods/web-0/ephemeralcontainers":
			if got := r.URL.Query().Get("fieldManager"); got != FieldManager {
				t.Errorf("fieldManager = %q, want %q", got, FieldManager)
			}
			n := puts.Add(1)
			if failAll.Load() || n < 3 {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Failure", Code: 409, Reason: "Conflict", Message: "conflict"})
				return
			}
			if err := json.NewDecoder(r.Body).Decode(&lastPod); err != nil {
				t.Errorf("decode put body: %v", err)
			}
			_ = json.NewEncoder(w).Encode(&lastPod)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	name, err := c.AddEphemeralContainer(context.Background(), "default", "web-0", EphemeralSpec{
		Image:   "busybox:1.36",
		Profile: ProfileRestricted,
		Target:  "app",
		Command: []string{"sh"},
		Name:    "debugger-12345",
	})
	if err != nil {
		t.Fatalf("AddEphemeralContainer failed: %v", err)
	}
	if name != "debugger-12345" || puts.Load() != 3 {
		t.Fatalf("name=%q puts=%d", name, puts.Load())
	}
	if len(lastPod.Spec.EphemeralContainers) != 1 || lastPod.Spec.EphemeralContainers[0].TargetContainerName != "app" ||
		lastPod.Spec.EphemeralContainers[0].SecurityContext == nil || !*lastPod.Spec.EphemeralContainers[0].SecurityContext.RunAsNonRoot {
		t.Fatalf("ephemeral container = %+v", lastPod.Spec.EphemeralContainers)
	}

	// Exhausting all 3 retries returns 409.
	failAll.Store(true)
	puts.Store(0)
	_, err = c.AddEphemeralContainer(context.Background(), "default", "web-0", EphemeralSpec{Image: "busybox:1.36", Profile: ProfileGeneral})
	if se, ok := AsStatus(err); !ok || se.Code != http.StatusConflict || puts.Load() != 3 {
		t.Fatalf("want 409 after 3 tries, got err=%v puts=%d", err, puts.Load())
	}

	// Read-only client refuses.
	ro, _ := newClient(&rest.Config{Host: srv.URL})
	ro.readOnly = true
	if _, err := ro.AddEphemeralContainer(context.Background(), "default", "web-0", EphemeralSpec{Image: "busybox:1.36", Profile: ProfileGeneral}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("readOnly err = %v, want ErrReadOnly", err)
	}
}

func TestWaitContainerRunning(t *testing.T) {
	writeWatchEvent := func(w io.Writer, typ string, obj any) {
		b, _ := json.Marshal(map[string]any{"type": typ, "object": obj})
		_, _ = w.Write(append(b, '\n'))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}

	t.Run("watch transitions and deduplicates progress", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("watch") == "1" {
				p1 := corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "web-0", Namespace: "default", ResourceVersion: "2"},
					Spec:       corev1.PodSpec{EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "dbg", Image: "busybox:1.36"}}}},
					Status: corev1.PodStatus{
						EphemeralContainerStatuses: []corev1.ContainerStatus{{
							Name:  "dbg",
							Image: "busybox:1.36",
							State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
						}},
					},
				}
				// Send same status twice (must deduplicate) then Running.
				writeWatchEvent(w, "MODIFIED", p1)
				writeWatchEvent(w, "MODIFIED", p1)
				p1.Status.EphemeralContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
				writeWatchEvent(w, "MODIFIED", p1)
				return
			}
			_ = json.NewEncoder(w).Encode(corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "web-0", Namespace: "default", ResourceVersion: "1"},
				Status: corev1.PodStatus{
					Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable}},
				},
			})
		}))
		defer srv.Close()

		c, _ := newClient(&rest.Config{Host: srv.URL})
		var msgs []string
		err := c.WaitContainerRunning(context.Background(), "default", "web-0", "dbg", ContainerEphemeral, func(s string) {
			msgs = append(msgs, s)
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(msgs, []string{"waiting for scheduling", "pulling image busybox:1.36"}) {
			t.Fatalf("progress = %v", msgs)
		}
	})

	t.Run("early failures", func(t *testing.T) {
		cases := []struct {
			name       string
			status     corev1.ContainerStatus
			wantReason string
			wantSubstr string
		}{
			{
				name:       "ErrImagePull",
				status:     corev1.ContainerStatus{Name: "dbg", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "not found"}}},
				wantReason: "pull_failed",
				wantSubstr: "ErrImagePull",
			},
			{
				name:       "ImagePullBackOff",
				status:     corev1.ContainerStatus{Name: "dbg", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}},
				wantReason: "pull_failed",
				wantSubstr: "ImagePullBackOff",
			},
			{
				name:       "CreateContainerError",
				status:     corev1.ContainerStatus{Name: "dbg", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CreateContainerError", Message: "bad cmd"}}},
				wantReason: "",
				wantSubstr: "CreateContainerError",
			},
			{
				name:       "Terminated",
				status:     corev1.ContainerStatus{Name: "dbg", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 127, Reason: "StartError"}}},
				wantReason: "",
				wantSubstr: "terminated",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(corev1.Pod{
						ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default", ResourceVersion: "1"},
						Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{tc.status}},
					})
				}))
				defer srv.Close()
				c, _ := newClient(&rest.Config{Host: srv.URL})
				err := c.WaitContainerRunning(context.Background(), "default", "p", "dbg", ContainerRegular, nil)
				var we *DebugWaitError
				if !errors.As(err, &we) || we.Reason != tc.wantReason || !strings.Contains(we.Message, tc.wantSubstr) {
					t.Fatalf("got %v, want DebugWaitError(reason=%q, contains=%q)", err, tc.wantReason, tc.wantSubstr)
				}
			})
		}
	})

	t.Run("deleted and 410 reget", func(t *testing.T) {
		var gets atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("watch") == "1" {
				writeWatchEvent(w, "ERROR", metav1.Status{Code: http.StatusGone, Reason: "Expired"})
				return
			}
			n := gets.Add(1)
			p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default", ResourceVersion: "1"}}
			if n >= 2 {
				p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "dbg", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
			}
			_ = json.NewEncoder(w).Encode(p)
		}))
		defer srv.Close()
		c, _ := newClient(&rest.Config{Host: srv.URL})
		if err := c.WaitContainerRunning(context.Background(), "default", "p", "dbg", ContainerRegular, nil); err != nil {
			t.Fatalf("410 reget failed: %v", err)
		}
		if gets.Load() != 2 {
			t.Fatalf("gets = %d, want 2", gets.Load())
		}

		// DELETED watch event.
		srvDel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("watch") == "1" {
				writeWatchEvent(w, "DELETED", corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}})
				return
			}
			_ = json.NewEncoder(w).Encode(corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", ResourceVersion: "1"}})
		}))
		defer srvDel.Close()
		cDel, _ := newClient(&rest.Config{Host: srvDel.URL})
		err := cDel.WaitContainerRunning(context.Background(), "default", "p", "dbg", ContainerRegular, nil)
		var we *DebugWaitError
		if !errors.As(err, &we) || !strings.Contains(we.Message, "deleted") {
			t.Fatalf("DELETED err = %v", err)
		}
	})

	t.Run("start_timeout", func(t *testing.T) {
		old := debugWaitTimeout
		debugWaitTimeout = 40 * time.Millisecond
		defer func() { debugWaitTimeout = old }()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("watch") == "1" {
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", ResourceVersion: "1"}})
		}))
		defer srv.Close()
		c, _ := newClient(&rest.Config{Host: srv.URL})
		err := c.WaitContainerRunning(context.Background(), "default", "p", "dbg", ContainerRegular, nil)
		var we *DebugWaitError
		if !errors.As(err, &we) || we.Reason != "start_timeout" {
			t.Fatalf("timeout err = %v, want start_timeout", err)
		}
	})
}

func TestAttach(t *testing.T) {
	var gotPath, gotQuery string
	var gotStdin bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"v5.channel.k8s.io"}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		// Read stdin frames until we have both the leading '\n' and "hi".
		for gotStdin.Len() < 3 {
			_, data, err := ws.Read(ctx)
			if err != nil {
				break
			}
			if len(data) > 1 && data[0] == 0 {
				gotStdin.Write(data[1:])
			}
		}
		_ = ws.Write(ctx, websocket.MessageBinary, append([]byte{1}, "prompt# "...))
		_ = ws.Write(ctx, websocket.MessageBinary, append([]byte{3}, `{"metadata":{},"status":"Success"}`...))
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := c.Attach(context.Background(), "default", "web-0", "debugger-1", ExecOptions{
		Stdin:  strings.NewReader("hi"),
		Stdout: &out,
	})
	if err != nil || code != 0 || out.String() != "prompt# " {
		t.Fatalf("Attach = %d, %v, out=%q", code, err, out.String())
	}
	if gotPath != "/api/v1/namespaces/default/pods/web-0/attach" {
		t.Fatalf("path = %q", gotPath)
	}
	for _, want := range []string{"stdin=true", "stdout=true", "tty=true", "container=debugger-1"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %q", gotQuery, want)
		}
	}
	if gotStdin.String() != "\nhi" {
		t.Fatalf("stdin = %q, want leading newline + hi", gotStdin.String())
	}

	ro, _ := newClient(&rest.Config{Host: srv.URL})
	ro.readOnly = true
	if _, err := ro.Attach(context.Background(), "default", "web-0", "dbg", ExecOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("readOnly Attach err = %v", err)
	}
}

func TestDeleteDebugPod(t *testing.T) {
	pods := map[string]corev1.Pod{
		"dbg-pod": {
			ObjectMeta: metav1.ObjectMeta{
				Name:      "dbg-pod",
				Namespace: "default",
				UID:       types.UID("uid-dbg"),
				Labels:    map[string]string{DebugLabel: "copy"},
			},
		},
		"prod-pod": {
			ObjectMeta: metav1.ObjectMeta{
				Name:      "prod-pod",
				Namespace: "default",
				UID:       types.UID("uid-prod"),
				Labels:    map[string]string{"app": "web"},
			},
		},
	}
	var deletedName string
	var delOpts map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/default/pods/")
		switch r.Method {
		case http.MethodGet:
			p, ok := pods[name]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(metav1.Status{Code: 404, Reason: "NotFound"})
				return
			}
			_ = json.NewEncoder(w).Encode(p)
		case http.MethodDelete:
			deletedName = name
			_ = json.NewDecoder(r.Body).Decode(&delOpts)
			delete(pods, name)
			_ = json.NewEncoder(w).Encode(metav1.Status{Status: "Success"})
		}
	}))
	defer srv.Close()

	c, _ := newClient(&rest.Config{Host: srv.URL})

	// Refuses a pod without k9w.io/debug and never sends DELETE.
	if err := c.DeleteDebugPod(context.Background(), "default", "prod-pod"); !errors.Is(err, ErrNotDebugPod) {
		t.Fatalf("non-debug pod err = %v, want ErrNotDebugPod", err)
	}
	if deletedName != "" {
		t.Fatalf("DELETE sent for non-debug pod %q", deletedName)
	}

	// Deletes a pod carrying k9w.io/debug with grace 0 and UID precondition.
	if err := c.DeleteDebugPod(context.Background(), "default", "dbg-pod"); err != nil {
		t.Fatalf("DeleteDebugPod failed: %v", err)
	}
	if deletedName != "dbg-pod" {
		t.Fatalf("deletedName = %q", deletedName)
	}
	if gp, _ := delOpts["gracePeriodSeconds"].(float64); gp != 0 {
		t.Fatalf("gracePeriodSeconds = %v", delOpts["gracePeriodSeconds"])
	}
	if pre, _ := delOpts["preconditions"].(map[string]any); pre["uid"] != "uid-dbg" {
		t.Fatalf("preconditions = %v", delOpts["preconditions"])
	}

	// Missing pod (404) succeeds silently.
	if err := c.DeleteDebugPod(context.Background(), "default", "gone"); err != nil {
		t.Fatalf("404 err = %v", err)
	}

	// Read-only client refuses.
	ro, _ := newClient(&rest.Config{Host: srv.URL})
	ro.readOnly = true
	if err := ro.DeleteDebugPod(context.Background(), "default", "dbg-pod"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("readOnly err = %v", err)
	}
}

func TestDebugSweeper(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	k9wLabels := func(mode string) map[string]string {
		return map[string]string{DebugLabel: mode, DebugManagedByLabel: FieldManager}
	}
	cs := fake.NewClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dbg-done", Namespace: "a", UID: "u1", Labels: k9wLabels("copy"), CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute))},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dbg-failed", Namespace: "b", UID: "u2", Labels: k9wLabels("node"), CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute))},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dbg-stale", Namespace: "a", UID: "u3", Labels: k9wLabels("copy"), CreationTimestamp: metav1.NewTime(now.Add(-3 * time.Hour))},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dbg-fresh", Namespace: "a", UID: "u4", Labels: k9wLabels("copy"), CreationTimestamp: metav1.NewTime(now.Add(-30 * time.Minute))},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		// Carries k9w.io/debug without app.kubernetes.io/managed-by=k9w: must NOT be deleted.
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dbg-unmanaged", Namespace: "a", UID: "u5", Labels: map[string]string{DebugLabel: "copy"}, CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Hour))},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		},
		// Carries k9w.io/debug with another manager: must NOT be deleted.
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "dbg-other-mgr", Namespace: "a", UID: "u6", Labels: map[string]string{DebugLabel: "copy", DebugManagedByLabel: "other"}, CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Hour))},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "app-failed", Namespace: "a", UID: "u7", Labels: map[string]string{"app": "web"}, CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Hour))},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		},
	)

	sw := &DebugSweeper{
		Clientset: cs,
		TTLFn:     func() time.Duration { return time.Hour },
		Now:       func() time.Time { return now },
	}
	n, err := sw.SweepOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("deleted = %d, want 3", n)
	}

	// Verify the list call restricted by BOTH k9w.io/debug and app.kubernetes.io/managed-by=k9w.
	var listSel string
	for _, a := range cs.Actions() {
		if la, ok := a.(ktesting.ListAction); ok && a.GetResource().Resource == "pods" {
			listSel = la.GetListRestrictions().Labels.String()
		}
	}
	if !strings.Contains(listSel, DebugLabel) || !strings.Contains(listSel, DebugManagedByLabel+"="+FieldManager) {
		t.Fatalf("list selector = %q, want both %s and %s=%s", listSel, DebugLabel, DebugManagedByLabel, FieldManager)
	}

	rem, err := cs.CoreV1().Pods("").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range rem.Items {
		names = append(names, p.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"app-failed", "dbg-fresh", "dbg-other-mgr", "dbg-unmanaged"}) {
		t.Fatalf("remaining pods = %v, want [app-failed dbg-fresh dbg-other-mgr dbg-unmanaged]", names)
	}

	// Status() tracks enabled state, lastRun, lastRemoved, totalRemoved, and lastError.
	var nilSw *DebugSweeper
	if st := nilSw.Status(); st.Enabled || st.LastRun != nil || st.TotalRemoved != 0 {
		t.Fatalf("nil Status() = %+v", st)
	}
	st := sw.Status()
	if !st.Enabled || st.LastRun == nil || !st.LastRun.Equal(now) || st.LastRemoved != 3 || st.TotalRemoved != 3 || st.LastError != "" {
		t.Fatalf("Status after first sweep = %+v", st)
	}
	// Second run finds nothing to delete: lastRemoved resets to 0 while totalRemoved stays 3.
	later := now.Add(10 * time.Minute)
	sw.Now = func() time.Time { return later }
	if n2, err := sw.SweepOnce(context.Background()); err != nil || n2 != 0 {
		t.Fatalf("second sweep n=%d err=%v", n2, err)
	}
	st2 := sw.Status()
	if st2.LastRun == nil || !st2.LastRun.Equal(later) || st2.LastRemoved != 0 || st2.TotalRemoved != 3 || st2.LastError != "" {
		t.Fatalf("Status after second sweep = %+v", st2)
	}
	// List error records LastError without zeroing TotalRemoved.
	cs.PrependReactor("list", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden: cannot list pods")
	})
	if _, err := sw.SweepOnce(context.Background()); err == nil {
		t.Fatal("expected list error")
	}
	st3 := sw.Status()
	if !strings.Contains(st3.LastError, "forbidden") || st3.TotalRemoved != 3 || st3.LastRemoved != 0 {
		t.Fatalf("Status after error = %+v", st3)
	}
}
