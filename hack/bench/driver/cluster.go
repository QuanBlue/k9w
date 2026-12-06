package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Labels of the objects the driver creates: static pods make the cluster size,
// churn pods come and go, probe pods measure the latency of watch events.
const (
	labelKind  = "bench"
	kindStatic = "static"
	kindChurn  = "churn"
	kindProbe  = "probe"
	probeNS    = "bench-000"
)

// createJobs is how many pods fill creates at once (a var for tests).
var createJobs = 64

type cluster struct {
	cs    *kubernetes.Clientset
	nodes int // nodes that exist
}

func newCluster(kubeconfig string) (*cluster, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(cfg.Host, "127.0.0.1") && !strings.Contains(cfg.Host, "localhost") {
		// The driver creates and deletes thousands of objects.
		return nil, fmt.Errorf("refusing to load %s: the benchmark only runs against a local cluster", cfg.Host)
	}
	cfg.QPS = -1 // no client-side rate limit
	cfg.UserAgent = "bench-driver"
	cfg.WarningHandler = rest.NoWarnings{}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &cluster{cs: cs}, nil
}

func nodeName(i int) string  { return fmt.Sprintf("bench-node-%04d", i) }
func namespace(i int) string { return fmt.Sprintf("bench-%03d", i) }

// fill grows the cluster to the size of p and waits until every pod runs.
func (c *cluster) fill(ctx context.Context, p preset) error {
	if err := c.rbac(ctx); err != nil {
		return err
	}
	for i := range p.Namespaces {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace(i)}}
		if _, err := c.cs.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	for i := c.nodes; i < p.Nodes; i++ {
		if _, err := c.cs.CoreV1().Nodes().Create(ctx, node(nodeName(i)), metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	c.nodes = p.Nodes

	have := map[string]bool{}
	opt := metav1.ListOptions{LabelSelector: labelKind + "=" + kindStatic, Limit: 2000}
	for {
		l, err := c.cs.CoreV1().Pods("").List(ctx, opt)
		if err != nil {
			return err
		}
		for i := range l.Items {
			have[l.Items[i].Name] = true
		}
		if opt.Continue = l.Continue; l.Continue == "" {
			break
		}
	}
	var (
		wg     sync.WaitGroup
		failed atomic.Pointer[error]
		jobs   = make(chan int)
	)
	for range createJobs {
		wg.Go(func() {
			for i := range jobs {
				pod := benchPod(fmt.Sprintf("bench-app-%05d", i), namespace(i%p.Namespaces), nodeName(i%p.Nodes), kindStatic, i)
				if err := c.create(ctx, pod); err != nil {
					failed.CompareAndSwap(nil, &err)
				}
			}
		})
	}
	need := p.Pods - len(have)
	for i := 0; need > 0 && failed.Load() == nil; i++ {
		if have[fmt.Sprintf("bench-app-%05d", i)] {
			continue
		}
		select {
		case jobs <- i:
			need--
		case <-ctx.Done():
			need = 0
		}
	}
	close(jobs)
	wg.Wait()
	if err := failed.Load(); err != nil {
		return *err
	}
	return c.waitRunning(ctx, 10*time.Minute)
}

var (
	createRetryDelay    = 200 * time.Millisecond
	waitRunningInterval = 2 * time.Second
	waitMetricsInterval = 3 * time.Second
	churnKeepSeconds    = 5.0
)

// create creates a pod, retrying while the namespace has no default
// ServiceAccount yet or the API server is busy.
func (c *cluster) create(ctx context.Context, pod *corev1.Pod) error {
	var err error
	for attempt := range 60 {
		_, err = c.cs.CoreV1().Pods(pod.Namespace).Create(ctx, pod, metav1.CreateOptions{})
		switch {
		case err == nil || apierrors.IsAlreadyExists(err):
			return nil
		case apierrors.IsForbidden(err) && strings.Contains(err.Error(), "serviceaccount"),
			apierrors.IsTooManyRequests(err), apierrors.IsServerTimeout(err), apierrors.IsTimeout(err):
			select {
			case <-time.After(time.Duration(min(attempt+1, 10)) * createRetryDelay):
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			return err
		}
	}
	return err
}

func (c *cluster) waitRunning(ctx context.Context, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		l, err := c.cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: "status.phase=Pending", Limit: 1})
		if err != nil {
			return err
		}
		if len(l.Items) == 0 && l.Continue == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("pods are still pending")
		}
		select {
		case <-time.After(waitRunningInterval):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// waitMetrics waits until metrics-server reports at least want pods.
func (c *cluster) waitMetrics(ctx context.Context, want int, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	got := 0
	for time.Now().Before(deadline) {
		b, err := c.cs.RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/pods").DoRaw(ctx)
		if err == nil {
			if got = strings.Count(string(b), `"containers":`); got >= want {
				return nil
			}
		}
		select {
		case <-time.After(waitMetricsInterval):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fmt.Errorf("metrics-server reports %d of %d pods", got, want)
}

// podBytes is the size of one pod object as the API server serves it.
func (c *cluster) podBytes(ctx context.Context) (int, error) {
	b, err := c.cs.CoreV1().RESTClient().Get().Namespace(probeNS).Resource("pods").Name("bench-app-00000").DoRaw(ctx)
	return len(b), err
}

// rbac lets the viewer accounts of the login scenarios read what dev mode reads.
func (c *cluster) rbac(ctx context.Context) error {
	role := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "bench-viewer-extra"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{"get", "list", "watch"}},
			{APIGroups: []string{"metrics.k8s.io"}, Resources: []string{"pods", "nodes"}, Verbs: []string{"get", "list"}},
		},
	}
	if _, err := c.cs.RbacV1().ClusterRoles().Create(ctx, role, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	for _, name := range []string{"view", role.Name} {
		b := &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "bench-k9w-viewer-" + name},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name},
			Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "k9w:viewer"}},
		}
		if _, err := c.cs.RbacV1().ClusterRoleBindings().Create(ctx, b, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return nil
}

func node(name string) *corev1.Node {
	res := corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse("64"),
		corev1.ResourceMemory: resource.MustParse("256Gi"),
		corev1.ResourcePods:   resource.MustParse("500"),
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Annotations: map[string]string{
				"kwok.x-k8s.io/node": "fake",
				// Where metrics-server reads the usage of this fake node.
				"metrics.k8s.io/resource-metrics-path": "/metrics/nodes/" + name + "/metrics/resource",
			},
			Labels: map[string]string{"type": "kwok", "kubernetes.io/hostname": name, "node-role.kubernetes.io/worker": ""},
		},
		Status: corev1.NodeStatus{Allocatable: res, Capacity: res},
	}
}

// benchPod is a pod of ordinary size: two containers with environment,
// resources, a probe and volumes. It is bound to its node at once, so the
// cluster needs no scheduler.
func benchPod(name, ns, nodeName, kind string, i int) *corev1.Pod {
	app := fmt.Sprintf("app-%02d", i%40)
	var env []corev1.EnvVar
	for e := range 8 {
		env = append(env, corev1.EnvVar{Name: fmt.Sprintf("SETTING_%d", e), Value: "a-value-of-ordinary-length-for-" + app})
	}
	probe := &corev1.Probe{
		ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt32(8080)}},
		PeriodSeconds: 10,
	}
	container := func(n string, port int32) corev1.Container {
		return corev1.Container{
			Name:  n,
			Image: "registry.example.com/team/" + app + "/" + n + ":v1.42.7",
			Env:   env,
			Ports: []corev1.ContainerPort{{Name: n[:4], ContainerPort: port}},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse("512Mi")},
			},
			ReadinessProbe: probe,
			VolumeMounts:   []corev1.VolumeMount{{Name: "config", MountPath: "/etc/app"}, {Name: "tmp", MountPath: "/tmp"}},
		}
	}
	no, grace := false, int64(0)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			Labels:    map[string]string{labelKind: kind, "app.kubernetes.io/name": app, "app.kubernetes.io/part-of": "bench", "pod-template-hash": "7d4b9c6f5d"},
			Annotations: map[string]string{
				"prometheus.io/scrape": "true",
				"prometheus.io/port":   "8080",
				"checksum/config":      "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
			},
		},
		Spec: corev1.PodSpec{
			NodeName:                      nodeName,
			AutomountServiceAccountToken:  &no,
			TerminationGracePeriodSeconds: &grace,
			Containers:                    []corev1.Container{container("server", 8080), container("sidecar", 9090)},
			Volumes: []corev1.Volume{
				{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: app}}}},
				{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			},
		},
	}
}

// churn creates rate pods a second and deletes the oldest churn pod as often,
// once a few seconds' worth exist. It returns a function that stops it, removes
// the churn pods and says how many were created and deleted while it ran.
func (c *cluster) churn(ctx context.Context, p preset) (stop func() (created, deleted int)) {
	ctx, cancel := context.WithCancel(ctx)
	var (
		wg               sync.WaitGroup
		created, deleted atomic.Int64
		queue            = make(chan *corev1.Pod, 100000)
	)
	keep := int(p.ChurnRate * churnKeepSeconds)
	wg.Go(func() {
		t := time.NewTicker(time.Duration(float64(time.Second) / p.ChurnRate))
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			pod := benchPod(fmt.Sprintf("bench-churn-%d-%d", time.Now().Unix(), i), namespace(i%p.Namespaces), nodeName(i%p.Nodes), kindChurn, i)
			wg.Go(func() {
				if err := c.create(ctx, pod); err == nil {
					created.Add(1)
					queue <- pod
				} else if ctx.Err() == nil {
					log.Printf("churn create: %v", err)
				}
			})
			if len(queue) > keep {
				old := <-queue
				wg.Go(func() {
					if err := c.cs.CoreV1().Pods(old.Namespace).Delete(ctx, old.Name, deleteNow()); err == nil {
						deleted.Add(1)
					} else if ctx.Err() == nil {
						log.Printf("churn delete: %v", err)
					}
				})
			}
		}
	})
	return func() (int, int) {
		cancel()
		wg.Wait()
		cleanup, done := context.WithTimeout(context.Background(), 2*time.Minute)
		defer done()
		c.deleteKind(cleanup, p, kindChurn)
		return int(created.Load()), int(deleted.Load())
	}
}

func deleteNow() metav1.DeleteOptions {
	grace := int64(0)
	return metav1.DeleteOptions{GracePeriodSeconds: &grace}
}

func (c *cluster) deleteKind(ctx context.Context, p preset, kind string) {
	for i := range p.Namespaces {
		err := c.cs.CoreV1().Pods(namespace(i)).DeleteCollection(ctx, deleteNow(), metav1.ListOptions{LabelSelector: labelKind + "=" + kind})
		if err != nil {
			log.Printf("cleanup of %s pods in %s: %v", kind, namespace(i), err)
		}
	}
}
