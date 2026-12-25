package kube

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Labels and annotations applied to debug pods created by k9w.
const (
	DebugLabel            = "k9w.io/debug"
	DebugManagedByLabel   = "app.kubernetes.io/managed-by"
	DebugUserAnnotation   = "k9w.io/debug-user"
	DebugSourceAnnotation = "k9w.io/debug-source"

	// DebugWaitTimeout bounds WaitContainerRunning.
	DebugWaitTimeout = 2 * time.Minute

	ephemeralConflictRetries = 3

	// DebugPullPolicy keeps a debug image on the node once pulled: without it a
	// ":latest" (or untagged) image defaults to Always and is pulled again on
	// every debug session.
	DebugPullPolicy = corev1.PullIfNotPresent
)

// debugWaitTimeout is DebugWaitTimeout; tests shorten it.
var debugWaitTimeout = DebugWaitTimeout

// ErrNotDebugPod is returned by DeleteDebugPod when the named pod does not
// carry the k9w.io/debug label.
var ErrNotDebugPod = errors.New("kube: pod does not carry the k9w.io/debug label")

// ContainerKind selects which pod status list WaitContainerRunning inspects.
type ContainerKind int

const (
	ContainerRegular ContainerKind = iota
	ContainerEphemeral
)

// DebugWaitError reports an early container start failure or timeout.
// Reason maps to ADR 0027 WebSocket refusal reasons ("pull_failed", "start_timeout", or "").
type DebugWaitError struct {
	Reason  string
	Message string
}

func (e *DebugWaitError) Error() string { return e.Message }

// EphemeralSpec configures AddEphemeralContainer.
type EphemeralSpec struct {
	Image   string
	Profile DebugProfile
	Target  string
	Command []string
	// Name overrides the generated debugger-<5 alnum> name when set.
	Name string
}

// ReplaceCommand replaces a container's command (and clears its args) in a copy pod.
type ReplaceCommand struct {
	Container string
	Command   []string
}

// CopyOptions configures BuildDebugCopy / CreateDebugCopy.
type CopyOptions struct {
	Image          string
	Profile        DebugProfile
	Command        []string
	Username       string
	ShareProcesses bool
	StripLabels    bool
	StripProbes    bool
	SameNode       bool
	SetImage       map[string]string
	ReplaceCommand *ReplaceCommand
	// AttachTo is "" or "debug" to add and attach to a new debug container,
	// or an existing container name in the source pod.
	AttachTo string
	PodTTL   time.Duration
	// Names chosen by the caller; generated when empty.
	PodName       string
	ContainerName string
}

// NodeOptions configures BuildNodeDebugPod / CreateNodeDebugPod.
type NodeOptions struct {
	Image    string
	Profile  DebugProfile
	Command  []string
	Username string
	PodTTL   time.Duration
	// ImagePullSecrets are set on the pod. CreateNodeDebugPod fills them with
	// the image pull secrets of the namespace when nil (NodePullSecrets).
	ImagePullSecrets []string
	// Names chosen by the caller; generated when empty.
	PodName       string
	ContainerName string
}

const debugAlnum = "abcdefghijklmnopqrstuvwxyz0123456789"

func debugSuffix() string {
	var buf [5]byte
	_, _ = rand.Read(buf[:])
	for i, b := range buf {
		buf[i] = debugAlnum[int(b)%len(debugAlnum)]
	}
	return string(buf[:])
}

// sanitizeDNSLabel turns s into lowercase DNS-1123 label characters.
func sanitizeDNSLabel(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	b.Grow(len(s))
	prevDash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// DebugContainerName returns a new name for a debug container.
func DebugContainerName() string { return "debugger-" + debugSuffix() }

// DebugCopyName returns a new name for a debug copy of pod.
func DebugCopyName(pod string) string { return buildDebugName(pod+"-debug", debugSuffix()) }

// NodeDebugName returns a new name for a debug pod on node.
func NodeDebugName(node string) string { return buildDebugName("node-debugger-"+node, debugSuffix()) }

// buildDebugName joins prefix + "-" + suffix, truncating prefix so the total
// length is at most 63 characters and ends with an alphanumeric character.
func buildDebugName(prefix, suffix string) string {
	maxPrefix := 63 - len(suffix) - 1
	p := sanitizeDNSLabel(prefix)
	if len(p) > maxPrefix {
		p = strings.TrimRight(p[:maxPrefix], "-")
	}
	if p == "" {
		return "debug-" + suffix
	}
	return p + "-" + suffix
}

func int64Ptr(v int64) *int64 { return &v }

func ttlSeconds(d time.Duration) int64 {
	if d <= 0 {
		d = time.Hour
	}
	sec := int64(d / time.Second)
	if sec < 1 {
		sec = 1
	}
	return sec
}

// AddEphemeralContainer appends a new ephemeral container to pod ns/pod via
// pods/ephemeralcontainers with conflict retry (3 tries).
func (c *Client) AddEphemeralContainer(ctx context.Context, ns, pod string, spec EphemeralSpec) (string, error) {
	if c.readOnly {
		return "", ErrReadOnly
	}
	name := spec.Name
	if name == "" {
		name = DebugContainerName()
	}
	ec := corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name:                     name,
			Image:                    spec.Image,
			Command:                  slices.Clone(spec.Command),
			Stdin:                    true,
			TTY:                      true,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
			ImagePullPolicy:          DebugPullPolicy,
		},
		TargetContainerName: spec.Target,
	}
	if err := ApplyEphemeralProfile(&ec, spec.Profile); err != nil {
		return "", err
	}
	podPath := []string{"api", "v1", "namespaces", ns, "pods", pod}
	ephPath := []string{"api", "v1", "namespaces", ns, "pods", pod, "ephemeralcontainers"}
	q := url.Values{"fieldManager": {FieldManager}}

	var lastErr error
	for attempt := range ephemeralConflictRetries {
		var p corev1.Pod
		if err := getJSON(ctx, c, podPath, nil, "application/json", &p); err != nil {
			return "", err
		}
		if !slices.ContainsFunc(p.Spec.EphemeralContainers, func(e corev1.EphemeralContainer) bool { return e.Name == name }) {
			p.Spec.EphemeralContainers = append(p.Spec.EphemeralContainers, ec)
		}
		body, err := jsonMarshal(&p)
		if err != nil {
			return "", err
		}
		resp, err := c.send(ctx, http.MethodPut, ephPath, q, "application/json", body)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
			_ = resp.Body.Close()
			return name, nil
		}
		lastErr = err
		if se, ok := AsStatus(err); ok && se.Code == http.StatusConflict && attempt+1 < ephemeralConflictRetries {
			continue
		}
		return "", err
	}
	return "", lastErr
}

// WaitContainerRunning watches ns/pod until container is Running, returning
// early on image pull failures, creation errors, termination or timeout.
// progress, when non-nil, receives deduplicated status strings.
func (c *Client) WaitContainerRunning(ctx context.Context, ns, pod, container string, kind ContainerKind, progress func(string)) error {
	wctx, cancel := context.WithTimeout(ctx, debugWaitTimeout)
	defer cancel()

	var lastStatus string
	emit := func(s string) {
		if progress != nil && s != "" && s != lastStatus {
			lastStatus = s
			progress(s)
		}
	}

	podPath := []string{"api", "v1", "namespaces", ns, "pods", pod}
	listPath := []string{"api", "v1", "namespaces", ns, "pods"}

	for {
		var p corev1.Pod
		if err := getJSON(wctx, c, podPath, nil, "application/json", &p); err != nil {
			if ctx.Err() == nil && errors.Is(wctx.Err(), context.DeadlineExceeded) {
				return &DebugWaitError{Reason: "start_timeout", Message: fmt.Sprintf("timed out waiting for container %s to start", container)}
			}
			return err
		}
		running, statusText, err := inspectPodContainer(&p, container, kind)
		if err != nil {
			return err
		}
		if running {
			return nil
		}
		emit(statusText)

		rv := p.ResourceVersion
		if err := c.watchPodUntilRunning(wctx, listPath, pod, rv, container, kind, emit); err != nil {
			if errors.Is(err, errWatchReget) {
				continue
			}
			if ctx.Err() == nil && errors.Is(wctx.Err(), context.DeadlineExceeded) {
				return &DebugWaitError{Reason: "start_timeout", Message: fmt.Sprintf("timed out waiting for container %s to start", container)}
			}
			return err
		}
		return nil
	}
}

var errWatchReget = errors.New("reget pod")

func (c *Client) watchPodUntilRunning(ctx context.Context, listPath []string, pod, rv, container string, kind ContainerKind, emit func(string)) error {
	q := url.Values{
		"watch":           {"1"},
		"fieldSelector":   {"metadata.name=" + pod},
		"resourceVersion": {rv},
		"timeoutSeconds":  {strconv.Itoa(int(max(time.Second, debugWaitTimeout) / time.Second))},
	}
	resp, err := c.getStream(ctx, listPath, q, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	dec := json.NewDecoder(resp.Body)
	for {
		var ev struct {
			Type   string          `json:"type"`
			Object json.RawMessage `json:"object"`
		}
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) && ctx.Err() == nil {
				return errWatchReget
			}
			return err
		}
		switch ev.Type {
		case "ERROR":
			var st metav1.Status
			_ = json.Unmarshal(ev.Object, &st)
			if st.Code == http.StatusGone {
				return errWatchReget
			}
			code := int(st.Code)
			if code == 0 {
				code = http.StatusInternalServerError
			}
			return &StatusError{Code: code, Reason: string(st.Reason), Message: st.Message}
		case "BOOKMARK":
			continue
		case "DELETED":
			return &DebugWaitError{Message: fmt.Sprintf("pod %s was deleted before container %s started", pod, container)}
		case "ADDED", "MODIFIED":
			var p corev1.Pod
			if err := json.Unmarshal(ev.Object, &p); err != nil {
				return err
			}
			running, statusText, err := inspectPodContainer(&p, container, kind)
			if err != nil {
				return err
			}
			if running {
				return nil
			}
			emit(statusText)
		}
	}
}

// PullFailureHeadline names the cause of an image pull failure from the
// kubelet message: the registry refused the credentials (401/403), the image
// or tag does not exist (404), or the registry could not be reached. The
// runtime's own wording varies (containerd, CRI-O, Docker), so it matches the
// usual phrases and returns "" when none fits.
func PullFailureHeadline(image, message string) string {
	m := strings.ToLower(message)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(m, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("no basic auth credentials", "401 unauthorized", ": unauthorized", "authentication required", "unauthorized:", "status 401"):
		return fmt.Sprintf("Registry login required (401): the node has no valid credentials for %s. Add an imagePullSecret for the registry (to the pod; for node debug, a registry Secret in the node debug namespace, which k9w attaches), or use a public image.", image)
	case has("403 forbidden", "denied: requested access", "status 403", "insufficient_scope"):
		return fmt.Sprintf("Access denied (403): the registry credentials on the node may not pull %s.", image)
	case has("manifest unknown", "not found: manifest", ": not found", "404 not found", "status 404", "name unknown", "manifest for") && !has("authorization failed"):
		return fmt.Sprintf("Image not found (404): %s does not exist in the registry (check the name and tag).", image)
	case has("pull access denied", "repository does not exist or may require authorization", "authorization failed"):
		return fmt.Sprintf("Registry refused the pull: %s does not exist, or the registry requires a login the node does not have.", image)
	case has("no such host", "i/o timeout", "connection refused", "tls: ", "x509:", "dial tcp"):
		return fmt.Sprintf("Registry unreachable: the node could not connect to the registry for %s.", image)
	case has("invalidimagename", "invalid reference format"):
		return fmt.Sprintf("Invalid image name: %s.", image)
	}
	return ""
}

func podContainerImage(p *corev1.Pod, container string, kind ContainerKind) string {
	if kind == ContainerEphemeral {
		for _, ec := range p.Spec.EphemeralContainers {
			if ec.Name == container {
				return ec.Image
			}
		}
		return ""
	}
	for _, c := range p.Spec.Containers {
		if c.Name == container {
			return c.Image
		}
	}
	return ""
}

func inspectPodContainer(p *corev1.Pod, container string, kind ContainerKind) (running bool, statusText string, err error) {
	statuses := p.Status.ContainerStatuses
	if kind == ContainerEphemeral {
		statuses = p.Status.EphemeralContainerStatuses
	}
	img := podContainerImage(p, container, kind)
	for _, st := range statuses {
		if st.Name != container {
			continue
		}
		if st.Image != "" {
			img = st.Image
		}
		if st.State.Running != nil {
			return true, "", nil
		}
		if w := st.State.Waiting; w != nil {
			switch w.Reason {
			case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull":
				msg := w.Reason
				if w.Message != "" {
					msg += ": " + w.Message
				}
				if head := PullFailureHeadline(img, w.Message); head != "" {
					msg = head + "\n" + msg
				}
				return false, "", &DebugWaitError{Reason: "pull_failed", Message: msg}
			case "CreateContainerError", "CreateContainerConfigError", "RunContainerError":
				msg := w.Reason
				if w.Message != "" {
					msg += ": " + w.Message
				}
				return false, "", &DebugWaitError{Message: msg}
			case "ContainerCreating", "PodInitializing":
				if img != "" {
					return false, "pulling image " + img, nil
				}
				return false, "starting", nil
			default:
				return false, "starting", nil
			}
		}
		if t := st.State.Terminated; t != nil {
			msg := fmt.Sprintf("container %s terminated (exit %d)", container, t.ExitCode)
			if t.Reason != "" {
				msg = fmt.Sprintf("container %s terminated (%s, exit %d)", container, t.Reason, t.ExitCode)
			}
			if t.Message != "" {
				msg += ": " + t.Message
			}
			return false, "", &DebugWaitError{Message: msg}
		}
		return false, "starting", nil
	}
	if p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded {
		msg := fmt.Sprintf("pod %s ended (%s)", p.Name, p.Status.Phase)
		if p.Status.Message != "" {
			msg += ": " + p.Status.Message
		}
		return false, "", &DebugWaitError{Message: msg}
	}
	for _, cond := range p.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse && cond.Reason == corev1.PodReasonUnschedulable {
			return false, "waiting for scheduling", nil
		}
	}
	if img != "" {
		return false, "pulling image " + img, nil
	}
	return false, "starting", nil
}

// Attach attaches to a running container's TTY via pods/attach, reusing the
// transport of Exec (WebSocket with SPDY fallback and execdial.go). It sends a
// leading newline on Stdin so an interactive shell prints its prompt.
func (c *Client) Attach(ctx context.Context, ns, pod, container string, o ExecOptions) (int, error) {
	if c.readOnly || c.cfg == nil {
		return -1, ErrReadOnly
	}
	u := c.base.JoinPath("api", "v1", "namespaces", ns, "pods", pod, "attach")
	q := url.Values{"stdin": {"true"}, "stdout": {"true"}, "tty": {"true"}}
	ctr := container
	if ctr == "" {
		ctr = o.Container
	}
	if ctr != "" {
		q.Set("container", ctr)
	}
	u.RawQuery = q.Encode()

	cfg, u, fwd, err := execTransport(ctx, c.cfg, u)
	if err != nil {
		return -1, err
	}
	if fwd != nil {
		defer fwd.close()
	}
	opts := o
	if opts.Stdin != nil {
		opts.Stdin = io.MultiReader(strings.NewReader("\n"), opts.Stdin)
	}
	n, err := c.runExec(ctx, cfg, u, opts)
	if err != nil && fwd != nil {
		if derr := fwd.dialErr(); derr != nil {
			return -1, derr
		}
	}
	return n, err
}

// BuildDebugCopy builds a debug copy of src according to o without mutating src.
// It returns the pod manifest and the container name to attach to.
func BuildDebugCopy(src *corev1.Pod, o CopyOptions) (*corev1.Pod, string, error) {
	if src == nil {
		return nil, "", errors.New("kube: nil source pod")
	}
	dst := src.DeepCopy()
	dst.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"}

	podName := o.PodName
	if podName == "" {
		podName = DebugCopyName(src.Name)
	}
	dst.ObjectMeta = metav1.ObjectMeta{
		Name:      podName,
		Namespace: src.Namespace,
	}
	if !o.StripLabels && len(src.Labels) > 0 {
		dst.Labels = make(map[string]string, len(src.Labels)+2)
		for k, v := range src.Labels {
			dst.Labels[k] = v
		}
	} else {
		dst.Labels = make(map[string]string, 2)
	}
	dst.Labels[DebugManagedByLabel] = FieldManager
	dst.Labels[DebugLabel] = string(DebugModeCopy)

	dst.Annotations = make(map[string]string, len(src.Annotations)+2)
	for k, v := range src.Annotations {
		dst.Annotations[k] = v
	}
	dst.Annotations[DebugUserAnnotation] = o.Username
	dst.Annotations[DebugSourceAnnotation] = src.Name

	dst.Status = corev1.PodStatus{}
	dst.Spec.EphemeralContainers = nil
	if !o.SameNode {
		dst.Spec.NodeName = ""
	}
	if o.ShareProcesses {
		dst.Spec.ShareProcessNamespace = debugBoolPtr(true)
	} else {
		dst.Spec.ShareProcessNamespace = nil
	}
	dst.Spec.RestartPolicy = corev1.RestartPolicyNever
	dst.Spec.ActiveDeadlineSeconds = int64Ptr(ttlSeconds(o.PodTTL))

	if o.StripProbes {
		for i := range dst.Spec.Containers {
			dst.Spec.Containers[i].LivenessProbe = nil
			dst.Spec.Containers[i].ReadinessProbe = nil
			dst.Spec.Containers[i].StartupProbe = nil
		}
		for i := range dst.Spec.InitContainers {
			dst.Spec.InitContainers[i].LivenessProbe = nil
			dst.Spec.InitContainers[i].ReadinessProbe = nil
			dst.Spec.InitContainers[i].StartupProbe = nil
		}
	}

	if len(o.SetImage) > 0 {
		names := make([]string, 0, len(o.SetImage))
		for k := range o.SetImage {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, cname := range names {
			img := o.SetImage[cname]
			found := false
			for i := range dst.Spec.Containers {
				if dst.Spec.Containers[i].Name == cname {
					dst.Spec.Containers[i].Image = img
					found = true
					break
				}
			}
			if !found {
				for i := range dst.Spec.InitContainers {
					if dst.Spec.InitContainers[i].Name == cname {
						dst.Spec.InitContainers[i].Image = img
						found = true
						break
					}
				}
			}
			if !found {
				return nil, "", fmt.Errorf("kube: container %q not found in pod %s", cname, src.Name)
			}
		}
	}

	if o.ReplaceCommand != nil {
		found := false
		for i := range dst.Spec.Containers {
			if dst.Spec.Containers[i].Name == o.ReplaceCommand.Container {
				dst.Spec.Containers[i].Command = slices.Clone(o.ReplaceCommand.Command)
				dst.Spec.Containers[i].Args = nil
				found = true
				break
			}
		}
		if !found {
			return nil, "", fmt.Errorf("kube: container %q not found in pod %s", o.ReplaceCommand.Container, src.Name)
		}
	}

	attachTo := o.AttachTo
	if attachTo == "" || attachTo == "debug" {
		cname := o.ContainerName
		if cname == "" {
			for {
				cname = DebugContainerName()
				if !slices.ContainsFunc(dst.Spec.Containers, func(c corev1.Container) bool { return c.Name == cname }) {
					break
				}
			}
		}
		dst.Spec.Containers = append(dst.Spec.Containers, corev1.Container{
			Name:                     cname,
			Image:                    o.Image,
			Command:                  slices.Clone(o.Command),
			Stdin:                    true,
			TTY:                      true,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
			ImagePullPolicy:          DebugPullPolicy,
		})
		if err := ApplyDebugProfile(dst, cname, o.Profile, DebugModeCopy); err != nil {
			return nil, "", err
		}
		return dst, cname, nil
	}

	idx := -1
	for i := range dst.Spec.Containers {
		if dst.Spec.Containers[i].Name == attachTo {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, "", fmt.Errorf("kube: attachTo container %q not found in pod %s", attachTo, src.Name)
	}
	dst.Spec.Containers[idx].Stdin = true
	dst.Spec.Containers[idx].TTY = true
	return dst, attachTo, nil
}

// CreateDebugCopy reads ns/src, builds its debug copy and creates it in ns.
func (c *Client) CreateDebugCopy(ctx context.Context, ns, src string, o CopyOptions) (podName, container string, err error) {
	if c.readOnly {
		return "", "", ErrReadOnly
	}
	var pod corev1.Pod
	if err := getJSON(ctx, c, []string{"api", "v1", "namespaces", ns, "pods", src}, nil, "application/json", &pod); err != nil {
		return "", "", err
	}
	copyPod, cname, err := BuildDebugCopy(&pod, o)
	if err != nil {
		return "", "", err
	}
	body, err := jsonMarshal(copyPod)
	if err != nil {
		return "", "", err
	}
	resp, err := c.send(ctx, http.MethodPost, []string{"api", "v1", "namespaces", ns, "pods"}, url.Values{"fieldManager": {FieldManager}}, "application/json", body)
	if err != nil {
		return "", "", err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return copyPod.Name, cname, nil
}

// BuildNodeDebugPod builds a pod manifest scheduled on node in ns.
func BuildNodeDebugPod(ns, node string, o NodeOptions) (*corev1.Pod, string, error) {
	if ns == "" || node == "" {
		return nil, "", errors.New("kube: namespace and node are required")
	}
	podName := o.PodName
	if podName == "" {
		podName = NodeDebugName(node)
	}
	cname := o.ContainerName
	if cname == "" {
		cname = DebugContainerName()
	}
	pod := &corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: ns,
			Labels: map[string]string{
				DebugManagedByLabel: FieldManager,
				DebugLabel:          string(DebugModeNode),
			},
			Annotations: map[string]string{
				DebugUserAnnotation:   o.Username,
				DebugSourceAnnotation: node,
			},
		},
		Spec: corev1.PodSpec{
			NodeName:              node,
			RestartPolicy:         corev1.RestartPolicyNever,
			ActiveDeadlineSeconds: int64Ptr(ttlSeconds(o.PodTTL)),
			Tolerations:           []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Containers: []corev1.Container{
				{
					Name:                     cname,
					Image:                    o.Image,
					Command:                  slices.Clone(o.Command),
					Stdin:                    true,
					TTY:                      true,
					TerminationMessagePolicy: corev1.TerminationMessageReadFile,
					ImagePullPolicy:          DebugPullPolicy,
				},
			},
		},
	}
	for _, s := range o.ImagePullSecrets {
		pod.Spec.ImagePullSecrets = append(pod.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: s})
	}
	if err := ApplyDebugProfile(pod, cname, o.Profile, DebugModeNode); err != nil {
		return nil, "", err
	}
	return pod, cname, nil
}

// maxNodePullSecrets bounds the pull secrets put on one node debug pod.
const maxNodePullSecrets = 20

// NodePullSecrets names the image pull secrets a node debug pod in ns uses:
// the namespace's registry Secrets (types kubernetes.io/dockerconfigjson and
// kubernetes.io/dockercfg) and those its default ServiceAccount lists. Unlike
// a workload, a node debug pod names no pull secret of its own, so a private
// registry worked only on nodes that had the image or node-level credentials.
// It reads names only (metadata), best effort: what cannot be read is skipped.
func (c *Client) NodePullSecrets(ctx context.Context, ns string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(n string) {
		if n != "" && !seen[n] && len(out) < maxNodePullSecrets {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, typ := range []string{string(corev1.SecretTypeDockerConfigJson), string(corev1.SecretTypeDockercfg)} {
		var list metav1.PartialObjectMetadataList
		q := url.Values{"fieldSelector": {"type=" + typ}, "limit": {"50"}}
		if err := getJSON(ctx, c, []string{"api", "v1", "namespaces", ns, "secrets"}, q, "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1", &list); err != nil {
			continue
		}
		for _, it := range list.Items {
			add(it.Name)
		}
	}
	var sa corev1.ServiceAccount
	if err := getJSON(ctx, c, []string{"api", "v1", "namespaces", ns, "serviceaccounts", "default"}, nil, "application/json", &sa); err == nil {
		for _, r := range sa.ImagePullSecrets {
			add(r.Name)
		}
	}
	slices.Sort(out)
	return out
}

// CreateNodeDebugPod creates a node debug pod in ns targeting node.
func (c *Client) CreateNodeDebugPod(ctx context.Context, ns, node string, o NodeOptions) (podName, container string, err error) {
	if c.readOnly {
		return "", "", ErrReadOnly
	}
	if o.ImagePullSecrets == nil {
		o.ImagePullSecrets = c.NodePullSecrets(ctx, ns)
	}
	pod, cname, err := BuildNodeDebugPod(ns, node, o)
	if err != nil {
		return "", "", err
	}
	body, err := jsonMarshal(pod)
	if err != nil {
		return "", "", err
	}
	resp, err := c.send(ctx, http.MethodPost, []string{"api", "v1", "namespaces", ns, "pods"}, url.Values{"fieldManager": {FieldManager}}, "application/json", body)
	if err != nil {
		return "", "", err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return pod.Name, cname, nil
}

// DeleteDebugPod deletes pod ns/name with grace period 0, refusing any pod that
// does not carry the k9w.io/debug label. A missing pod (404) is not an error.
func (c *Client) DeleteDebugPod(ctx context.Context, ns, name string) error {
	if c.readOnly {
		return ErrReadOnly
	}
	var pod corev1.Pod
	err := getJSON(ctx, c, []string{"api", "v1", "namespaces", ns, "pods", name}, nil, "application/json", &pod)
	if err != nil {
		if se, ok := AsStatus(err); ok && se.Code == http.StatusNotFound {
			return nil
		}
		return err
	}
	if pod.Labels[DebugLabel] == "" {
		return ErrNotDebugPod
	}
	opts := map[string]any{
		"kind":               "DeleteOptions",
		"apiVersion":         "v1",
		"gracePeriodSeconds": int64(0),
		"propagationPolicy":  PropagateBackground,
	}
	if pod.UID != "" {
		opts["preconditions"] = map[string]string{"uid": string(pod.UID)}
	}
	body, err := jsonMarshal(opts)
	if err != nil {
		return err
	}
	resp, err := c.send(ctx, http.MethodDelete, []string{"api", "v1", "namespaces", ns, "pods", name}, nil, "application/json", body)
	if err != nil {
		if se, ok := AsStatus(err); ok && se.Code == http.StatusNotFound {
			return nil
		}
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return nil
}
