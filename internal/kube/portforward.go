// Port forwarding. k9w opens no local port: every connection its HTTP proxy
// makes to a pod is a port-forward stream of its own through the API server,
// opened with the user's identity, so the API server authorizes each one.

package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
)

// CanPortForward asks the API server, as this identity, whether it may create
// pods/portforward on the pod (a SelfSubjectAccessReview). nil: it may. A
// refusal is a *StatusError with code 403. The answer is checked again by the
// API server when a stream is opened.
func (c *Client) CanPortForward(ctx context.Context, ns, pod string) error {
	if c.readOnly {
		return ErrReadOnly
	}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview",
		"spec": map[string]any{"resourceAttributes": map[string]string{
			"verb": "create", "version": "v1", "resource": "pods", "subresource": "portforward", "namespace": ns, "name": pod,
		}},
	})
	if err != nil {
		return err
	}
	u := c.base.JoinPath("apis", "authorization.k8s.io", "v1", "selfsubjectaccessreviews")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return statusFromBody(resp)
	}
	var review struct {
		Status struct {
			Allowed bool `json:"allowed"`
		} `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxErrorBody)).Decode(&review); err != nil {
		return fmt.Errorf("decode access review: %w", err)
	}
	if !review.Status.Allowed {
		return &StatusError{Code: http.StatusForbidden, Reason: "Forbidden",
			Message: fmt.Sprintf("you may not create pods/portforward on pod %q in namespace %q", pod, ns)}
	}
	return nil
}

// ForwardPod is what a port forward needs to know of its pod.
type ForwardPod struct {
	// UID tells a pod apart from a later one of the same name.
	UID         string
	Phase       string
	IP          string
	Terminating bool
}

// PodForForward reads the pod with the user's identity.
func (c *Client) PodForForward(ctx context.Context, ns, name string) (ForwardPod, error) {
	obj, err := c.GetObject(ctx, podsGVR, ns, name)
	if err != nil {
		return ForwardPod{}, err
	}
	var p struct {
		Metadata struct {
			UID               string `json:"uid"`
			DeletionTimestamp string `json:"deletionTimestamp"`
		} `json:"metadata"`
		Status struct {
			Phase string `json:"phase"`
			PodIP string `json:"podIP"`
		} `json:"status"`
	}
	if err := convert(obj, &p); err != nil {
		return ForwardPod{}, err
	}
	return ForwardPod{UID: p.Metadata.UID, Phase: p.Status.Phase, IP: p.Status.PodIP, Terminating: p.Metadata.DeletionTimestamp != ""}, nil
}

func convert(in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func noBackend(code int, reason, format string, args ...any) error {
	return &StatusError{Code: code, Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// ServiceBackend picks what a port of a Service leads to: a ready pod from the
// Service's EndpointSlices, in the Service's namespace, and the port in that
// pod (the Service's targetPort as the slice resolved it). Refusals are
// *StatusError.
func (c *Client) ServiceBackend(ctx context.Context, ns, name string, port int) (pod string, podPort int, err error) {
	obj, err := c.GetObject(ctx, GVR{Version: "v1", Resource: "services"}, ns, name)
	if err != nil {
		return "", 0, err
	}
	var svc struct {
		Spec struct {
			Type  string `json:"type"`
			Ports []struct {
				Name     string `json:"name"`
				Port     int    `json:"port"`
				Protocol string `json:"protocol"`
			} `json:"ports"`
		} `json:"spec"`
	}
	if err := convert(obj, &svc); err != nil {
		return "", 0, err
	}
	portName, found := "", false
	for _, p := range svc.Spec.Ports {
		if p.Port == port && (p.Protocol == "" || p.Protocol == "TCP") {
			portName, found = p.Name, true
			break
		}
	}
	if !found || svc.Spec.Type == "ExternalName" {
		return "", 0, noBackend(http.StatusBadRequest, "BadRequest", "service %q has no TCP port %d that leads to a pod", name, port)
	}

	type endpointSlice struct {
		Ports []struct {
			Name     string `json:"name"`
			Port     int    `json:"port"`
			Protocol string `json:"protocol"`
		} `json:"ports"`
		Endpoints []struct {
			Conditions struct {
				Ready *bool `json:"ready"`
			} `json:"conditions"`
			TargetRef *struct {
				Kind      string `json:"kind"`
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"targetRef"`
		} `json:"endpoints"`
	}
	var list struct {
		Items []endpointSlice `json:"items"`
	}
	q := url.Values{"labelSelector": {"kubernetes.io/service-name=" + name}, "limit": {"500"}}
	if err := getJSON(ctx, c, []string{"apis", "discovery.k8s.io", "v1", "namespaces", ns, "endpointslices"}, q, "application/json", &list); err != nil {
		return "", 0, err
	}
	type backend struct {
		pod  string
		port int
	}
	var ready []backend
	for _, s := range list.Items {
		target := 0
		for _, p := range s.Ports {
			if p.Name == portName && (p.Protocol == "" || p.Protocol == "TCP") {
				target = p.Port
			}
		}
		if target < 1 || target > 65535 {
			continue
		}
		for _, e := range s.Endpoints {
			r := e.TargetRef
			// A slice may name any address; only a pod of this namespace counts.
			if (e.Conditions.Ready == nil || *e.Conditions.Ready) && r != nil && r.Kind == "Pod" &&
				(r.Namespace == "" || r.Namespace == ns) && ValidPodName(r.Name) {
				ready = append(ready, backend{r.Name, target})
			}
		}
	}
	if len(ready) == 0 {
		return "", 0, noBackend(http.StatusConflict, "NoReadyPod", "service %q has no ready pod on port %d", name, port)
	}
	b := slices.MinFunc(ready, func(a, b backend) int { return strings.Compare(a.pod, b.pod) })
	return b.pod, b.port, nil
}

// DialPod opens one connection to a port of a pod through the port-forward
// subresource, with the user's identity. ctx bounds the opening only; the
// connection lasts until it is closed. Deadlines on it do nothing.
func (c *Client) DialPod(ctx context.Context, ns, pod string, port int) (net.Conn, error) {
	if c.readOnly || c.cfg == nil {
		return nil, ErrReadOnly
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u := c.base.JoinPath("api", "v1", "namespaces", ns, "pods", pod, "portforward")
	// A remote cluster's dial-time address policy does not reach the upgrade
	// transports of client-go; the connection goes through a checked forwarder
	// (execdial.go), which lives as long as the connection does.
	life, end := context.WithCancel(context.WithoutCancel(ctx))
	cfg, u, fwd, err := execTransport(life, c.cfg, u)
	if err != nil {
		end()
		return nil, err
	}
	release := func() {
		if fwd != nil {
			_ = fwd.close()
		}
		end()
	}
	type result struct {
		conn *podStream
		err  error
	}
	done := make(chan result, 1)
	go func() {
		// The dialers of client-go take no context.
		pc, err := openPodStream(cfg, u, port, release)
		done <- result{pc, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			if fwd != nil {
				if derr := fwd.dialErr(); derr != nil {
					r.err = derr
				}
			}
			release()
			return nil, r.err
		}
		return r.conn, nil
	case <-ctx.Done():
		release()
		go func() {
			if r := <-done; r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// dialStreams upgrades to the multiplexed port-forward protocol: SPDY over a
// WebSocket (Kubernetes 1.30 and later), and plain SPDY when that upgrade is
// refused. The second is a POST, which RBAC authorizes as "create".
func dialStreams(cfg *rest.Config, u *url.URL) (httpstream.Connection, error) {
	ws, err := portforward.NewSPDYOverWebsocketDialerForStreaming(u, cfg)
	if err != nil {
		return nil, err
	}
	conn, protocol, err := ws.Dial(portforward.PortForwardProtocolV1Name)
	if err != nil && (httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)) {
		rt, upgrader, rerr := spdy.RoundTripperFor(cfg)
		if rerr != nil {
			return nil, rerr
		}
		status := &statusRecorder{next: rt}
		// A redirect must not take the user's credentials elsewhere.
		hc := &http.Client{Transport: status, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		conn, protocol, err = spdy.NewDialerForStreaming(upgrader, hc, http.MethodPost, u).Dial(portforward.PortForwardProtocolV1Name)
		if err != nil && status.code >= http.StatusBadRequest {
			return nil, &StatusError{Code: status.code, Reason: strings.ReplaceAll(http.StatusText(status.code), " ", ""),
				Message: "the API server refused the port forward"}
		}
	}
	if err != nil {
		if se := apiStatus(err); se != nil {
			return nil, se
		}
		return nil, err
	}
	if protocol != portforward.PortForwardProtocolV1Name {
		_ = conn.Close()
		return nil, fmt.Errorf("kubernetes: unexpected port-forward protocol %q", protocol)
	}
	return conn, nil
}

// statusRecorder keeps the status of an upgrade response: the SPDY dialer of
// client-go reports only its message.
type statusRecorder struct {
	next http.RoundTripper
	code int
}

func (s *statusRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := s.next.RoundTrip(r)
	if res != nil {
		s.code = res.StatusCode
	}
	return res, err
}

// maxStreamError bounds the message the kubelet sends about a failed forward.
const maxStreamError = 4 << 10

// openPodStream opens the error stream and the data stream of one forwarded
// connection, as kubectl does for every local connection. release runs when
// the connection is closed.
func openPodStream(cfg *rest.Config, u *url.URL, port int, release func()) (*podStream, error) {
	conn, err := dialStreams(cfg, u)
	if err != nil {
		return nil, err
	}
	h := http.Header{}
	h.Set(corev1.StreamType, corev1.StreamTypeError)
	h.Set(corev1.PortHeader, strconv.Itoa(port))
	h.Set(corev1.PortForwardRequestIDHeader, "0")
	errs, err := conn.CreateStream(h)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("kubernetes: port-forward error stream: %w", err)
	}
	// Nothing is written to it.
	_ = errs.Close()
	h.Set(corev1.StreamType, corev1.StreamTypeData)
	data, err := conn.CreateStream(h)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("kubernetes: port-forward data stream: %w", err)
	}
	s := &podStream{conn: conn, data: data, port: port, release: release}
	go func() {
		// Any message here means the forward failed (nothing listens on the
		// port, the pod went away): the connection is over.
		if msg, _ := io.ReadAll(io.LimitReader(errs, maxStreamError)); len(msg) > 0 {
			s.failed.Store(true)
			_ = s.Close()
		}
	}()
	return s, nil
}

// ErrPodPort is the error of a connection the kubelet gave up on.
var ErrPodPort = errors.New("kubernetes: the port forward to the pod failed")

// podStream is the data stream of one forwarded connection as a net.Conn.
type podStream struct {
	conn    httpstream.Connection
	data    httpstream.Stream
	port    int
	failed  atomic.Bool
	once    sync.Once
	release func()
}

func (s *podStream) Read(p []byte) (int, error) {
	n, err := s.data.Read(p)
	if err != nil && s.failed.Load() {
		err = ErrPodPort
	}
	return n, err
}

func (s *podStream) Write(p []byte) (int, error) { return s.data.Write(p) }

// Close tears the connection down without waiting for the network.
func (s *podStream) Close() error {
	s.once.Do(func() {
		go func() {
			_ = s.data.Reset()
			_ = s.conn.Close()
			s.release()
		}()
	})
	return nil
}

func (s *podStream) LocalAddr() net.Addr  { return podAddr(0) }
func (s *podStream) RemoteAddr() net.Addr { return podAddr(s.port) }

func (s *podStream) SetDeadline(time.Time) error      { return nil }
func (s *podStream) SetReadDeadline(time.Time) error  { return nil }
func (s *podStream) SetWriteDeadline(time.Time) error { return nil }

type podAddr int

func (podAddr) Network() string  { return "portforward" }
func (a podAddr) String() string { return "pod:" + strconv.Itoa(int(a)) }
