package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/remotecommand"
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
	resp, err := c.get(ctx, []string{"api", "v1", "namespaces", ns, "pods", pod, "log"}, q, "text/plain, */*")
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
}

type sizeQueue func() (TerminalSize, bool)

func (f sizeQueue) Next() *remotecommand.TerminalSize {
	s, ok := f()
	if !ok {
		return nil
	}
	return &remotecommand.TerminalSize{Width: s.Cols, Height: s.Rows}
}

// Exec runs a command in a container with a TTY, using the WebSocket
// protocol with SPDY as fallback. It returns the exit code when the process
// ended (err == nil), or an error (a *StatusError when the API server refused).
func (c *Client) Exec(ctx context.Context, ns, pod string, o ExecOptions) (int, error) {
	if c.readOnly || c.cfg == nil {
		return -1, ErrReadOnly
	}
	u := c.base.JoinPath("api", "v1", "namespaces", ns, "pods", pod, "exec")
	q := url.Values{"command": o.Command, "stdin": {"true"}, "stdout": {"true"}, "tty": {"true"}}
	if o.Container != "" {
		q.Set("container", o.Container)
	}
	u.RawQuery = q.Encode()

	opts := remotecommand.StreamOptions{Stdin: o.Stdin, Stdout: o.Stdout, Tty: true}
	if o.Resize != nil {
		opts.TerminalSizeQueue = sizeQueue(o.Resize)
	}
	// Executors are not safe for concurrent use; build them per session.
	wsExec, err := remotecommand.NewWebSocketExecutor(c.cfg, http.MethodGet, u.String())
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
		spdyExec, serr := remotecommand.NewSPDYExecutor(c.cfg, http.MethodPost, u)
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
