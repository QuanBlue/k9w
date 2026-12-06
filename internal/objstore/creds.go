package objstore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// systemCertPool is x509.SystemCertPool; tests replace it to make it fail.
var systemCertPool = x509.SystemCertPool

// Credentials sign a request. They never appear in a log line or an error.
type Credentials struct {
	AccessKeyID, SecretAccessKey, SessionToken string
	// Expires is when temporary credentials end (zero: they do not).
	Expires time.Time
}

// String hides the secrets, should the value ever be printed.
func (c Credentials) String() string { return "objstore.Credentials{redacted}" }

// GoString hides the secrets from %#v.
func (c Credentials) GoString() string { return c.String() }

// Provider hands out credentials, again before each request (a rotated
// Secret, a renewed web identity token).
type Provider interface {
	Retrieve(ctx context.Context) (Credentials, error)
	// Kind names the source for messages: "files", "environment",
	// "web identity".
	Kind() string
}

// Files reads the access key from files in a directory (a mounted Secret):
// access-key-id, secret-access-key and, if present, session-token. They are
// read on every request, so a rotated Secret is used at once.
type Files struct{ Dir string }

// Credential file names in Files.Dir.
const (
	FileAccessKeyID     = "access-key-id"
	FileSecretAccessKey = "secret-access-key"
	FileSessionToken    = "session-token"
)

// Kind implements Provider.
func (Files) Kind() string { return "files" }

// Retrieve implements Provider.
func (f Files) Retrieve(context.Context) (Credentials, error) {
	read := func(name string, required bool) (string, error) {
		b, err := os.ReadFile(filepath.Join(f.Dir, name))
		if errors.Is(err, os.ErrNotExist) && !required {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("objstore: credentials: cannot read %s in %s", name, f.Dir)
		}
		v := strings.TrimSpace(string(b))
		if v == "" && required {
			return "", fmt.Errorf("objstore: credentials: %s in %s is empty", name, f.Dir)
		}
		return v, nil
	}
	var c Credentials
	var err error
	if c.AccessKeyID, err = read(FileAccessKeyID, true); err != nil {
		return c, err
	}
	if c.SecretAccessKey, err = read(FileSecretAccessKey, true); err != nil {
		return Credentials{}, err
	}
	if c.SessionToken, err = read(FileSessionToken, false); err != nil {
		return Credentials{}, err
	}
	return c, nil
}

// Static hands out one access key: the one an administrator stored in the
// admin console (local mode). Err, when set, is returned instead (the stored
// key cannot be opened), so a run fails with a reason rather than unsigned.
type Static struct {
	Creds Credentials
	Err   error
}

// Kind implements Provider.
func (Static) Kind() string { return "admin console" }

// Retrieve implements Provider.
func (s Static) Retrieve(context.Context) (Credentials, error) {
	if s.Err != nil {
		return Credentials{}, s.Err
	}
	return s.Creds, nil
}

// String hides the secret.
func (s Static) String() string { return "objstore.Static{redacted}" }

// GoString hides the secret from %#v.
func (s Static) GoString() string { return s.String() }

// Env reads AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN
// (the CLI, outside a pod).
type Env struct{ Getenv func(string) string }

// Kind implements Provider.
func (Env) Kind() string { return "environment" }

// Retrieve implements Provider.
func (e Env) Retrieve(context.Context) (Credentials, error) {
	c := Credentials{AccessKeyID: e.Getenv("AWS_ACCESS_KEY_ID"), SecretAccessKey: e.Getenv("AWS_SECRET_ACCESS_KEY"), SessionToken: e.Getenv("AWS_SESSION_TOKEN")}
	if c.AccessKeyID == "" || c.SecretAccessKey == "" {
		return Credentials{}, errors.New("objstore: AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are not set")
	}
	return c, nil
}

// WebIdentity trades a projected ServiceAccount token for temporary
// credentials of a role (STS AssumeRoleWithWebIdentity): IRSA on EKS, or any
// cluster whose ServiceAccount issuer the account trusts. The token file is
// read for every exchange (the kubelet renews it); the credentials are kept
// until 5 minutes before they expire.
type WebIdentity struct {
	RoleARN   string
	TokenFile string
	// STSEndpoint is the STS URL (default https://sts.<Region>.amazonaws.com,
	// with .cn appended for the China regions):
	// https, because the token and the credentials go through it.
	STSEndpoint string
	Region      string
	// AllowLoopbackHTTP also accepts an http STS endpoint on a loopback
	// address (tests).
	AllowLoopbackHTTP bool
	// SessionName names the session in CloudTrail (default "k9w-backup").
	SessionName string
	// APIAudiences are the audiences of the cluster's API server, beyond the
	// known ones (CheckTokenAudience); APITokenFile is the pod's own token
	// ("": APITokenFile).
	APIAudiences []string
	APITokenFile string
	HTTP         *http.Client
	Now          func() time.Time

	mu    sync.Mutex
	cache Credentials
}

// Kind implements Provider.
func (*WebIdentity) Kind() string { return "web identity" }

// stsDuration is how long the credentials asked for last.
const stsDuration = time.Hour

// Retrieve implements Provider.
func (w *WebIdentity) Retrieve(ctx context.Context) (Credentials, error) {
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	// The lock covers the cache only, never the exchange: a slow STS does not
	// hold up a caller that finds fresh credentials. Two callers may both
	// refresh; the later answer wins, both are valid.
	w.mu.Lock()
	cached := w.cache
	w.mu.Unlock()
	if cached.AccessKeyID != "" && now().Add(5*time.Minute).Before(cached.Expires) {
		return cached, nil
	}
	// Checked before the token is read: it only goes to an https endpoint.
	ep := w.STSEndpoint
	if ep == "" {
		region := w.Region
		if region == "" {
			region = "us-east-1"
		}
		if !ValidRegion(region) {
			return Credentials{}, errors.New("objstore: web identity: " + errRegion.Error())
		}
		ep = defaultSTSEndpoint(region)
	}
	if err := CheckSTSEndpoint(ep, w.AllowLoopbackHTTP); err != nil {
		return Credentials{}, err
	}
	tok, err := os.ReadFile(w.TokenFile)
	if err != nil {
		return Credentials{}, fmt.Errorf("objstore: web identity: cannot read the token file %s", w.TokenFile)
	}
	if err := CheckTokenAudience(tok, readAPIToken(w.APITokenFile), w.APIAudiences); err != nil {
		return Credentials{}, err
	}
	name := w.SessionName
	if name == "" {
		name = "k9w-backup"
	}
	form := url.Values{
		"Action":           {"AssumeRoleWithWebIdentity"},
		"Version":          {"2011-06-15"},
		"RoleArn":          {w.RoleARN},
		"RoleSessionName":  {name},
		"WebIdentityToken": {strings.TrimSpace(string(tok))},
		"DurationSeconds":  {fmt.Sprint(int(stsDuration / time.Second))},
	}
	// The token goes in the body, never in a URL that a proxy might log.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, strings.NewReader(form.Encode()))
	if err != nil {
		return Credentials{}, fmt.Errorf("objstore: web identity: STS endpoint: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := w.HTTP
	if hc == nil {
		hc = STSClient(nil)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Credentials{}, fmt.Errorf("objstore: web identity: STS: %w", scrubURLError(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		code, msg := stsError(body)
		return Credentials{}, fmt.Errorf("objstore: web identity: STS answered %d %s: %s", resp.StatusCode, code, msg)
	}
	var out struct {
		Result struct {
			Credentials struct {
				AccessKeyID     string    `xml:"AccessKeyId"`
				SecretAccessKey string    `xml:"SecretAccessKey"`
				SessionToken    string    `xml:"SessionToken"`
				Expiration      time.Time `xml:"Expiration"`
			} `xml:"Credentials"`
		} `xml:"AssumeRoleWithWebIdentityResult"`
	}
	if err := xml.Unmarshal(body, &out); err != nil || out.Result.Credentials.AccessKeyID == "" || out.Result.Credentials.SecretAccessKey == "" {
		return Credentials{}, errors.New("objstore: web identity: STS answer without credentials")
	}
	c := out.Result.Credentials
	fresh := Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken, Expires: c.Expiration}
	if fresh.Expires.IsZero() {
		fresh.Expires = now().Add(stsDuration)
	}
	w.mu.Lock()
	w.cache = fresh
	w.mu.Unlock()
	return fresh, nil
}

func stsError(body []byte) (string, string) {
	var e struct {
		Error struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Error"`
	}
	if xml.Unmarshal(body, &e) != nil {
		return "", "unreadable answer"
	}
	return clean(e.Error.Code, 64), clean(e.Error.Message, 300)
}

// scrubURLError drops the query of a *url.Error's URL (it never holds a
// secret here, but a proxy error may echo more than needed).
func scrubURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.RawQuery = ""
			return &url.Error{Op: ue.Op, URL: u.String(), Err: ue.Err}
		}
	}
	return err
}

// clean keeps at most n bytes of s and escapes control characters: storage
// error messages reach logs, the audit detail and terminals.
func clean(s string, n int) string {
	if len(s) > n {
		s = s[:n] + "..."
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			fmt.Fprintf(&b, "\\u%04x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var regionRE = regexp.MustCompile(`^[a-z0-9-]+$`)

var errRegion = errors.New("the region is letters, digits and '-' only (like eu-west-1, or auto)")

// ValidRegion reports whether r can be part of a host name and of a request
// signature: letters, digits and '-', at most 64 characters. The region is
// put in the STS host and in the default S3 endpoint, so it is checked.
func ValidRegion(r string) bool { return len(r) <= 64 && regionRE.MatchString(r) }

// CheckSTSEndpoint refuses an STS endpoint that is not an https URL: the web
// identity token and the credentials go through it. An http one is accepted
// only on a loopback address, and only when loopbackHTTP is set (tests). The
// error never quotes the URL (it may hold a password).
func CheckSTSEndpoint(ep string, loopbackHTTP bool) error {
	u, err := url.Parse(ep)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("objstore: web identity: the STS endpoint must be an https URL like https://sts.eu-west-1.amazonaws.com")
	}
	switch {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && loopbackHTTP && isLoopbackHost(u.Hostname()):
		return nil
	}
	return errors.New("objstore: web identity: the STS endpoint must be https (the token and the credentials go through it)")
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// stsTimeout bounds one exchange with STS.
const stsTimeout = 30 * time.Second

// STSClient is the HTTP client of a WebIdentity: the transport given or a
// default one (the system roots), a timeout, and no redirects: a redirect of
// the POST would replay the token elsewhere.
func STSClient(tr http.RoundTripper) *http.Client {
	if tr == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		tr = t
	}
	return &http.Client{
		Transport:     tr,
		Timeout:       stsTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// STSTransport is the transport of the STS exchange: the system roots, plus
// the certificates of caFile when it is set (an STS endpoint with a private CA).
// It never uses the storage's CA file: that CA vouches for the storage, not
// for the endpoint that receives the token.
func STSTransport(caFile string) (*http.Transport, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return t, nil
	}
	pool, err := systemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("objstore: STS CA file: %w", err)
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("objstore: STS CA file %s holds no PEM certificate", caFile)
	}
	t.TLSClientConfig.RootCAs = pool
	return t, nil
}

// defaultSTSEndpoint is the regional STS of AWS. The China partition (cn-*) has
// its own domain.
func defaultSTSEndpoint(region string) string {
	ep := "https://sts." + region + ".amazonaws.com"
	if strings.HasPrefix(region, "cn-") {
		ep += ".cn"
	}
	return ep
}
