package clusters

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"os"
	"time"
)

// Whether a cluster is the one k9w runs in (authz-2 of assessment 1).
//
// Protected namespaces name namespaces of the primary cluster only, so the
// primary cluster registered again under another id would escape them. The
// UID of kube-system tells two clusters apart, but the credential the RBAC
// manifest makes (impersonate, nodes) may not read it, and an unknown UID used
// to mean "not home". Now the TLS identity of the API server decides as well:
// the certificate the remote server presents is compared with the primary's
// CA (the kubeconfig's certificate-authority, or the ServiceAccount's ca.crt in
// a cluster) and with the certificate the primary presents itself. Reading a
// certificate needs no permission at all.
//
//   - Both kube-system UIDs read: they decide (two clusters that share a CA are
//     told apart this way).
//   - Else the remote certificate is signed by the primary's CA, or is the
//     primary's own certificate: home.
//   - Else, when the remote certificate and the primary's identity were both
//     read: not home.
//   - Else: unknown. Add and Update refuse a cluster that answered but cannot
//     be told apart; a cluster saved unreachable (force) is checked by the
//     monitor, and until then the protected namespaces apply to it as on the
//     primary (Registry.MaybeHome).

// HomeVerdict is the answer of the home check.
type HomeVerdict int

// The verdicts.
const (
	HomeUnknown HomeVerdict = iota
	HomeNo
	HomeYes
)

// ErrHomeUnknown is why a cluster that answered is refused when k9w cannot tell
// whether it is the cluster k9w runs in.
var ErrHomeUnknown = errors.New("k9w cannot tell whether this is the cluster it runs in (it reads the API server's certificate, or the namespace kube-system): use https, and try again when the primary cluster answers; a cluster that shares its CA with the primary one needs a credential that may get namespaces/kube-system")

// HomeTLS is the TLS identity of the primary cluster.
type HomeTLS struct {
	// Roots is the CA the primary cluster is verified with (nil: the system
	// roots, which say nothing about one cluster).
	Roots *x509.CertPool
	// Keys are the SHA-256 of the public keys the primary's API server presents.
	Keys [][32]byte
}

func (h *HomeTLS) known() bool { return h != nil && (h.Roots != nil || len(h.Keys) > 0) }

// matches reports whether chain (leaf first) is the primary's API server: its
// leaf key is one the primary presents, or it is signed by the primary's CA.
func (h *HomeTLS) matches(chain []*x509.Certificate) bool {
	if h == nil || len(chain) == 0 {
		return false
	}
	leaf := chain[0]
	k := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	for _, o := range h.Keys {
		if o == k {
			return true
		}
	}
	if h.Roots == nil {
		return false
	}
	inter := x509.NewCertPool()
	for _, c := range chain[1:] {
		inter.AddCert(c)
	}
	// Expiry plays no part: an expired certificate of the same CA is the same
	// cluster.
	at := leaf.NotBefore.Add(leaf.NotAfter.Sub(leaf.NotBefore) / 2)
	_, err := leaf.Verify(x509.VerifyOptions{Roots: h.Roots, Intermediates: inter, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	return err == nil
}

// serverChain reads the certificates the server presents. It sends nothing
// but a TLS ClientHello and trusts nothing it reads. dial nil is a plain dialer.
func serverChain(ctx context.Context, server, sni string, dial func(context.Context, string, string) (net.Conn, error)) []*x509.Certificate {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	if dial == nil {
		d := net.Dialer{Timeout: 5 * time.Second}
		dial = d.DialContext
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := dial(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil
	}
	defer raw.Close()
	if sni == "" {
		sni = u.Hostname()
	}
	if net.ParseIP(sni) != nil {
		sni = ""
	}
	c := tls.Client(raw, &tls.Config{ServerName: sni, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) //nolint:gosec // read only: the certificate is compared, never trusted
	if err := c.HandshakeContext(ctx); err != nil {
		return nil
	}
	return c.ConnectionState().PeerCertificates
}

// primaryTLS returns the TLS identity of the primary cluster, nil when it is not
// known (no primary, or no CA and its server did not answer). Once known it is
// kept.
func (r *Registry) primaryTLS(ctx context.Context) *HomeTLS {
	if p := r.homeTLS.Load(); p != nil {
		return p
	}
	var h *HomeTLS
	if r.opt.HomeTLS != nil {
		h = r.opt.HomeTLS(ctx)
	} else if r.primary != nil && r.primary.factory != nil {
		h = readHomeTLS(ctx, r)
	}
	if h.known() {
		r.homeTLS.Store(h)
		return h
	}
	return nil
}

func readHomeTLS(ctx context.Context, r *Registry) *HomeTLS {
	cfg := r.primary.factory.RESTConfig()
	h := &HomeTLS{}
	pem := cfg.TLSClientConfig.CAData
	if len(pem) == 0 && cfg.TLSClientConfig.CAFile != "" {
		pem, _ = os.ReadFile(cfg.TLSClientConfig.CAFile)
	}
	if len(pem) > 0 {
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM(pem) {
			h.Roots = pool
		}
	}
	// The primary is k9w's own cluster: its address is dialed without the policy
	// that refuses it as a remote one.
	if chain := serverChain(ctx, cfg.Host, cfg.TLSClientConfig.ServerName, nil); len(chain) > 0 {
		h.Keys = append(h.Keys, sha256.Sum256(chain[0].RawSubjectPublicKeyInfo))
	}
	return h
}

// homeVerdict decides whether the cluster a test reached is the primary one.
func (r *Registry) homeVerdict(ctx context.Context, res TestResult) HomeVerdict {
	if res.ClusterUID != "" {
		if home := r.primaryUID(ctx); home != "" {
			if home == res.ClusterUID {
				return HomeYes
			}
			return HomeNo
		}
	}
	if r.primary == nil || (r.primary.factory == nil && r.opt.HomeTLS == nil && r.opt.HomeUID == nil) {
		// The CLI has no primary cluster: nothing to compare with. The server's
		// monitor checks the record when it loads it.
		return HomeNo
	}
	if len(res.ServerCerts) == 0 {
		if r.opt.Test != nil && res.ClusterUID == "" {
			// A test replacement (Options.Test, tests only) that says nothing about
			// the identity stands for another cluster.
			return HomeNo
		}
		return HomeUnknown
	}
	h := r.primaryTLS(ctx)
	switch {
	case h == nil:
		return HomeUnknown
	case h.matches(res.ServerCerts):
		return HomeYes
	}
	return HomeNo
}

// MaybeHome reports whether the stored cluster id may be the one k9w runs in:
// it was found to be, or the check has not told yet. The protected namespaces
// apply there as on the primary cluster. The primary and unknown ids answer
// false (protect treats the primary on its own).
func (r *Registry) MaybeHome(id string) bool {
	if id == "" || id == DefaultID {
		return false
	}
	e := r.lookup(id)
	if e == nil || e.primary {
		return false
	}
	return e.home.Load() || !e.verified.Load()
}

// checkHome tells, once, whether a stored cluster is the one k9w runs in: the
// kube-system UID read with its own credential, else its certificate. Add and
// Update refuse the home cluster; a record that came in another way (a
// restored backup, the store edited by hand, a cluster saved while it was
// down) is caught here, on its first successful check.
func (r *Registry) checkHome(ctx context.Context, e *entry) {
	if e.primary || e.verified.Load() {
		return
	}
	res := TestResult{}
	if c, err := e.factory.Own(); err == nil {
		if o, err := c.GetObject(ctx, kubeSystem, "", "kube-system"); err == nil {
			meta, _ := o["metadata"].(map[string]any)
			res.ClusterUID, _ = meta["uid"].(string)
		}
	}
	creds := e.stored.Creds
	res.ServerCerts = serverChain(ctx, creds.Server, creds.TLSServerName, r.opt.Net.DialContext)
	switch r.homeVerdict(ctx, res) {
	case HomeYes:
		e.verified.Store(true)
		if !e.home.Swap(true) {
			r.opt.Logger.Warn("clusters: a stored cluster is the cluster k9w runs in; it is refused, remove it", "cluster", e.id)
		}
	case HomeNo:
		e.verified.Store(true)
	}
}
