package auth

import (
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// proxyWatch notices requests that carry forwarding headers (X-Forwarded-For,
// Forwarded, X-Real-IP) from a peer that is not a trusted proxy: k9w most
// likely runs behind an ingress without --trusted-proxies, so every client
// shares the ingress's address (auth-3 of assessment 1). It is logged, shown
// to administrators in the cluster diagnostic and the Users view, and the
// limit per address is relaxed for such a peer (RateLimits.relaxed); the
// limits per name and per known device still apply. A client can send the
// headers itself, so the relaxation only ever gives it the relaxed bucket.
type proxyWatch struct {
	mu     sync.Mutex
	peer   netip.Addr
	first  time.Time
	last   time.Time
	count  int64
	logged time.Time
}

// UntrustedProxy describes the latest peer that sent forwarding headers
// without being a trusted proxy.
type UntrustedProxy struct {
	Peer  string    `json:"peer"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	Count int64     `json:"count"`
}

// untrustedProxyMemory is how long a detection is shown after the last such
// request.
const untrustedProxyMemory = 24 * time.Hour

var forwardHeaders = []string{"X-Forwarded-For", "Forwarded", "X-Real-Ip"}

// forwardedUntrusted reports whether r carries forwarding headers from a peer
// that is not a trusted proxy, and notes it.
func (s *Service) forwardedUntrusted(r *http.Request) bool {
	peer, ok := parseHop(r.RemoteAddr)
	if !ok || trusted(peer, s.proxies) {
		return false
	}
	found := false
	for _, h := range forwardHeaders {
		if len(r.Header.Values(h)) > 0 {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	w, now := &s.proxyWatch, s.now()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.peer != peer || now.Sub(w.last) > untrustedProxyMemory {
		w.first, w.count = now, 0
	}
	w.peer, w.last = peer, now
	w.count++
	if w.logged.IsZero() || now.Sub(w.logged) >= time.Hour {
		w.logged = now
		s.log.Warn("auth: requests carry X-Forwarded-For or Forwarded from an address that is not in --trusted-proxies: "+
			"k9w seems to run behind a proxy that is not trusted, so every client shares its address. "+
			"Set --trusted-proxies (chart: trustedProxies) to the proxy's addresses. Until then the sign-in limit per address is relaxed for it.",
			"peer", peer.String())
	}
	return true
}

// UntrustedProxyWarning returns the detection, or nil when there was none in
// the last day.
func (s *Service) UntrustedProxyWarning() *UntrustedProxy {
	w := &s.proxyWatch
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.count == 0 || s.now().Sub(w.last) > untrustedProxyMemory {
		return nil
	}
	return &UntrustedProxy{Peer: w.peer.String(), First: w.first, Last: w.last, Count: w.count}
}
