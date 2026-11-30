package volstats

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Node is a node to ask: its name and the address of its kubelet.
type Node struct {
	Name string
	IP   netip.Addr
}

// NodeLister lists the nodes.
type NodeLister func(ctx context.Context) ([]Node, error)

// ListNodes lists the nodes through cs. A node without a usable InternalIP is
// left out. The address is used as it is, so it must be an IP of a kubelet: not
// loopback, link-local, multicast or unspecified.
func ListNodes(cs kubernetes.Interface) NodeLister {
	return func(ctx context.Context) ([]Node, error) {
		var out []Node
		opt := metav1.ListOptions{Limit: 200}
		for {
			l, err := cs.CoreV1().Nodes().List(ctx, opt)
			if err != nil {
				return nil, err
			}
			for i := range l.Items {
				if ip, ok := nodeIP(&l.Items[i]); ok {
					out = append(out, Node{Name: l.Items[i].Name, IP: ip})
				}
			}
			if l.Continue == "" {
				return out, nil
			}
			opt.Continue = l.Continue
		}
	}
}

func nodeIP(n *corev1.Node) (netip.Addr, bool) {
	for _, a := range n.Status.Addresses {
		if a.Type != corev1.NodeInternalIP {
			continue
		}
		ip, err := netip.ParseAddr(a.Address)
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if ip.Zone() != "" || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		return ip, true
	}
	return netip.Addr{}, false
}

// Options configure a Poller.
type Options struct {
	Nodes    NodeLister
	Kubelet  *Kubelet
	Interval time.Duration
	// Parallel bounds the kubelets asked at once (default 8).
	Parallel int
	Logger   *slog.Logger
}

// Poller asks the kubelets for volume statistics while something wants them.
// Acquire starts it, the last release stops it; the results are cached.
type Poller struct {
	opt Options

	mu      sync.Mutex
	refs    int
	gen     int
	cancel  context.CancelFunc
	snap    map[string]Usage // nil: no figures (not polled yet, or every poll failed)
	changed chan struct{}    // closed and replaced when snap changes
	failing string
}

// NewPoller returns a poller; it does nothing until Acquire.
func NewPoller(o Options) *Poller {
	if o.Parallel <= 0 {
		o.Parallel = 8
	}
	if o.Interval <= 0 {
		o.Interval = time.Minute
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Poller{opt: o, changed: make(chan struct{})}
}

// Acquire registers an interest and starts polling if nobody else has. The
// returned function ends the interest; it is safe to call more than once. When
// the last interest ends the poll stops and the cached figures are dropped.
func (p *Poller) Acquire() (release func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refs++
	if p.refs == 1 {
		ctx, cancel := context.WithCancel(context.Background())
		p.cancel = cancel
		p.gen++
		go p.run(ctx, p.gen)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.refs--
			if p.refs == 0 {
				p.cancel()
				p.cancel = nil
				p.gen++
				p.snap = nil
				p.failing = ""
				p.notifyLocked()
			}
		})
	}
}

// Snapshot returns the cached figures by "namespace/claim" (nil when there are
// none: not polled yet, or the kubelets cannot be read) and a channel that is
// closed when they change. The map must not be modified.
func (p *Poller) Snapshot() (map[string]Usage, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snap, p.changed
}

// Running reports whether a poll is active.
func (p *Poller) Running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refs > 0
}

func (p *Poller) notifyLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *Poller) run(ctx context.Context, gen int) {
	for {
		snap, err := p.cycle(ctx)
		if ctx.Err() != nil {
			return
		}
		p.publish(gen, snap, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(p.opt.Interval):
		}
	}
}

func (p *Poller) publish(gen int, snap map[string]Usage, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gen != gen {
		return
	}
	log := p.opt.Logger
	switch {
	case err != nil && p.failing != err.Error():
		p.failing = err.Error()
		log.Info("volume stats unavailable, USED shows n/a for the volumes it cannot read", "err", err)
	case err == nil && p.failing != "":
		p.failing = ""
		log.Info("volume stats available again")
	}
	p.snap = snap
	p.notifyLocked()
}

// cycle asks every node once. It fails when no node answered; with some
// answers the volumes of the others are missing (n/a).
func (p *Poller) cycle(ctx context.Context) (map[string]Usage, error) {
	nodes, err := p.opt.Nodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	if len(nodes) == 0 {
		return map[string]Usage{}, nil
	}
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		out     = map[string]Usage{}
		failed  int
		lastErr error
		sem     = make(chan struct{}, p.opt.Parallel)
	)
	for _, n := range nodes {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			m, err := p.opt.Kubelet.Summary(ctx, n.IP)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				lastErr = fmt.Errorf("node %s: %w", n.Name, err)
				return
			}
			for k, u := range m {
				if cur, ok := out[k]; !ok || u.Used > cur.Used {
					out[k] = u
				}
			}
		}()
	}
	wg.Wait()
	if failed == len(nodes) {
		return nil, fmt.Errorf("no kubelet answered (%d nodes): %w", failed, lastErr)
	}
	if failed > 0 {
		// Some nodes only: keep what answered. The message is the same each cycle
		// while the same node fails, so it is logged once.
		return out, fmt.Errorf("%d of %d kubelets did not answer, last: %v", failed, len(nodes), lastErr)
	}
	return out, nil
}
