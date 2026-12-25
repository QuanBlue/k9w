package ws

// The periodic access re-check. Kubernetes authorizes a watch, a log follow or
// an exec when it is opened and never again, so k9w asks (a
// SelfSubjectAccessReview as the user) whether what is open is still allowed,
// and closes what is not.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// AccessChecker asks the cluster what an identity may do. The Streamer of an
// identity implements it; without it nothing is re-checked.
type AccessChecker interface {
	Can(ctx context.Context, a kube.Access) (bool, error)
}

const (
	defaultAccessInterval = 60 * time.Second
	accessTimeout         = 10 * time.Second
	// maxUnverified is how many checks in a row may get no answer before a
	// stream is closed all the same.
	maxUnverified = 5
)

type verdict int

const (
	accessAllowed verdict = iota
	accessDenied
	accessUnknown
)

// need is what a stream or subscription needs the cluster to keep allowing:
// all of the accesses, or with anyOf one of them.
type need struct {
	of    []kube.Access
	anyOf bool
}

func logNeed(ns, pod string) need {
	return need{of: []kube.Access{{Verb: "get", Version: "v1", Resource: "pods", Subresource: "log", Namespace: ns, Name: pod}}}
}

// execNeed: the WebSocket form of exec is a GET, which older API servers
// authorize as "get" and newer ones also as "create"; the SPDY form is a
// "create". Either keeps the shell.
func execNeed(ns, pod string) need {
	a := kube.Access{Verb: "create", Version: "v1", Resource: "pods", Subresource: "exec", Namespace: ns, Name: pod}
	b := a
	b.Verb = "get"
	return need{of: []kube.Access{a, b}, anyOf: true}
}

func attachNeed(ns, pod string) need {
	a := kube.Access{Verb: "create", Version: "v1", Resource: "pods", Subresource: "attach", Namespace: ns, Name: pod}
	b := a
	b.Verb = "get"
	return need{of: []kube.Access{a, b}, anyOf: true}
}

func watchNeed(k watchKey) need {
	gvr := k.gvr
	if gvr == kube.HelmGVR {
		// Releases are read from Secrets.
		gvr = kube.GVR{Version: "v1", Resource: "secrets"}
	}
	a := kube.Access{Verb: "list", Group: gvr.Group, Version: gvr.Version, Resource: gvr.Resource, Namespace: k.ns, Name: selectedName(k.sel)}
	b := a
	b.Verb = "watch"
	return need{of: []kube.Access{a, b}}
}

// selectedName is the one object a field selector names ("metadata.name=x"):
// a role with resourceNames allows such a list.
func selectedName(sel kube.Selectors) string {
	for part := range strings.SplitSeq(sel.Field, ",") {
		for _, p := range []string{"metadata.name==", "metadata.name="} {
			if v, ok := strings.CutPrefix(part, p); ok {
				return v
			}
		}
	}
	return ""
}

// accessCheck is one pass over a connection: every question is asked once.
type accessCheck struct {
	ac   AccessChecker
	seen map[kube.Access]verdict
}

func (k *accessCheck) ask(ctx context.Context, a kube.Access) verdict {
	if v, ok := k.seen[a]; ok {
		return v
	}
	qctx, cancel := context.WithTimeout(ctx, accessTimeout)
	defer cancel()
	v := accessDenied
	ok, err := k.ac.Can(qctx, a)
	switch {
	case err != nil:
		v = accessUnknown
	case ok:
		v = accessAllowed
	}
	k.seen[a] = v
	return v
}

func (k *accessCheck) verdict(ctx context.Context, n need) verdict {
	out := accessAllowed
	if n.anyOf {
		out = accessDenied
	}
	for _, a := range n.of {
		switch v := k.ask(ctx, a); {
		case n.anyOf && v == accessAllowed:
			return accessAllowed
		case n.anyOf && v == accessUnknown:
			out = accessUnknown
		case !n.anyOf && v == accessDenied:
			return accessDenied
		case !n.anyOf && v == accessUnknown:
			out = accessUnknown
		}
	}
	return out
}

func (c *conn) accessInterval() time.Duration {
	if c.h != nil && c.h.AccessInterval > 0 {
		return c.h.AccessInterval
	}
	return defaultAccessInterval
}

func (c *conn) accessRechecker(ctx context.Context) {
	t := time.NewTicker(c.accessInterval())
	defer t.Stop()
	// Unanswered checks in a row, by subscription or stream. Only this
	// goroutine touches it.
	unverified := map[any]int{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.checkAccess(ctx, unverified)
		}
	}
}

// checkAccess closes the subscriptions, log streams and shells whose access
// the cluster no longer grants.
func (c *conn) checkAccess(ctx context.Context, unverified map[any]int) {
	// A shell that was being opened while shells were switched off is missed by
	// CloseShells; it ends here.
	if c.h.ExecEnabledFn != nil && !c.execEnabled() {
		c.closeShells()
	}
	if c.h.DebugEnabledFn != nil && !c.debugEnabled() {
		c.closeDebug(false, "debug containers were disabled on this server (feature-debug is off)")
	}
	if c.h.ClusterDebugFn != nil {
		cdbg := c.clusterDebug(c.debugConfig())
		if !cdbg.Enabled {
			c.closeDebug(false, "debug containers were disabled on this cluster (Admin > Clusters > Edit > Debug)")
		} else if !cdbg.NodeEnabled {
			c.closeDebug(true, "node debug was disabled on this cluster (Admin > Clusters > Edit > Debug)")
		}
	} else if c.h.DebugConfigFn != nil && !c.debugConfig().NodeEnabled {
		c.closeDebug(true, "node debug was disabled on this server")
	}
	type streamTarget struct {
		st        *ioStream
		ns        string
		pod       string
		container string
	}
	c.mu.Lock()
	subs := make([]*Sub, 0, len(c.subs))
	for _, s := range c.subs {
		subs = append(subs, s)
	}
	var streams []streamTarget
	for _, st := range c.streams {
		if !st.ai {
			streams = append(streams, streamTarget{st: st, ns: st.ns, pod: st.pod, container: st.container})
		}
	}
	c.mu.Unlock()
	if len(subs)+len(streams) == 0 || c.h.Streams == nil {
		clear(unverified)
		return
	}
	src, err := c.h.Streams(c.id)
	if err != nil {
		// The identity has no client any more (its cluster, its groups): the
		// session check ends the socket.
		c.log.Debug("access re-check: no client", "user", c.id.Username, "err", err)
		return
	}
	ac, ok := src.(AccessChecker)
	if !ok {
		return
	}
	k := &accessCheck{ac: ac, seen: map[kube.Access]verdict{}}
	live := map[any]bool{}
	// end decides about one item; true means it has to be closed.
	end := func(item any, v verdict) (reason, message string, close bool) {
		live[item] = true
		switch v {
		case accessDenied:
			return endAccess, "your access in the cluster was removed", true
		case accessUnknown:
			if unverified[item]++; unverified[item] >= maxUnverified {
				return endUnverified, "closed: the cluster did not confirm your access for several checks", true
			}
		default:
			delete(unverified, item)
		}
		return "", "", false
	}
	for _, item := range streams {
		if ctx.Err() != nil {
			return
		}
		st := item.st
		if st.debug && item.pod == "" {
			continue // debug pod not created yet
		}
		n := logNeed(item.ns, item.pod)
		if st.debug {
			n = attachNeed(item.ns, item.pod)
		} else if st.exec {
			n = execNeed(item.ns, item.pod)
		}
		reason, message, done := end(st, k.verdict(ctx, n))
		if !done {
			continue
		}
		c.log.Info("closing a stream: access not confirmed", "user", c.id.Username, "ns", item.ns, "pod", item.pod, "reason", reason)
		if !st.exec {
			c.audit(AuditEvent{Action: "logs", User: c.id.Username, SourceIP: c.clientIP(), Resource: "pods/log", Namespace: item.ns,
				Name: item.pod, Container: item.container, Cluster: c.id.Cluster, Outcome: "denied: " + reason, Reason: reason})
		}
		c.expire(st, reason, http.StatusForbidden, message)
	}
	for _, s := range subs {
		if ctx.Err() != nil {
			return
		}
		key, n, ok := c.hub.watchOf(s)
		if !ok {
			continue // header figures (polled as the user), or ended meanwhile
		}
		reason, message, done := end(s, k.verdict(ctx, n))
		if !done {
			continue
		}
		c.log.Info("closing a watch: access not confirmed", "user", c.id.Username, "resource", key.gvr.String(), "ns", key.ns, "reason", reason)
		// Every socket of the identity shares the watch, and its cached rows
		// must not be handed to a new subscription.
		c.hub.revoke(key, errReasonBody(http.StatusForbidden, reason, fmt.Sprintf("%s: %s", message, key.gvr.Resource)))
	}
	for item := range unverified {
		if !live[item] {
			delete(unverified, item)
		}
	}
}

// watchOf returns the key of the watch s is subscribed to and what it needs.
func (h *Hub) watchOf(s *Sub) (watchKey, need, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.w == nil {
		return watchKey{}, need{}, false
	}
	if o, ok := s.w.src.(*ownNamespaces); ok && o.own.Load() {
		return s.w.key, o.need(), true
	}
	return s.w.key, watchNeed(s.w.key), true
}

// revoke ends the watches that read what key reads: those of the same identity,
// resource and namespace (any selector, lingering ones too), each subscriber
// getting body. A key that names one object ends only its own selector.
func (h *Hub) revoke(key watchKey, body []byte) {
	named := selectedName(key.sel) != ""
	h.mu.Lock()
	var ws []*watch
	for k, w := range h.watches {
		if k.identity == key.identity && k.gvr == key.gvr && k.ns == key.ns && (!named || k.sel == key.sel) {
			ws = append(ws, w)
		}
	}
	h.mu.Unlock()
	for _, w := range ws {
		w.terminate(body) // takes h.mu itself
	}
}
