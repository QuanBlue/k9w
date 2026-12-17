package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/client-go/util/exec"
	"k8s.io/streaming/pkg/httpstream"
)

// LogOptions selects a container log stream.
type LogOptions struct {
	Container    string
	Follow       bool
	Previous     bool
	Timestamps   bool
	TailLines    *int64 // nil = whole log
	SinceSeconds int64  // 0 = no limit
}

// Logs opens a container log stream. The caller reads it incrementally and
// closes it; nothing is buffered here.
func (c *Client) Logs(ctx context.Context, ns, pod string, o LogOptions) (io.ReadCloser, error) {
	q := url.Values{}
	if o.Container != "" {
		q.Set("container", o.Container)
	}
	if o.Follow {
		q.Set("follow", "true")
	}
	if o.Previous {
		q.Set("previous", "true")
	}
	if o.Timestamps {
		q.Set("timestamps", "true")
	}
	if o.TailLines != nil {
		q.Set("tailLines", strconv.FormatInt(*o.TailLines, 10))
	}
	if o.SinceSeconds > 0 {
		q.Set("sinceSeconds", strconv.FormatInt(o.SinceSeconds, 10))
	}
	resp, err := c.getStream(ctx, []string{"api", "v1", "namespaces", ns, "pods", pod, "log"}, q, "text/plain, */*")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// TerminalSize is a terminal size in character cells.
type TerminalSize struct{ Cols, Rows uint16 }

// ExecOptions configures an interactive exec. A TTY is always allocated, so
// stdout and stderr arrive merged on Stdout.
type ExecOptions struct {
	Container string
	Command   []string
	Stdin     io.Reader
	Stdout    io.Writer
	// Resize blocks until the next size and returns false when there are no more.
	Resize func() (TerminalSize, bool)
	// Raw runs the command without a TTY, for byte-exact input and output
	// (file transfer): stdin is opened only when Stdin is set, and Stderr, when
	// set, gets the error output apart from Stdout. Resize is ignored.
	Raw    bool
	Stderr io.Writer
}

type sizeQueue func() (TerminalSize, bool)

func (f sizeQueue) Next() *remotecommand.TerminalSize {
	s, ok := f()
	if !ok {
		return nil
	}
	return &remotecommand.TerminalSize{Width: s.Cols, Height: s.Rows}
}

// The SPDY transports of client-go, as variables: they fail only on a config
// the WebSocket transport, built first from the same config, already refused,
// so tests replace them to reach those failures.
var (
	spdyRoundTripperFor = spdy.RoundTripperFor
	newSPDYExecutor     = remotecommand.NewSPDYExecutorRejectRedirects
)

// Exec runs a command in a container with a TTY, using the WebSocket
// protocol with SPDY as fallback. It returns the exit code when the process
// ended (err == nil), or an error (a *StatusError when the API server refused).
func (c *Client) Exec(ctx context.Context, ns, pod string, o ExecOptions) (int, error) {
	if c.readOnly || c.cfg == nil {
		return -1, ErrReadOnly
	}
	u := c.base.JoinPath("api", "v1", "namespaces", ns, "pods", pod, "exec")
	q := url.Values{"command": o.Command, "stdin": {"true"}, "stdout": {"true"}, "tty": {"true"}}
	if o.Raw {
		q.Set("tty", "false")
		q.Set("stdin", strconv.FormatBool(o.Stdin != nil))
		q.Set("stderr", strconv.FormatBool(o.Stderr != nil))
	}
	if o.Container != "" {
		q.Set("container", o.Container)
	}
	u.RawQuery = q.Encode()

	// A remote cluster's dial-time address policy does not reach the executors
	// of client-go; the session goes through a checked forwarder (execdial.go).
	cfg, u, fwd, err := execTransport(ctx, c.cfg, u)
	if err != nil {
		return -1, err
	}
	if fwd != nil {
		defer fwd.close()
	}
	n, err := c.runExec(ctx, cfg, u, o)
	if err != nil && fwd != nil {
		if derr := fwd.dialErr(); derr != nil {
			return -1, derr
		}
	}
	return n, err
}

func (c *Client) runExec(ctx context.Context, cfg *rest.Config, u *url.URL, o ExecOptions) (int, error) {
	opts := remotecommand.StreamOptions{Stdin: o.Stdin, Stdout: o.Stdout, Tty: true}
	if o.Raw {
		opts = remotecommand.StreamOptions{Stdin: o.Stdin, Stdout: o.Stdout, Stderr: o.Stderr}
	} else if o.Resize != nil {
		opts.TerminalSizeQueue = sizeQueue(o.Resize)
	}
	// Executors are not safe for concurrent use; build them per session.
	wsExec, err := remotecommand.NewWebSocketExecutor(cfg, http.MethodGet, u.String())
	if err != nil {
		return -1, err
	}
	err = wsExec.StreamWithContext(ctx, opts)
	if err != nil && (httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)) {
		// An API refusal (RBAC, missing pod) would be refused over SPDY too,
		// and only the WebSocket path keeps its status code.
		if se := upgradeStatus(err); se != nil && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden || se.Code == http.StatusNotFound) {
			return -1, se
		}
		// A redirect of the upgrade is refused, as by every other client (redirect.go).
		rt, upgrader, serr := spdyRoundTripperFor(cfg)
		if serr != nil {
			return -1, serr
		}
		spdyExec, serr := newSPDYExecutor(rt, upgrader, http.MethodPost, u)
		if serr != nil {
			return -1, serr
		}
		err = spdyExec.StreamWithContext(ctx, opts)
	}
	if err == nil {
		return 0, nil
	}
	var ee exec.ExitError
	if errors.As(err, &ee) && ee.Exited() {
		return ee.ExitStatus(), nil
	}
	if se := apiStatus(err); se != nil {
		return -1, se
	}
	return -1, err
}

func apiStatus(err error) *StatusError {
	var as apierrors.APIStatus
	if errors.As(err, &as) {
		if st := as.Status(); st.Code >= 400 {
			return &StatusError{Code: int(st.Code), Reason: string(st.Reason), Message: st.Message}
		}
	}
	return nil
}

// upgradeStatus returns the API status inside a failed WebSocket upgrade.
func upgradeStatus(err error) *StatusError {
	var ufe *httpstream.UpgradeFailureError
	if errors.As(err, &ufe) && ufe.Cause != nil {
		return apiStatus(ufe.Cause)
	}
	return nil
}
