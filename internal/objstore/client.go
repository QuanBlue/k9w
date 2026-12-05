package objstore

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the ETag of a plain PUT is its MD5
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config is where the objects are.
type Config struct {
	// Endpoint is the storage's base URL: https://s3.eu-west-1.amazonaws.com,
	// https://<account>.r2.cloudflarestorage.com, https://storage.googleapis.com,
	// http://minio.minio:9000 (http only with AllowHTTP).
	Endpoint string
	Bucket   string
	// Region signs the requests (default us-east-1; "auto" for R2).
	Region string
	// PathStyle puts the bucket in the path (https://host/bucket/key), as
	// MinIO and Ceph usually want, instead of the host name
	// (https://bucket.host/key).
	PathStyle bool
	// CAFile holds PEM certificates that sign the storage's certificate,
	// instead of the system roots.
	CAFile string
	// STSCAFile holds PEM certificates added to the system roots for the STS
	// exchange of a web identity. The storage's CAFile is never used for it.
	STSCAFile string
	// AllowHTTP accepts an http endpoint. The requests are signed, not
	// encrypted (the backups themselves are encrypted to the recipients):
	// for a storage on the cluster's own network only.
	AllowHTTP bool
	Creds     Provider
	UserAgent string
	// Dial and Proxy, when set, replace the transport's dialer and proxy
	// function: the address policy (internal/netguard) of an endpoint typed
	// in the admin console. Ignored with HTTP.
	Dial  func(ctx context.Context, network, addr string) (net.Conn, error)
	Proxy func(*http.Request) (*url.URL, error)
	// HTTP replaces the client (tests).
	HTTP *http.Client
	Now  func() time.Time
	// Log gets one warning per request sent again after a transient failure
	// (default slog.Default()). It never holds a credential or a signature.
	Log *slog.Logger
}

// Client talks to one bucket.
type Client struct {
	cfg  Config
	base *url.URL
	hc   *http.Client
	sig  signer
	now  func() time.Time
	log  *slog.Logger
}

var bucketRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// ValidBucket reports whether b is a bucket name every S3-compatible storage
// accepts.
func ValidBucket(b string) bool {
	return bucketRE.MatchString(b) && !strings.Contains(b, "..") && net.ParseIP(b) == nil
}

// ValidKey reports whether k is an object key this client sends: at most 1024
// bytes of letters, digits and -_.!*'()/, no empty, "." or ".." segment and no
// leading slash. Backups are named by k9w; anything else is refused rather
// than escaped.
func ValidKey(k string) bool {
	if k == "" || len(k) > 1024 || strings.HasPrefix(k, "/") {
		return false
	}
	for i := range len(k) {
		c := k[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-_.!*'()/", c) >= 0) {
			return false
		}
	}
	for _, seg := range strings.Split(k, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return !strings.Contains(strings.TrimSuffix(k, "/"), "//")
}

// New checks cfg and returns a client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("objstore: the endpoint must be a URL like https://s3.eu-west-1.amazonaws.com")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !cfg.AllowHTTP {
			return nil, errors.New("objstore: an http endpoint needs AllowHTTP (requests are signed, not encrypted); use https")
		}
	default:
		return nil, errors.New("objstore: the endpoint must be https (or http with AllowHTTP)")
	}
	if !ValidBucket(cfg.Bucket) {
		return nil, fmt.Errorf("objstore: %q is not a valid bucket name (3 to 63 of a-z, 0-9, '.' and '-')", clean(cfg.Bucket, 70))
	}
	if !cfg.PathStyle && strings.Contains(cfg.Bucket, ".") && u.Scheme == "https" {
		return nil, errors.New("objstore: a bucket name with dots does not match the storage's TLS certificate in a host name; use path-style requests")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if !ValidRegion(cfg.Region) {
		return nil, errors.New("objstore: " + errRegion.Error())
	}
	if cfg.Creds == nil {
		return nil, errors.New("objstore: no credentials")
	}
	hc := cfg.HTTP
	if hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		if cfg.Dial != nil {
			tr.DialContext = cfg.Dial
		}
		if cfg.Proxy != nil {
			tr.Proxy = cfg.Proxy
		}
		if cfg.CAFile != "" {
			pem, err := os.ReadFile(cfg.CAFile)
			if err != nil {
				return nil, fmt.Errorf("objstore: CA file: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("objstore: CA file %s holds no PEM certificate", cfg.CAFile)
			}
			tr.TLSClientConfig.RootCAs = pool
		}
		hc = &http.Client{
			Transport: tr,
			Timeout:   5 * time.Minute,
			// A redirect (a bucket in another region) would carry the
			// signature of another URL; report it instead.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	// STS has its own transport: the system roots, and STSCAFile if set, never
	// the storage's CA (it vouches for the storage, not for the endpoint that
	// receives the token); its own timeout and no redirects.
	if w, ok := cfg.Creds.(*WebIdentity); ok && w.HTTP == nil {
		tr, err := STSTransport(cfg.STSCAFile)
		if err != nil {
			return nil, err
		}
		w.HTTP = STSClient(tr)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return &Client{cfg: cfg, base: u, hc: hc, sig: signer{region: cfg.Region, service: "s3"}, now: now, log: log}, nil
}

// Bucket is the bucket of c.
func (c *Client) Bucket() string { return c.cfg.Bucket }

// Endpoint is the endpoint URL of c (scheme, host and path; never a secret).
func (c *Client) Endpoint() string { return c.base.String() }

// CredentialsKind names where the credentials come from.
func (c *Client) CredentialsKind() string { return c.cfg.Creds.Kind() }

// objectURL returns the URL of key ("" for the bucket).
func (c *Client) objectURL(key string, q url.Values) *url.URL {
	u := *c.base
	p := u.Path
	if c.cfg.PathStyle {
		p += "/" + c.cfg.Bucket
	} else {
		u.Host = c.cfg.Bucket + "." + u.Host
	}
	p += "/" + key
	u.Path = p
	u.RawPath = uriEncode(p, false)
	if q != nil {
		u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	}
	return &u
}

// Error is an answer of the storage other than success.
type Error struct {
	Op, Key string
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	where := e.Op
	if e.Key != "" {
		where += " " + e.Key
	}
	s := fmt.Sprintf("object storage: %s: HTTP %d", where, e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// IsNotFound reports a missing object (or bucket).
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// IsExists reports a PUT refused because the object exists (If-None-Match).
func IsExists(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusPreconditionFailed
}

func (c *Client) do(ctx context.Context, op, method, key string, q url.Values, body []byte, hdr http.Header) (*http.Response, error) {
	resp, _, err := c.doRetry(ctx, op, method, key, q, body, hdr)
	return resp, err
}

// doRetry sends the request, and sends it again (up to len(retryDelays)
// times, after a short wait) when it failed in a way that may pass: a
// connection reset or cut short, a timeout, HTTP 429 or 5xx. Never after a
// refusal (4xx) nor when ctx ends. body is a byte slice: each attempt sends
// all of it, with its signature, or nothing. retried reports that an earlier
// attempt failed, so its request may have reached the storage.
func (c *Client) doRetry(ctx context.Context, op, method, key string, q url.Values, body []byte, hdr http.Header) (resp *http.Response, retried bool, err error) {
	if key != "" && !ValidKey(key) {
		return nil, false, fmt.Errorf("object storage: %s: %q is not a valid object key", op, clean(key, 100))
	}
	for attempt := 0; ; attempt++ {
		var again bool
		resp, again, err = c.once(ctx, op, method, key, q, body, hdr)
		if err == nil || !again || attempt >= len(retryDelays) {
			return resp, retried, err
		}
		wait := jitter(retryDelays[attempt])
		c.log.Warn("object storage: retrying", "op", op, "key", key, "attempt", attempt+2, "of", len(retryDelays)+1, "wait", wait.String(), "err", err.Error())
		retried = true
		if !sleepCtx(ctx, wait) {
			return nil, retried, err
		}
	}
}

// once is one attempt of do; again reports a failure worth another attempt.
func (c *Client) once(ctx context.Context, op, method, key string, q url.Values, body []byte, hdr http.Header) (*http.Response, bool, error) {
	creds, err := c.cfg.Creds.Retrieve(ctx)
	if err != nil {
		return nil, false, err
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.objectURL(key, q).String(), rd)
	if err != nil {
		return nil, false, fmt.Errorf("object storage: %s: %w", op, err)
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	hash := EmptySHA256
	if body != nil {
		hash = sha256Hex(body)
	}
	c.sig.sign(req, creds, hash, c.now())
	if c.cfg.UserAgent != "" {
		req.Header.Set("User-Agent", c.cfg.UserAgent)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, retryableErr(ctx, err), fmt.Errorf("object storage: %s: %w", op, scrubURLError(err))
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, retryableStatus(resp.StatusCode) && ctx.Err() == nil, readError(op, key, resp)
	}
	return resp, false, nil
}

func readError(op, key string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	e := &Error{Op: op, Key: key, Status: resp.StatusCode}
	var x struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(b, &x) == nil {
		e.Code, e.Message = clean(x.Code, 64), clean(x.Message, 300)
	}
	if e.Code == "" && resp.StatusCode/100 == 3 {
		e.Message = "redirected (is the region or the endpoint of the bucket right?)"
	}
	return e
}

// PutOptions are the choices of a PUT.
type PutOptions struct {
	// Meta is user metadata (x-amz-meta-<name>), names in lower case.
	Meta map[string]string
	// IfNoneMatch refuses to replace an existing object (412, IsExists).
	// A storage that does not implement it (501) is asked again without it.
	IfNoneMatch bool
	ContentType string
}

// MaxPut is the largest object Put sends. One PUT takes up to 5 GiB; a
// backup is at most a few tens of MiB (the Secrets of an installation), held
// in memory once anyway, so there is no multipart upload.
const MaxPut = 512 << 20

// Put stores body as key, signed with its SHA-256 (no unsigned payload:
// every S3-compatible storage verifies it).
func (c *Client) Put(ctx context.Context, key string, body []byte, o PutOptions) error {
	if len(body) > MaxPut {
		return fmt.Errorf("object storage: put %s: %d bytes is more than %d", key, len(body), MaxPut)
	}
	h := http.Header{}
	ct := o.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	for k, v := range o.Meta {
		h.Set("X-Amz-Meta-"+k, v)
	}
	if o.IfNoneMatch {
		h.Set("If-None-Match", "*")
	}
	resp, retried, err := c.doRetry(ctx, "put", http.MethodPut, key, nil, body, h)
	var e *Error
	if o.IfNoneMatch && errors.As(err, &e) && e.Status == http.StatusNotImplemented {
		h.Del("If-None-Match")
		var r2 bool
		resp, r2, err = c.doRetry(ctx, "put", http.MethodPut, key, nil, body, h)
		retried = retried || r2
	}
	// An attempt that failed may still have stored the object (the answer
	// was lost): the next one then meets it. It is this body when the
	// storage's ETag is its MD5 (a plain PUT); otherwise the refusal stands.
	if o.IfNoneMatch && retried && IsExists(err) && c.holds(ctx, key, body) {
		return nil
	}
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.Body.Close()
}

// holds reports that key is body, as far as the storage's ETag (the MD5 of
// a plain PUT) and size tell.
func (c *Client) holds(ctx context.Context, key string, body []byte) bool {
	resp, err := c.do(ctx, "head", http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return false
	}
	resp.Body.Close()
	sum := md5.Sum(body) //nolint:gosec // the ETag of a plain PUT, not a security check
	return resp.ContentLength == int64(len(body)) && strings.Trim(resp.Header.Get("ETag"), `"`) == hex.EncodeToString(sum[:])
}

// Get opens key. The caller closes the body and bounds what it reads.
func (c *Client) Get(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	resp, err := c.do(ctx, "get", http.MethodGet, key, nil, nil, nil)
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}

// Object is one listed object.
type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"lastModified"`
	// Meta is the user metadata, when Head read it.
	Meta map[string]string `json:"meta,omitempty"`
}

// Head reads the size, time and user metadata of key.
func (c *Client) Head(ctx context.Context, key string) (Object, error) {
	resp, err := c.do(ctx, "head", http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return Object{}, err
	}
	defer resp.Body.Close()
	o := Object{Key: key, Size: resp.ContentLength, Meta: map[string]string{}}
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		o.LastModified = t.UTC()
	}
	for k, vs := range resp.Header {
		if lk := strings.ToLower(k); strings.HasPrefix(lk, "x-amz-meta-") && len(vs) > 0 {
			o.Meta[strings.TrimPrefix(lk, "x-amz-meta-")] = clean(vs[0], 200)
		}
	}
	return o, nil
}

// Delete removes key (a missing key is not an error, as in S3).
func (c *Client) Delete(ctx context.Context, key string) error {
	resp, err := c.do(ctx, "delete", http.MethodDelete, key, nil, nil, nil)
	if err != nil {
		if IsNotFound(err) {
			var e *Error
			if errors.As(err, &e) && e.Code == "NoSuchBucket" {
				return err
			}
			return nil
		}
		return err
	}
	return resp.Body.Close()
}

// A listing is bounded, so an endpoint (hostile, or a man in the middle of
// an http one) cannot fill the memory: listPage keys a page, maxListPages
// pages, MaxListObjects objects in all.
const (
	listPage       = 1000
	maxListPages   = 50
	MaxListObjects = listPage * maxListPages
)

// listResult is ListObjectsV2's answer.
type listResult struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool     `xml:"IsTruncated"`
	NextContinuationToken string   `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		Size         int64  `xml:"Size"`
	} `xml:"Contents"`
}

// parseList reads one page. It returns the objects whose key this client can
// use (ValidKey: at most 1024 bytes of the characters k9w writes); the others
// are left out, since a request for them is refused anyway and an object
// someone else put there must not break the listing. seen is how many entries
// the page held, those left out included: the bounds of List count them.
func parseList(b []byte) (objs []Object, next string, seen int, err error) {
	var r listResult
	if err := xml.Unmarshal(b, &r); err != nil {
		return nil, "", 0, fmt.Errorf("object storage: list: unreadable answer: %w", err)
	}
	out := make([]Object, 0, len(r.Contents))
	for _, c := range r.Contents {
		if !ValidKey(c.Key) {
			continue
		}
		o := Object{Key: c.Key, Size: c.Size}
		if t, err := time.Parse(time.RFC3339Nano, c.LastModified); err == nil {
			o.LastModified = t.UTC()
		}
		out = append(out, o)
	}
	if r.IsTruncated {
		if r.NextContinuationToken == "" {
			return nil, "", 0, errors.New("object storage: list: truncated answer without a continuation token")
		}
		next = r.NextContinuationToken
	}
	return out, next, len(r.Contents), nil
}

// List returns every object whose key starts with prefix (ListObjectsV2).
func (c *Client) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	token := ""
	total := 0
	for page := 0; ; page++ {
		if page == maxListPages {
			return nil, fmt.Errorf("object storage: list %s: more than %d pages", prefix, maxListPages)
		}
		q := url.Values{"list-type": {"2"}, "max-keys": {strconv.Itoa(listPage)}}
		if prefix != "" {
			q.Set("prefix", prefix)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		resp, err := c.do(ctx, "list", http.MethodGet, "", q, nil, nil)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("object storage: list: %w", err)
		}
		objs, next, seen, err := parseList(b)
		if err != nil {
			return nil, err
		}
		if seen > listPage {
			return nil, fmt.Errorf("object storage: list %s: a page of %d objects, more than the %d asked for", prefix, seen, listPage)
		}
		if total += seen; total > MaxListObjects {
			return nil, fmt.Errorf("object storage: list %s: more than %d objects", prefix, MaxListObjects)
		}
		out = append(out, objs...)
		if next == "" {
			return out, nil
		}
		token = next
	}
}

// ParseURL splits s3://bucket/key into the bucket and the key ("" for the
// bucket alone or a key ending in '/', a prefix).
func ParseURL(s string) (bucket, key string, err error) {
	rest, ok := strings.CutPrefix(s, "s3://")
	if !ok {
		return "", "", errors.New("objstore: need s3://bucket/key")
	}
	bucket, key, _ = strings.Cut(rest, "/")
	if !ValidBucket(bucket) {
		return "", "", fmt.Errorf("objstore: %q is not a valid bucket name", clean(bucket, 70))
	}
	if key != "" && !ValidKey(key) {
		return "", "", fmt.Errorf("objstore: %q is not a valid object key (letters, digits, -_.!*'()/)", clean(key, 100))
	}
	return bucket, key, nil
}

// FormatSize is a size for people.
func FormatSize(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	}
	return strconv.FormatInt(n, 10) + " B"
}
