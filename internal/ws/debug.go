package ws

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
)

// debugCleanupTimeout bounds deleting a copy or node debug pod on session end,
// disconnect or server shutdown.
var debugCleanupTimeout = 5 * time.Second

// debugCreateGrace is how long the create request of a debug session that has
// ended may still take. Cutting it off at once would leave a pod that the
// cluster made and nobody deletes.
var debugCreateGrace = 5 * time.Second

const maxDebugSetImages = 32

// IsNodeDebugAdmin reports whether id may run node debug on its cluster. It
// always needs admin rights on that cluster — cluster-wide admin (k9w:admin) or
// cluster admin (k9w:cluster-admin), so a super-admin whose access is lowered
// on a cluster is refused there — and debug-node-role narrows that: "admin"
// (the default) takes both, "cluster-admin" only cluster admins, "super-admin"
// only super-admin accounts. Dev mode may always. On unresolved identities
// (Member == nil, e.g. unit tests) k9w:super-admin counts as admin rights.
func IsNodeDebugAdmin(id kube.Identity, role string) bool {
	if id.Dev {
		return true
	}
	super := roles.IsSuperAdmin(id.AccountGroups())
	clusterAdmin := slices.Contains(id.Groups, roles.ClusterAdmin)
	admin := clusterAdmin || slices.Contains(id.Groups, "k9w:admin") || (id.Member == nil && super)
	switch role {
	case config.DebugNodeRoleSuperAdmin:
		return admin && super
	case config.DebugNodeRoleClusterAdmin:
		return clusterAdmin || (admin && super)
	default:
		return admin
	}
}

// nodeDebugRoleText names who debug-node-role lets run node debug, for refusals.
func nodeDebugRoleText(role string) string {
	switch role {
	case config.DebugNodeRoleSuperAdmin:
		return "a super-admin"
	case config.DebugNodeRoleClusterAdmin:
		return "cluster-admin access on this cluster"
	default:
		return "administrator or cluster-admin access on this cluster"
	}
}

func (c *conn) debugEnabled() bool {
	if c.h != nil && c.h.DebugEnabledFn != nil {
		return c.h.DebugEnabledFn()
	}
	return c.h != nil && c.h.DebugEnabled
}

func (c *conn) debugConfig() config.Debug {
	var d config.Debug
	if c.h != nil && c.h.DebugConfigFn != nil {
		d = c.h.DebugConfigFn()
	} else if c.h != nil {
		d = c.h.DebugConfig
	}
	if d.NodeNamespace == "" {
		d.NodeNamespace = config.DefaultDebugNodeNamespace
	}
	if d.PodTTL <= 0 {
		d.PodTTL = config.DefaultDebugPodTTL
	}
	return d
}

func (c *conn) clusterDebug(dbg config.Debug) ClusterDebug {
	if c.h != nil && c.h.ClusterDebugFn != nil {
		cd := c.h.ClusterDebugFn(c.id.Cluster)
		if cd.NodeNamespace == "" {
			cd.NodeNamespace = config.DefaultDebugNodeNamespace
		}
		return cd
	}
	ns := dbg.NodeNamespace
	if ns == "" {
		ns = config.DefaultDebugNodeNamespace
	}
	return ClusterDebug{
		Enabled:       true,
		NodeEnabled:   dbg.NodeEnabled,
		NodeNamespace: ns,
	}
}

func debugResource(mode string) string {
	switch kube.DebugMode(mode) {
	case kube.DebugModeEphemeral:
		return "pods/ephemeralcontainers"
	case kube.DebugModeCopy:
		return "pods/debug"
	case kube.DebugModeNode:
		return "nodes/debug"
	default:
		return "pods/debug"
	}
}

func boolOrDefault(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// debug starts an interactive debug session (ephemeral container, copy pod, or
// node pod) following the exact gate order of ADR 0027 / plan §4.3. Every
// refusal is audited and creates nothing in Kubernetes.
func (c *conn) debug(m ClientMsg) {
	dbg := c.debugConfig()
	cdbg := c.clusterDebug(dbg)
	cmd := m.Command
	if len(cmd) == 0 {
		cmd = []string{"sh"}
	}
	targetNS := m.NS
	targetName := m.Pod
	if kube.DebugMode(m.Mode) == kube.DebugModeNode {
		targetNS = cdbg.NodeNamespace
		targetName = m.Node
	}
	ev := AuditEvent{
		Action:    "debug.start",
		User:      c.id.Username,
		SourceIP:  c.clientIP(),
		Resource:  debugResource(m.Mode),
		Namespace: targetNS,
		Name:      targetName,
		Cluster:   c.id.Cluster,
		Command:   auditCommand(cmd),
		Mode:      m.Mode,
		Image:     m.Image,
		Profile:   m.Profile,
		Target:    m.Target,
		Node:      m.Node,
	}

	// Gate 1: feature-exec, global feature-debug master switch, and per-cluster debug switches.
	if !c.execEnabled() {
		ev.Outcome = "denied: feature_disabled"
		c.audit(ev)
		msg := "debug containers require shell access (enable feature-exec in Admin > Server)"
		if kube.DebugMode(m.Mode) == kube.DebugModeNode {
			msg = "node debug requires shell access (enable feature-exec in Admin > Server)"
		}
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "feature_disabled", msg))
		return
	}
	if !c.debugEnabled() {
		ev.Outcome = "denied: feature_disabled"
		c.audit(ev)
		msg := "debug containers are disabled on this server (enable feature-debug in Admin > Server > Debug)"
		if kube.DebugMode(m.Mode) == kube.DebugModeNode {
			msg = "node debug is disabled on this server (enable feature-debug in Admin > Server > Debug and node debug in Admin > Clusters > Edit > Debug)"
		}
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "feature_disabled", msg))
		return
	}
	if !cdbg.Enabled {
		ev.Outcome = "denied: feature_disabled"
		c.audit(ev)
		msg := "debug containers are disabled on this cluster (enable Debug in Admin > Clusters > Edit > Debug)"
		if kube.DebugMode(m.Mode) == kube.DebugModeNode {
			msg = "node debug is disabled on this cluster (enable Debug and Node debug in Admin > Clusters > Edit > Debug)"
		}
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "feature_disabled", msg))
		return
	}
	if kube.DebugMode(m.Mode) == kube.DebugModeNode && !cdbg.NodeEnabled {
		ev.Outcome = "denied: feature_disabled"
		c.audit(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "feature_disabled", "node debug is disabled on this cluster (enable Node debug in Admin > Clusters > Edit > Debug)"))
		return
	}

	// Gate 2: two-factor step-up (outside dev).
	if !c.h.Dev && (c.h.StepUp == nil || c.h.StepUp(c.req) != nil) {
		ev.Outcome = "denied: stepup_required"
		c.audit(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusUnauthorized, "stepup_required", "verify your second factor to start a debug session"))
		return
	}

	// Gate 3: session re-check.
	if !c.sessionValid() {
		ev.Outcome = "denied: session_invalid"
		c.audit(ev)
		return
	}

	// Gate 4: message validation.
	cols, rows, msg := validateDebugMsg(m, cmd)
	if msg != "" {
		ev.Outcome = "denied: bad_request"
		c.audit(ev)
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, msg))
		return
	}

	// Gate 5: image allowlist, normalising docker.io/library/.
	// Both the debug image and every copy.setImage entry are checked.
	if badImg := disallowedDebugImage(m, dbg); badImg != "" {
		ev.Outcome = "denied: image_not_allowed"
		c.audit(ev)
		c.refusedByCluster(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "image_not_allowed", "image "+badImg+" is not in the allowed debug images list"))
		return
	}

	// Gate 6: profile allowed (sysadmin only when debug-sysadmin-profile is on).
	if kube.DebugProfile(m.Profile) == kube.ProfileSysadmin && !dbg.SysadminProfile {
		ev.Outcome = "denied: profile_not_allowed"
		c.audit(ev)
		c.refusedByCluster(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "profile_not_allowed", "the sysadmin debug profile is disabled on this server (enable debug-sysadmin-profile in Admin > Server > Debug)"))
		return
	}

	// Gate 7: node mode requires the role debug-node-role names.
	if nodeRole := c.debugConfig().NodeRole; kube.DebugMode(m.Mode) == kube.DebugModeNode && !IsNodeDebugAdmin(c.id, nodeRole) {
		ev.Outcome = "denied: role_required"
		c.audit(ev)
		c.refusedByCluster(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "role_required", "node debug requires "+nodeDebugRoleText(nodeRole)+" (debug-node-role in Admin > Server > Debug)"))
		return
	}

	// Gate 8: protected namespace (for node mode, check debug-node-namespace).
	if c.protected(ClientMsg{ID: m.ID, NS: targetNS, Pod: m.Pod}, "debug") {
		ev.Outcome = "denied: namespace_protected"
		c.audit(ev)
		return
	}

	src, ok := c.streamer(m.ID)
	if !ok {
		ev.Outcome = "error"
		c.audit(ev)
		return
	}
	dbgSrc, ok := src.(DebugStreamer)
	if !ok {
		ev.Outcome = "error"
		c.audit(ev)
		c.enqueue(errFrame(m.ID, http.StatusNotImplemented, "debug sessions are not supported by this stream backend"))
		return
	}

	c.release(m.ID)
	st := c.newStream(m.ID, true)
	st.debug = true
	st.debugMode = m.Mode
	st.ns = targetNS
	if kube.DebugMode(m.Mode) == kube.DebugModeEphemeral {
		st.pod = m.Pod
	}
	done := func() {}
	if c.h != nil {
		free, limit, ok := c.h.takeShell(c.id.Username)
		if !ok {
			st.cancel()
			st.kill()
			ev.Outcome = "denied: " + ReasonTooManyTerminals
			c.audit(ev)
			c.enqueue(tooManyTerminals(m.ID, limit))
			return
		}
		done = free
	}
	if !c.start(st) {
		st.cancel()
		st.kill()
		done()
		ev.Outcome = "denied: " + ReasonTooManyTerminals
		c.audit(ev)
		c.enqueue(tooManyTerminals(m.ID, c.maxExec()))
		return
	}
	st.sizes <- kube.TerminalSize{Cols: uint16(cols), Rows: uint16(rows)}

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer done()
		defer c.endStream(st)
		defer c.dropTerm(st)
		c.runDebug(st, dbgSrc, m, cmd, targetNS, dbg, ev)
	}()
}

func validateDebugMsg(m ClientMsg, cmd []string) (cols, rows int, errMsg string) {
	if !validStreamID(m.ID) {
		return 0, 0, "debug ids must be printable ASCII"
	}
	if !kube.ValidDebugMode(m.Mode) {
		return 0, 0, "mode must be ephemeral, copy, or node"
	}
	if !kube.ValidDebugProfile(m.Profile) {
		return 0, 0, "profile must be general, baseline, restricted, netadmin, or sysadmin"
	}
	needImage := true
	switch kube.DebugMode(m.Mode) {
	case kube.DebugModeEphemeral:
		if m.NS == "" || !kube.ValidNamespace(m.NS) {
			return 0, 0, "invalid namespace"
		}
		if !kube.ValidPodName(m.Pod) {
			return 0, 0, "invalid pod name"
		}
		if !kube.ValidContainerName(m.Target) {
			return 0, 0, "invalid target container name"
		}
	case kube.DebugModeCopy:
		if m.NS == "" || !kube.ValidNamespace(m.NS) {
			return 0, 0, "invalid namespace"
		}
		if !kube.ValidPodName(m.Pod) {
			return 0, 0, "invalid pod name"
		}
		if m.Copy != nil {
			if m.Copy.AttachTo != "" && m.Copy.AttachTo != "debug" {
				if !kube.ValidContainerName(m.Copy.AttachTo) {
					return 0, 0, "invalid attachTo container name"
				}
				needImage = false
			}
			if len(m.Copy.SetImage) > maxDebugSetImages {
				return 0, 0, "too many setImage entries"
			}
			for cname, img := range m.Copy.SetImage {
				if cname == "" || !kube.ValidContainerName(cname) {
					return 0, 0, "invalid container name in setImage"
				}
				if !config.ValidImageRef(img) {
					return 0, 0, "invalid image reference in setImage"
				}
			}
			if rc := m.Copy.ReplaceCommand; rc != nil {
				if rc.Container == "" || !kube.ValidContainerName(rc.Container) {
					return 0, 0, "invalid container name in replaceCommand"
				}
				if !validCommand(rc.Command) {
					return 0, 0, "invalid command in replaceCommand"
				}
			}
		}
	case kube.DebugModeNode:
		if !kube.ValidPodName(m.Node) {
			return 0, 0, "invalid node name"
		}
	}
	if needImage {
		if !config.ValidImageRef(m.Image) {
			return 0, 0, "invalid image reference"
		}
	} else if m.Image != "" && !config.ValidImageRef(m.Image) {
		return 0, 0, "invalid image reference"
	}
	if !validCommand(cmd) {
		return 0, 0, "invalid command"
	}
	cols, rows = m.Cols, m.Rows
	if cols == 0 && rows == 0 {
		cols, rows = 80, 24
	}
	if !validTermSize(cols, rows) {
		return 0, 0, "invalid terminal size"
	}
	return cols, rows, ""
}

func disallowedDebugImage(m ClientMsg, dbg config.Debug) string {
	if m.Image != "" && !config.DebugImageAllowed(m.Image, dbg.Images) {
		return m.Image
	}
	if kube.DebugMode(m.Mode) == kube.DebugModeCopy && m.Copy != nil && len(m.Copy.SetImage) > 0 {
		keys := make([]string, 0, len(m.Copy.SetImage))
		for k := range m.Copy.SetImage {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			img := m.Copy.SetImage[k]
			if !config.DebugImageAllowed(img, dbg.Images) {
				return img
			}
		}
	}
	return ""
}

const debugShellScript = `h=${1:-}
sh_bin=${2:-sh}
case $h in *[!A-Za-z0-9._-]*) h=$(printf '%s' "$h" | tr -cd 'A-Za-z0-9._-' 2>/dev/null) || h='' ;; esac
hb=$h; [ -n "$hb" ] || hb='\h'
p='\[\033[01;32m\]\u@'"${hb}"'\[\033[00m\]:\[\033[01;34m\]\w\[\033[00m\]\$ '
# Exported for any bash started later (chroot /host, su, bash): it applies the prompt once.
export K9W_PS1="$p" PROMPT_COMMAND='[ "${K9W_P:-}" = "$$" ] || { K9W_P=$$; PS1="$K9W_PS1"; alias ls >/dev/null 2>&1 || { command ls --color=auto -d / >/dev/null 2>&1 && alias ls="ls --color=auto"; }; alias ll >/dev/null 2>&1 || alias ll="ls -alF"; }'
case ${sh_bin##*/} in
  bash)
    export PS1="$p"
    exec "$sh_bin" -i
    ;;
  zsh)
    hz=$h; [ -n "$hz" ] || hz='%m'
    export PS1="%B%F{green}%n@${hz}%f%b:%B%F{blue}%~%f%b%# "
    exec "$sh_bin" -f -i
    ;;
  *)
    unset ENV
    if [ -n "${BASH_VERSION:-}" ] && [ "${sh_bin##*/}" = "sh" ]; then
      export PS1="$p"
      exec "$sh_bin" -i
    fi
    case $("$sh_bin" --help 2>&1 || true) in
      *BusyBox*) export PS1="$p" ;;
      *)
        u=$(id -un 2>/dev/null || printf '%s' "${USER:-user}")
        case $u in *[!A-Za-z0-9._-]*) u=user ;; esac
        s='$'; [ "$(id -u 2>/dev/null)" = 0 ] && s='#'
        hn=${h:-$(hostname 2>/dev/null || printf k9w)}
        case $hn in *[!A-Za-z0-9._-]*) hn=k9w ;; esac
        export PS1="${u}@${hn}:\${PWD}${s} "
        ;;
    esac
    exec "$sh_bin" -i
    ;;
esac`

// isPlainShellCommand reports whether cmd is a single-token plain shell name
// (e.g. "sh", "bash", "ash", "zsh", "dash", or "/bin/sh").
func isPlainShellCommand(cmd []string) bool {
	if len(cmd) != 1 || cmd[0] == "" {
		return false
	}
	s := cmd[0]
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '/'
		if !ok {
			return false
		}
	}
	base := path.Base(s)
	switch base {
	case "sh", "bash", "ash", "zsh", "dash":
	default:
		return false
	}
	if s == base {
		return true
	}
	return strings.HasPrefix(s, "/") && path.Clean(s) == s
}

// wrapDebugShellCommand wraps plain shell commands so interactive debug sessions
// start with an Ubuntu-style colored prompt naming host (pod or node) without
// interpolating host into the shell script. Non-shell commands run unchanged.
func wrapDebugShellCommand(cmd []string, host string) []string {
	if !isPlainShellCommand(cmd) {
		return cmd
	}
	shArg := cmd[0]
	runner := shArg
	if path.Base(shArg) == "zsh" {
		// zsh without `emulate sh` uses different glob negation in `case`; run the wrapper with /bin/sh.
		runner = "/bin/sh"
	}
	return []string{runner, "-c", debugShellScript, "k9w", host, shArg}
}

func (c *conn) runDebug(st *ioStream, src DebugStreamer, m ClientMsg, cmd []string, targetNS string, dbg config.Debug, ev AuditEvent) {
	start := time.Now()
	ev.SessionID = newExecID()

	var (
		createdPod       string
		createdContainer string
		kind             kube.ContainerKind
		createErr        error
	)

	// The names are chosen here, so that the audit log and the cleanup know them
	// whatever becomes of the request.
	ctrName := kube.DebugContainerName()
	podName := ""
	switch kube.DebugMode(m.Mode) {
	case kube.DebugModeCopy:
		podName = kube.DebugCopyName(m.Pod)
	case kube.DebugModeNode:
		podName = kube.NodeDebugName(m.Node)
	}
	ev.Op = newExecID()
	planned := ev
	planned.Action, planned.Outcome, planned.Pod, planned.Container = "write.start", "started", podName, ctrName
	if m.Copy != nil && m.Copy.AttachTo != "" && m.Copy.AttachTo != "debug" {
		planned.Container = m.Copy.AttachTo
	}
	c.audit(planned)

	cctx, ccancel := context.WithCancel(context.WithoutCancel(st.ctx))
	defer ccancel()
	defer context.AfterFunc(st.ctx, func() {
		select {
		case <-time.After(debugCreateGrace):
			ccancel()
		case <-cctx.Done():
		}
	})()

	switch kube.DebugMode(m.Mode) {
	case kube.DebugModeEphemeral:
		c.sendStream(st, outFrame{b: debugStatusFrame(st.id, "adding ephemeral container")})
		createdPod = m.Pod
		kind = kube.ContainerEphemeral
		createdContainer, createErr = src.AddEphemeralContainer(cctx, targetNS, m.Pod, kube.EphemeralSpec{
			Name:    ctrName,
			Image:   m.Image,
			Profile: kube.DebugProfile(m.Profile),
			Target:  m.Target,
			Command: wrapDebugShellCommand(cmd, m.Pod),
		})
	case kube.DebugModeCopy:
		c.sendStream(st, outFrame{b: debugStatusFrame(st.id, "creating debug copy pod")})
		kind = kube.ContainerRegular
		launchCmd := cmd
		if m.Copy == nil || m.Copy.AttachTo == "" || m.Copy.AttachTo == "debug" {
			launchCmd = wrapDebugShellCommand(cmd, m.Pod)
		}
		co := kube.CopyOptions{
			Image:          m.Image,
			Profile:        kube.DebugProfile(m.Profile),
			Command:        launchCmd,
			Username:       c.id.Username,
			ShareProcesses: true,
			StripLabels:    true,
			StripProbes:    true,
			PodTTL:         dbg.PodTTL,
			PodName:        podName,
			ContainerName:  ctrName,
		}
		if m.Copy != nil {
			co.ShareProcesses = boolOrDefault(m.Copy.ShareProcesses, true)
			co.StripLabels = boolOrDefault(m.Copy.StripLabels, true)
			co.StripProbes = boolOrDefault(m.Copy.StripProbes, true)
			co.SetImage = m.Copy.SetImage
			co.AttachTo = m.Copy.AttachTo
			if m.Copy.ReplaceCommand != nil {
				co.ReplaceCommand = &kube.ReplaceCommand{
					Container: m.Copy.ReplaceCommand.Container,
					Command:   m.Copy.ReplaceCommand.Command,
				}
			}
		}
		createdPod, createdContainer, createErr = src.CreateDebugCopy(cctx, targetNS, m.Pod, co)
	case kube.DebugModeNode:
		c.sendStream(st, outFrame{b: debugStatusFrame(st.id, "creating node debug pod")})
		kind = kube.ContainerRegular
		createdPod, createdContainer, createErr = src.CreateNodeDebugPod(cctx, targetNS, m.Node, kube.NodeOptions{
			Image:         m.Image,
			Profile:       kube.DebugProfile(m.Profile),
			Command:       wrapDebugShellCommand(cmd, m.Node),
			Username:      c.id.Username,
			PodTTL:        dbg.PodTTL,
			PodName:       podName,
			ContainerName: ctrName,
		})
	}

	if createErr != nil {
		failed := "error"
		if errors.Is(createErr, kube.ErrOutcomeUnknown) {
			// Sent, and no answer: the cluster may have made it.
			failed = "unknown"
			ev.Pod, ev.Container = podName, planned.Container
			if podName != "" {
				dctx, dcancel := context.WithTimeout(context.Background(), debugCleanupTimeout)
				err := src.DeleteDebugPod(dctx, targetNS, podName)
				dcancel()
				if err != nil {
					ev.Cleanup = "failed"
					c.log.Warn("debug pod cleanup failed", "ns", targetNS, "pod", podName, "user", c.id.Username, "err", err)
				} else {
					ev.Cleanup, failed = "deleted", "error"
				}
			}
		}
		if st.ctx.Err() != nil {
			ev.Outcome = failed
			ev.Reason = endClosed
			if c.ctx.Err() != nil {
				ev.Reason = endDisconnected
			}
			// Ended by the server (a switch turned off, access taken away) while
			// the pod was being made: the client still waits to be told.
			ex := st.expireErr.Load()
			if r := st.reason(); ex != nil && r != "" {
				ev.Reason = r
			}
			c.audit(ev)
			if ex != nil {
				c.sendDebugFinal(st, errReasonFrame(st.id, ex.code, ex.reason, ex.message))
			}
			return
		}
		if reason, statusCode, msg := classifyDebugCreateErr(kube.DebugMode(m.Mode), targetNS, createErr); reason != "" {
			if reason == "rbac" {
				ev.Outcome = "denied: rbac"
				c.refusedByCluster(ev)
			} else {
				ev.Outcome = "denied: " + reason
			}
			c.audit(ev)
			c.sendDebugFinal(st, errReasonFrame(st.id, statusCode, reason, msg))
			return
		}
		ev.Outcome = failed
		c.audit(ev)
		c.sendDebugFinal(st, streamErrFrame(st.id, createErr))
		return
	}

	// Update stream target under lock so accessRechecker reads it race-free.
	c.mu.Lock()
	st.pod = createdPod
	st.container = createdContainer
	c.mu.Unlock()

	ev.Pod = createdPod
	ev.Container = createdContainer
	startedEv := ev
	startedEv.Outcome = "started"
	c.audit(startedEv)

	var cleanupOnce sync.Once
	var cleanupState string
	var cleanupErr error
	cleanupPod := func() (string, error) {
		cleanupOnce.Do(func() {
			if kube.DebugMode(m.Mode) == kube.DebugModeEphemeral {
				cleanupState = "ephemeral"
				return
			}
			dctx, dcancel := context.WithTimeout(context.Background(), debugCleanupTimeout)
			defer dcancel()
			if err := src.DeleteDebugPod(dctx, targetNS, createdPod); err != nil {
				c.log.Warn("debug pod cleanup failed", "ns", targetNS, "pod", createdPod, "user", c.id.Username, "err", err)
				cleanupState = "failed"
				cleanupErr = err
				return
			}
			cleanupState = "deleted"
		})
		return cleanupState, cleanupErr
	}
	// Safety net: ensure pod deletion even on unexpected returns.
	defer cleanupPod()

	// Wait for the container to reach Running state, emitting debugStatus progress.
	waitErr := src.WaitContainerRunning(st.ctx, targetNS, createdPod, createdContainer, kind, func(text string) {
		c.sendStream(st, outFrame{b: debugStatusFrame(st.id, text)})
	})
	if waitErr != nil {
		cleanup, cerr := cleanupPod()
		ex := st.expireErr.Load()
		reason := st.reason()
		outcome := endError
		switch {
		case ex != nil:
			if reason == "" {
				reason = ex.reason
			}
			outcome = reason
			c.sendDebugFinal(st, errCleanupFrame(st.id, ex.code, ex.reason, ex.message, cleanup))
		case c.ctx.Err() != nil:
			if reason == "" {
				reason = endDisconnected
			}
			outcome = reason
		case st.ctx.Err() != nil:
			if reason == "" {
				reason = endClosed
			}
			outcome = reason
		case forbidden(waitErr):
			reason = "rbac"
			outcome = "denied: rbac"
			ev.Outcome = outcome
			c.refusedByCluster(ev)
			c.sendDebugFinal(st, errCleanupFrame(st.id, http.StatusForbidden, "rbac", kubeErrMsg(waitErr), cleanup))
		default:
			var we *kube.DebugWaitError
			if errors.As(waitErr, &we) {
				code := http.StatusBadGateway
				if we.Reason == "start_timeout" {
					code = http.StatusGatewayTimeout
				}
				reason = we.Reason
				if reason == "" {
					reason = endError
				}
				c.sendDebugFinal(st, errCleanupFrame(st.id, code, we.Reason, we.Message, cleanup))
			} else {
				reason = endError
				c.sendDebugFinal(st, errCleanupFrame(st.id, http.StatusBadGateway, "", kubeErrMsg(waitErr), cleanup))
			}
		}
		if cerr != nil && outcome != "denied: rbac" {
			outcome = "error"
		}
		ev.Action, ev.Op = "debug.end", ""
		ev.Outcome = outcome
		ev.Reason = reason
		ev.Duration = time.Since(start)
		ev.Cleanup = cleanup
		c.audit(ev)
		return
	}

	var readyOnce sync.Once
	sendReady := func() {
		readyOnce.Do(func() {
			c.sendStream(st, outFrame{b: debugReadyFrame(st.id, targetNS, createdPod, createdContainer)})
			c.openTerm(st, targetNS, createdPod, createdContainer)
		})
	}
	st.onUp = sendReady

	go c.watchShell(st)
	returned := make(chan struct{})
	go st.hangUp(c.hangupWait(), returned)

	code, err := src.Attach(st.proc, targetNS, createdPod, createdContainer, kube.ExecOptions{
		Container: createdContainer,
		Stdin:     &stdinReader{st: st},
		Stdout:    &termWriter{c: c, st: st},
		Resize:    st.nextSize,
	})
	close(returned)
	st.kill()

	if err == nil {
		sendReady()
	}

	cleanup, cerr := cleanupPod()
	ex := st.expireErr.Load()
	reason := st.reason()
	outcome := ""
	switch {
	case ex != nil:
		if reason == "" {
			reason = ex.reason
		}
		outcome = reason
		c.sendDebugFinal(st, errCleanupFrame(st.id, ex.code, ex.reason, ex.message, cleanup))
	case reason != "":
		outcome = reason
	case c.ctx.Err() != nil:
		reason = endDisconnected
		outcome = reason
	case st.ctx.Err() != nil:
		reason = endClosed
		outcome = reason
	case err == nil:
		reason = endExited
		outcome = reason
		c.sendDebugFinal(st, exitCleanupFrame(st.id, code, cleanup))
	case forbidden(err):
		reason = "rbac"
		outcome = "denied: rbac"
		ev.Outcome = outcome
		c.refusedByCluster(ev)
		c.sendDebugFinal(st, errCleanupFrame(st.id, http.StatusForbidden, "rbac", kubeErrMsg(err), cleanup))
	default:
		reason = endError
		outcome = "error"
		c.log.Debug("debug attach failed", "err", err)
		c.sendDebugFinal(st, errCleanupFrame(st.id, http.StatusBadGateway, "", debugAttachErrMsg(err), cleanup))
	}
	if cerr != nil && outcome != "denied: rbac" {
		outcome = "error"
	}

	ev.Action, ev.Op = "debug.end", ""
	ev.Outcome = outcome
	ev.Reason = reason
	ev.Duration = time.Since(start)
	ev.Cleanup = cleanup
	if err == nil {
		ev.ExitCode = &code
	}
	c.audit(ev)
}

func (c *conn) sendDebugFinal(st *ioStream, f []byte) {
	if !c.waitSpace(c.ctx) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streams[st.id] == st {
		delete(c.streams, st.id)
		c.enqueue(f)
	}
}

func isPodSecurityErr(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "violates podsecurity") || strings.Contains(low, "podsecurity")
}

func isNamespaceNotFoundErr(mode kube.DebugMode, err error, raw string) bool {
	if !apierrors.IsNotFound(err) {
		if se, ok := kube.AsStatus(err); !ok || se.Code != http.StatusNotFound {
			return false
		}
	}
	if mode == kube.DebugModeNode {
		return true
	}
	return strings.Contains(strings.ToLower(raw), "namespaces ")
}

func classifyDebugCreateErr(mode kube.DebugMode, targetNS string, err error) (reason string, status int, msg string) {
	raw := kubeErrMsg(err)
	if forbidden(err) {
		if isPodSecurityErr(raw) {
			if mode == kube.DebugModeNode {
				return "pod_security", http.StatusForbidden, fmt.Sprintf(
					"Pod Security Admission refused the node debug pod in namespace %q (%s). Fix: pick a privileged namespace in Admin > Clusters > Edit > Debug, or run: kubectl label namespace %s pod-security.kubernetes.io/enforce=privileged --overwrite",
					targetNS, raw, targetNS,
				)
			}
			return "pod_security", http.StatusForbidden, fmt.Sprintf(
				"Pod Security Admission refused the debug container in namespace %q (%s). Try the baseline or restricted profile, or adjust the namespace Pod Security labels.",
				targetNS, raw,
			)
		}
		return "rbac", http.StatusForbidden, raw
	}
	if isNamespaceNotFoundErr(mode, err, raw) {
		return "namespace_not_found", http.StatusNotFound, fmt.Sprintf(
			"Node debug namespace %q does not exist on this cluster. Fix: create it (kubectl create namespace %s) or choose an existing namespace in Admin > Clusters > Edit > Debug.",
			targetNS, targetNS,
		)
	}
	return "", 0, ""
}

func kubeErrMsg(err error) string {
	if se, ok := kube.AsStatus(err); ok {
		return se.Message
	}
	if kube.IsIdentityError(err) {
		return "not allowed for this user"
	}
	return "cannot reach the Kubernetes API server"
}

func debugAttachErrMsg(err error) string {
	if se, ok := kube.AsStatus(err); ok {
		return se.Message
	}
	if kube.IsIdentityError(err) {
		return "not allowed for this user"
	}
	msg := err.Error()
	if len(msg) > 300 {
		cut := len(msg) - 300
		for cut < len(msg) && !utf8.RuneStart(msg[cut]) {
			cut++
		}
		msg = "..." + msg[cut:]
	}
	return "debug attach failed: " + msg
}
