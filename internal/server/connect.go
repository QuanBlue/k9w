package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	maxConnectBody   = 4 << 10
	maxConnectOut    = 4 << 10
	connectTimeout   = 20 * time.Second
	connectExecLimit = 15 * time.Second
)

type connectRequest struct {
	Container string `json:"container"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	TLS       bool   `json:"tls"`
}

// connectResult is returned by POST /api/connect/{ns}/{pod}. Every string
// field comes from a fixed allowlist; raw container output is never returned.
type connectResult struct {
	DNS       string `json:"dns"`
	TCP       string `json:"tcp"`
	TLS       string `json:"tls"`
	LatencyMs int    `json:"latencyMs,omitempty"`
	Summary   string `json:"summary"`
}

// connectProbeScript is a fixed, read-only DNS/TCP/TLS probe executed inside
// the target container. $1 is host, $2 is port, $3 is "1" for TLS or "0".
// It never logs in, sends application payloads, or prints environment data.
const connectProbeScript = `
host="$1"
port="$2"
want_tls="$3"

run_py() {
  "$1" - "$host" "$port" "$want_tls" <<'PY'
import ipaddress, socket, ssl, sys, time
host, port, want_tls = sys.argv[1], int(sys.argv[2]), sys.argv[3] == "1"
try:
    ipaddress.ip_address(host)
    print("K9W_PROBE_DNS=ip")
except ValueError:
    try:
        socket.getaddrinfo(host, port, type=socket.SOCK_STREAM)
        print("K9W_PROBE_DNS=ok")
    except OSError:
        print("K9W_PROBE_DNS=fail")
        print("K9W_PROBE_TCP=skipped")
        print("K9W_PROBE_TLS=skipped")
        sys.exit(0)
t0 = time.monotonic()
try:
    s = socket.create_connection((host, port), timeout=5)
except ConnectionRefusedError:
    ms = int((time.monotonic() - t0) * 1000)
    print("K9W_PROBE_TCP=refused")
    print("K9W_PROBE_MS=%d" % ms)
    print("K9W_PROBE_TLS=skipped")
    sys.exit(0)
except (TimeoutError, socket.timeout):
    ms = int((time.monotonic() - t0) * 1000)
    print("K9W_PROBE_TCP=timeout")
    print("K9W_PROBE_MS=%d" % ms)
    print("K9W_PROBE_TLS=skipped")
    sys.exit(0)
except OSError:
    ms = int((time.monotonic() - t0) * 1000)
    print("K9W_PROBE_TCP=fail")
    print("K9W_PROBE_MS=%d" % ms)
    print("K9W_PROBE_TLS=skipped")
    sys.exit(0)
ms = int((time.monotonic() - t0) * 1000)
print("K9W_PROBE_TCP=ok")
print("K9W_PROBE_MS=%d" % ms)
if not want_tls:
    s.close()
    print("K9W_PROBE_TLS=skipped")
    sys.exit(0)
try:
    ctx = ssl.create_default_context()
    with ctx.wrap_socket(s, server_hostname=host):
        pass
    print("K9W_PROBE_TLS=ok")
except ssl.SSLCertVerificationError:
    print("K9W_PROBE_TLS=cert_fail")
except OSError:
    print("K9W_PROBE_TLS=fail")
finally:
    try:
        s.close()
    except OSError:
        pass
PY
}

if command -v python3 >/dev/null 2>&1; then
  run_py python3
  exit 0
fi

is_ip=0
case "$host" in
  *:*) is_ip=1 ;;
  *)
    case "$host" in
      *[!0-9.]*) is_ip=0 ;;
      *) is_ip=1 ;;
    esac
    ;;
esac

if [ "$is_ip" = "1" ]; then
  echo "K9W_PROBE_DNS=ip"
elif command -v getent >/dev/null 2>&1; then
  if getent ahosts "$host" >/dev/null 2>&1 || getent hosts "$host" >/dev/null 2>&1; then
    echo "K9W_PROBE_DNS=ok"
  else
    echo "K9W_PROBE_DNS=fail"
    echo "K9W_PROBE_TCP=skipped"
    echo "K9W_PROBE_TLS=skipped"
    exit 0
  fi
elif command -v nslookup >/dev/null 2>&1; then
  if nslookup "$host" >/dev/null 2>&1; then
    echo "K9W_PROBE_DNS=ok"
  else
    echo "K9W_PROBE_DNS=fail"
    echo "K9W_PROBE_TCP=skipped"
    echo "K9W_PROBE_TLS=skipped"
    exit 0
  fi
else
  echo "K9W_PROBE_DNS=skipped"
fi

tcp_ok=0
if command -v nc >/dev/null 2>&1; then
  if nc -z -w 5 "$host" "$port" >/dev/null 2>&1; then
    echo "K9W_PROBE_TCP=ok"
    tcp_ok=1
  else
    echo "K9W_PROBE_TCP=fail"
  fi
elif command -v bash >/dev/null 2>&1; then
  if command -v timeout >/dev/null 2>&1; then
    timeout 5 bash -c 'exec 3<>"/dev/tcp/$1/$2"' _ "$host" "$port" >/dev/null 2>&1
    rc=$?
    if [ "$rc" = "0" ]; then
      echo "K9W_PROBE_TCP=ok"
      tcp_ok=1
    elif [ "$rc" = "124" ]; then
      echo "K9W_PROBE_TCP=timeout"
    else
      echo "K9W_PROBE_TCP=fail"
    fi
  else
    if bash -c 'exec 3<>"/dev/tcp/$1/$2"' _ "$host" "$port" >/dev/null 2>&1; then
      echo "K9W_PROBE_TCP=ok"
      tcp_ok=1
    else
      echo "K9W_PROBE_TCP=fail"
    fi
  fi
else
  echo "K9W_PROBE_TCP=notool"
  echo "K9W_PROBE_TLS=skipped"
  exit 0
fi

if [ "$want_tls" != "1" ] || [ "$tcp_ok" != "1" ]; then
  echo "K9W_PROBE_TLS=skipped"
  exit 0
fi

if command -v openssl >/dev/null 2>&1; then
  case "$host" in
    *:*) otarget="[$host]:$port" ;;
    *) otarget="$host:$port" ;;
  esac
  if command -v timeout >/dev/null 2>&1; then
    if timeout 5 openssl s_client -connect "$otarget" -servername "$host" -verify_return_error </dev/null >/dev/null 2>&1; then
      echo "K9W_PROBE_TLS=ok"
    else
      echo "K9W_PROBE_TLS=fail"
    fi
  else
    if openssl s_client -connect "$otarget" -servername "$host" -verify_return_error </dev/null >/dev/null 2>&1; then
      echo "K9W_PROBE_TLS=ok"
    else
      echo "K9W_PROBE_TLS=fail"
    fi
  fi
else
  echo "K9W_PROBE_TLS=notool"
fi
`

func probeCommand(host string, port int, tls bool) []string {
	tlsFlag := "0"
	if tls {
		tlsFlag = "1"
	}
	return []string{"sh", "-c", connectProbeScript, "sh", host, strconv.Itoa(port), tlsFlag}
}

// limitedBuffer discards bytes past limit so a noisy container cannot grow memory.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.limit - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			l.buf.Write(p[:rem])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return l.buf.String() }

var (
	validProbeDNS = map[string]bool{"ok": true, "fail": true, "ip": true, "skipped": true}
	validProbeTCP = map[string]bool{"ok": true, "refused": true, "timeout": true, "fail": true, "skipped": true, "notool": true}
	validProbeTLS = map[string]bool{"ok": true, "fail": true, "cert_fail": true, "skipped": true, "notool": true}
)

// parseConnectOutput parses only the fixed K9W_PROBE_* markers emitted by
// connectProbeScript. Any arbitrary text from the container is ignored.
func parseConnectOutput(raw string, wantTLS bool) connectResult {
	var res connectResult
	found := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "K9W_PROBE_DNS":
			if validProbeDNS[v] {
				res.DNS = v
				found = true
			}
		case "K9W_PROBE_TCP":
			if validProbeTCP[v] {
				res.TCP = v
				found = true
			}
		case "K9W_PROBE_TLS":
			if validProbeTLS[v] {
				res.TLS = v
				found = true
			}
		case "K9W_PROBE_MS":
			if ms, err := strconv.Atoi(v); err == nil && ms >= 0 && ms <= 60000 {
				res.LatencyMs = ms
			}
		}
	}
	if !found {
		return connectResult{
			DNS:     "no_shell",
			TCP:     "no_shell",
			TLS:     "no_shell",
			Summary: "container has no shell or probe tool; use an ephemeral debug container to test connectivity",
		}
	}
	if res.DNS == "" {
		res.DNS = "skipped"
	}
	if res.TCP == "" {
		res.TCP = "fail"
	}
	if res.TLS == "" {
		if wantTLS {
			res.TLS = "fail"
		} else {
			res.TLS = "skipped"
		}
	}
	res.Summary = formatConnectSummary(res, wantTLS)
	return res
}

func formatConnectSummary(r connectResult, wantTLS bool) string {
	var parts []string
	switch r.DNS {
	case "ip":
		parts = append(parts, "DNS: ip")
	default:
		parts = append(parts, "DNS: "+r.DNS)
	}
	tcpPart := "TCP: " + r.TCP
	if r.LatencyMs > 0 && (r.TCP == "ok" || r.TCP == "refused" || r.TCP == "timeout" || r.TCP == "fail") {
		tcpPart += fmt.Sprintf(" (%d ms)", r.LatencyMs)
	}
	parts = append(parts, tcpPart)
	if wantTLS {
		tlsLabel := r.TLS
		if tlsLabel == "cert_fail" {
			tlsLabel = "certificate verification failed"
		}
		parts = append(parts, "TLS: "+tlsLabel)
	}
	return strings.Join(parts, ", ")
}

// handleConnect serves POST /api/connect/{ns}/{pod}. It runs a fixed,
// read-only DNS/TCP/TLS connectivity probe inside the container using the
// user's own pods/exec RBAC, gated by feature-exec, protected namespaces,
// step-up 2FA, and (when X-K9w-AI-Proposal is set) exact proposal matching.
func (s *Server) handleConnect() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ns, pod := r.PathValue("ns"), r.PathValue("pod")
		var perr error
		if ns == "" || !kube.ValidNamespace(ns) {
			perr = errors.New("invalid namespace")
		} else if pod == "" || !kube.ValidName(pod) {
			perr = errors.New("invalid pod name")
		}
		a := attempt{
			ev:          audit.Event{Action: audit.PodConnect, Resource: "v1/pods", Namespace: ns, Name: pod},
			perr:        perr,
			verb:        "connect",
			enabled:     func(f config.Features) bool { return f.Exec },
			disabledMsg: "shell access is disabled on this server",
			proposal:    true,
			timeout:     connectTimeout,
		}
		a.run = func(r *http.Request, c *kube.Client, ev *audit.Event) error {
			var req connectRequest
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConnectBody))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil || dec.More() {
				return badRequest("bad_request", `body must be {"container":"...","host":"...","port":1..65535,"tls":false}`)
			}
			req.Host = strings.TrimSpace(req.Host)
			if req.Container == "" || !kube.ValidName(req.Container) {
				return badRequest("bad_request", "container must be a valid container name")
			}
			if !ai.ValidProbeHost(req.Host) {
				return badRequest("bad_request", "host must be a valid hostname or IP address")
			}
			if req.Port < 1 || req.Port > 65535 {
				return badRequest("bad_request", "port must be between 1 and 65535")
			}
			if err := claimProposal(r, ai.Executed{
				Kind:      ai.ActionConnect,
				GVR:       "v1/pods",
				Namespace: ns,
				Name:      pod,
				Container: req.Container,
				Host:      req.Host,
				Port:      req.Port,
				TLS:       req.TLS,
			}); err != nil {
				return err
			}

			probeCtx, cancel := context.WithTimeout(r.Context(), connectExecLimit)
			defer cancel()

			stdout := &limitedBuffer{limit: maxConnectOut}
			stderr := &limitedBuffer{limit: maxConnectOut}
			execFn := c.Exec
			if s.connectExec != nil {
				execFn = s.connectExec
			}
			_, err := execFn(probeCtx, ns, pod, kube.ExecOptions{
				Container: req.Container,
				Command:   probeCommand(req.Host, req.Port, req.TLS),
				Raw:       true,
				Stdout:    stdout,
				Stderr:    stderr,
			})
			if err != nil {
				// API server refusals (403 Forbidden, 404 Not Found, 401) propagate
				// so the gate writes the matching status and audit outcome.
				if _, ok := kube.AsStatus(err); ok {
					return err
				}
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
					res := connectResult{
						DNS:     "skipped",
						TCP:     "timeout",
						TLS:     "skipped",
						Summary: "DNS: skipped, TCP: timeout",
					}
					if req.TLS {
						res.Summary += ", TLS: skipped"
					}
					ev.Detail = strings.TrimSpace(fmt.Sprintf("%s container=%s target=%s:%d tls=%t dns=%s tcp=%s tls_res=%s",
						ev.Detail, req.Container, req.Host, req.Port, req.TLS, res.DNS, res.TCP, res.TLS))
					reportProposal(r, "done", res.Summary)
					writeJSON(w, http.StatusOK, res)
					return nil
				}
				// Exec failure such as missing sh in distroless: parseConnectOutput
				// will see no K9W_PROBE_ markers and return no_shell cleanly.
			}

			res := parseConnectOutput(stdout.String(), req.TLS)
			ev.Detail = strings.TrimSpace(fmt.Sprintf("%s container=%s target=%s:%d tls=%t dns=%s tcp=%s tls_res=%s",
				ev.Detail, req.Container, req.Host, req.Port, req.TLS, res.DNS, res.TCP, res.TLS))
			reportProposal(r, "done", res.Summary)
			writeJSON(w, http.StatusOK, res)
			return nil
		}
		s.gate(w, r, a)
	})
}
