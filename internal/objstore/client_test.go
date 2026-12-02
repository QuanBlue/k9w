package objstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const listPage1 = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>b</Name><Prefix>k9w/</Prefix><KeyCount>2</KeyCount><MaxKeys>2</MaxKeys>
  <IsTruncated>true</IsTruncated>
  <NextContinuationToken>1ueGcxLPRx1Tr/XYExHnhbYLgveDs2J/wm36Hy4vbOwM=</NextContinuationToken>
  <Contents><Key>k9w/k9w-backup-20261201-020000.k9wb</Key><LastModified>2026-12-01T02:00:03.000Z</LastModified><ETag>"x"</ETag><Size>4096</Size><StorageClass>STANDARD</StorageClass></Contents>
  <Contents><Key>k9w/k9w-backup-20261202-020000.k9wb</Key><LastModified>2026-12-02T02:00:02.512Z</LastModified><ETag>"y"</ETag><Size>5120</Size><StorageClass>STANDARD</StorageClass></Contents>
</ListBucketResult>`

const listPage2 = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <IsTruncated>false</IsTruncated>
  <Contents><Key>k9w/safety/k9w-safety-20261202-101010.k9wb</Key><LastModified>2026-12-02T10:10:10Z</LastModified><Size>7</Size></Contents>
</ListBucketResult>`

func TestParseList(t *testing.T) {
	objs, next, _, err := parseList([]byte(listPage1))
	if err != nil || next != "1ueGcxLPRx1Tr/XYExHnhbYLgveDs2J/wm36Hy4vbOwM=" || len(objs) != 2 {
		t.Fatalf("%v %q %d", err, next, len(objs))
	}
	if objs[1].Key != "k9w/k9w-backup-20261202-020000.k9wb" || objs[1].Size != 5120 || !objs[1].LastModified.Equal(time.Date(2026, 12, 2, 2, 0, 2, 512e6, time.UTC)) {
		t.Errorf("%+v", objs[1])
	}
	objs, next, _, err = parseList([]byte(listPage2))
	if err != nil || next != "" || len(objs) != 1 || objs[0].LastModified.IsZero() {
		t.Fatalf("%v %q %+v", err, next, objs)
	}
	if _, _, _, err := parseList([]byte(`<ListBucketResult><IsTruncated>true</IsTruncated></ListBucketResult>`)); err == nil {
		t.Error("truncated without a token")
	}
	if _, _, _, err := parseList([]byte(`<Error><Code>X</Code></Error>`)); err == nil {
		t.Error("another document")
	}
	if objs, _, _, err := parseList([]byte(`<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)); err != nil || len(objs) != 0 {
		t.Errorf("empty: %v", err)
	}
}

func TestValidKeyAndBucket(t *testing.T) {
	for _, k := range []string{"a", "k9w/k9w-backup-20261202-020000.k9wb", "k9w/safety/x.k9wb", "p/"} {
		if !ValidKey(k) {
			t.Errorf("%q refused", k)
		}
	}
	for _, k := range []string{"", "/a", "a/../b", "a/./b", "..", "a//b", "a b", "a?b", "a#b", "a%2fb", "a\nb", strings.Repeat("a", 1025)} {
		if ValidKey(k) {
			t.Errorf("%q accepted", k)
		}
	}
	for _, b := range []string{"k9w-backups", "my.bucket.example", "abc"} {
		if !ValidBucket(b) {
			t.Errorf("%q refused", b)
		}
	}
	for _, b := range []string{"ab", "-ab", "Upper", "a..b", "192.168.1.1", "a_b", strings.Repeat("a", 64)} {
		if ValidBucket(b) {
			t.Errorf("%q accepted", b)
		}
	}
	if b, k, err := ParseURL("s3://bkt/k9w/x.k9wb"); err != nil || b != "bkt" || k != "k9w/x.k9wb" {
		t.Errorf("%q %q %v", b, k, err)
	}
	for _, s := range []string{"bkt/x", "s3://", "s3://b/../x", "https://bkt/x"} {
		if _, _, err := ParseURL(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

// fakeS3 is enough of S3 for the client: objects in memory, path-style or
// virtual-hosted, ListObjectsV2 in pages of two, and every request checked for
// a signature header.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte
	meta     map[string]http.Header
	pathMode bool
	noINM    bool // answers 501 to If-None-Match, as some storages do
	requests []*http.Request
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r)
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKID/") || r.Header.Get("X-Amz-Content-Sha256") == "" {
		w.WriteHeader(403)
		fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>no signature</Message></Error>`)
		return
	}
	var bucket, key string
	if f.pathMode {
		bucket, key, _ = strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	} else {
		bucket, _, _ = strings.Cut(r.Host, ".")
		key = strings.TrimPrefix(r.URL.Path, "/")
	}
	if bucket != "bkt" {
		w.WriteHeader(404)
		fmt.Fprint(w, `<Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message></Error>`)
		return
	}
	switch {
	case r.Method == "PUT":
		if r.Header.Get("If-None-Match") != "" && f.noINM {
			w.WriteHeader(501)
			fmt.Fprint(w, `<Error><Code>NotImplemented</Code></Error>`)
			return
		}
		if _, ok := f.objects[key]; ok && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(412)
			fmt.Fprint(w, `<Error><Code>PreconditionFailed</Code><Message>At least one of the pre-conditions you specified did not hold</Message></Error>`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if sha256Hex(b) != r.Header.Get("X-Amz-Content-Sha256") {
			w.WriteHeader(400)
			fmt.Fprint(w, `<Error><Code>XAmzContentSHA256Mismatch</Code></Error>`)
			return
		}
		f.objects[key] = b
		f.meta[key] = r.Header.Clone()
	case r.Method == "GET" && r.URL.Query().Get("list-type") == "2":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range f.objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		start := 0
		if tok := r.URL.Query().Get("continuation-token"); tok != "" {
			fmt.Sscan(strings.TrimPrefix(tok, "t"), &start)
		}
		end := min(start+2, len(keys))
		fmt.Fprint(w, `<ListBucketResult>`)
		if end < len(keys) {
			fmt.Fprintf(w, `<IsTruncated>true</IsTruncated><NextContinuationToken>t%d</NextContinuationToken>`, end)
		}
		for _, k := range keys[start:end] {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>2026-12-02T02:00:00.000Z</LastModified><Size>%d</Size></Contents>`, k, len(f.objects[k]))
		}
		fmt.Fprint(w, `</ListBucketResult>`)
	case r.Method == "GET" || r.Method == "HEAD":
		b, ok := f.objects[key]
		if !ok {
			w.WriteHeader(404)
			fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
			return
		}
		for k, v := range f.meta[key] {
			if strings.HasPrefix(strings.ToLower(k), "x-amz-meta-") {
				w.Header()[k] = v
			}
		}
		w.Header().Set("Last-Modified", "Wed, 02 Dec 2026 02:00:00 GMT")
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		if r.Method == "GET" {
			_, _ = w.Write(b)
		}
	case r.Method == "DELETE":
		delete(f.objects, key)
		w.WriteHeader(204)
	}
}

// logRecorder is an http.RoundTripper that writes what goes over the wire, as
// a debug log would: the test checks no secret is in it.
type logRecorder struct {
	rt  http.RoundTripper
	buf *bytes.Buffer
}

func (l logRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	fmt.Fprintf(l.buf, "%s %s\n", r.Method, r.URL)
	return l.rt.RoundTrip(r)
}

func newTestClient(t *testing.T, f *fakeS3, mut func(*Config)) (*Client, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	var log bytes.Buffer
	u, _ := url.Parse(srv.URL)
	cfg := Config{Endpoint: srv.URL, Bucket: "bkt", PathStyle: f.pathMode, AllowHTTP: true, Region: "eu-west-1",
		Creds: staticCreds{Credentials{AccessKeyID: "AKID", SecretAccessKey: "s3cr3t-never-shown"}}}
	cfg.HTTP = &http.Client{Transport: logRecorder{rt: &hostRewrite{host: u.Host}, buf: &log}}
	if mut != nil {
		mut(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c, &log
}

// hostRewrite sends a virtual-hosted request (bkt.127.0.0.1:port) to the
// test server while keeping its Host header.
type hostRewrite struct{ host string }

func (h *hostRewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Host = h.host
	r2.Host = r.URL.Host
	return http.DefaultTransport.RoundTrip(r2)
}

type staticCreds struct{ c Credentials }

func (s staticCreds) Retrieve(context.Context) (Credentials, error) { return s.c, nil }
func (staticCreds) Kind() string                                    { return "static" }

func TestClientOperations(t *testing.T) {
	for _, path := range []bool{true, false} {
		t.Run(fmt.Sprintf("path-style=%v", path), func(t *testing.T) {
			f := &fakeS3{objects: map[string][]byte{}, meta: map[string]http.Header{}, pathMode: path}
			c, log := newTestClient(t, f, nil)
			ctx := context.Background()
			for i := range 5 {
				if err := c.Put(ctx, fmt.Sprintf("k9w/k9w-backup-2026120%d-020000.k9wb", i+1), []byte(strings.Repeat("x", i+1)), PutOptions{Meta: map[string]string{"k9w-version": "v0.2.0"}, IfNoneMatch: true}); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.Put(ctx, "other/x", []byte("y"), PutOptions{}); err != nil {
				t.Fatal(err)
			}
			// Not replaced.
			if err := c.Put(ctx, "k9w/k9w-backup-20261201-020000.k9wb", []byte("new"), PutOptions{IfNoneMatch: true}); !IsExists(err) {
				t.Fatalf("existing object: %v", err)
			}
			objs, err := c.List(ctx, "k9w/")
			if err != nil || len(objs) != 5 {
				t.Fatalf("list: %v %d", err, len(objs))
			}
			o, err := c.Head(ctx, objs[2].Key)
			if err != nil || o.Size != 3 || o.Meta["k9w-version"] != "v0.2.0" || o.LastModified.IsZero() {
				t.Fatalf("head: %v %+v", err, o)
			}
			rc, n, err := c.Get(ctx, objs[4].Key)
			if err != nil || n != 5 {
				t.Fatalf("get: %v %d", err, n)
			}
			b, _ := io.ReadAll(rc)
			rc.Close()
			if string(b) != "xxxxx" {
				t.Fatalf("get: %q", b)
			}
			if err := c.Delete(ctx, objs[0].Key); err != nil {
				t.Fatal(err)
			}
			if err := c.Delete(ctx, objs[0].Key); err != nil {
				t.Fatalf("deleting a missing key: %v", err)
			}
			if _, _, err := c.Get(ctx, objs[0].Key); !IsNotFound(err) || !strings.Contains(err.Error(), "NoSuchKey") {
				t.Fatalf("missing: %v", err)
			}
			if err := c.Put(ctx, "../x", nil, PutOptions{}); err == nil {
				t.Fatal("bad key sent")
			}
			if strings.Contains(log.String(), "s3cr3t") {
				t.Fatal("the secret key reached the wire log")
			}
			for _, r := range f.requests {
				if strings.Contains(r.Header.Get("Authorization"), "s3cr3t") {
					t.Fatal("secret in a header")
				}
			}
		})
	}
}

func TestClientErrors(t *testing.T) {
	f := &fakeS3{objects: map[string][]byte{}, meta: map[string]http.Header{}, pathMode: true, noINM: true}
	c, _ := newTestClient(t, f, nil)
	ctx := context.Background()
	// A storage without If-None-Match: asked again without it.
	if err := c.Put(ctx, "k9w/a", []byte("1"), PutOptions{IfNoneMatch: true}); err != nil {
		t.Fatal(err)
	}
	// A missing bucket.
	c2, _ := newTestClient(t, f, func(cfg *Config) { cfg.Bucket = "nobucket" })
	err := c2.Put(ctx, "k9w/a", []byte("1"), PutOptions{})
	var e *Error
	if !errors.As(err, &e) || e.Code != "NoSuchBucket" || e.Status != 404 || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("%v", err)
	}
	if err := c2.Delete(ctx, "k9w/a"); err == nil {
		t.Fatal("delete in a missing bucket")
	}
	// Control characters in a message are escaped.
	if s, want := clean("a\x1b[31mb\xe2\x80\xae", 100), "a"+`\`+"u001b[31mb"+`\`+"u202e"; s != want {
		t.Errorf("clean: %q", s)
	}
	// Endpoints.
	for _, ep := range []string{"ftp://x", "https://user:pw@host", "http://host", "host", "https://h/?q=1"} {
		if _, err := New(Config{Endpoint: ep, Bucket: "bkt", Creds: staticCreds{}}); err == nil {
			t.Errorf("%q accepted", ep)
		}
	}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "a.b.c", Creds: staticCreds{}}); err == nil {
		t.Error("a dotted bucket in the host name over TLS")
	}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "bkt"}); err == nil {
		t.Error("no credentials")
	}
}

func TestFilesCredentials(t *testing.T) {
	d := t.TempDir()
	f := Files{Dir: d}
	if _, err := f.Retrieve(context.Background()); err == nil {
		t.Fatal("no files")
	}
	_ = os.WriteFile(filepath.Join(d, FileAccessKeyID), []byte("AKID\n"), 0o600)
	_ = os.WriteFile(filepath.Join(d, FileSecretAccessKey), []byte("sekret-value\n"), 0o600)
	c, err := f.Retrieve(context.Background())
	if err != nil || c.AccessKeyID != "AKID" || c.SecretAccessKey != "sekret-value" || c.SessionToken != "" {
		t.Fatalf("%v %v", err, c)
	}
	for _, s := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s", c, c, c, c)} {
		if strings.Contains(s, "sekret") || strings.Contains(s, "AKID") {
			t.Fatalf("printed: %s", s)
		}
	}
	_ = os.WriteFile(filepath.Join(d, FileSecretAccessKey), []byte("\n"), 0o600)
	if _, err := f.Retrieve(context.Background()); err == nil || strings.Contains(err.Error(), "AKID") {
		t.Fatalf("empty secret: %v", err)
	}
}

func TestWebIdentity(t *testing.T) {
	var calls int
	var gotToken string
	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = r.ParseForm()
		if r.URL.RawQuery != "" {
			t.Errorf("parameters in the URL: %s", r.URL.RawQuery)
		}
		gotToken = r.PostForm.Get("WebIdentityToken")
		if r.PostForm.Get("Action") != "AssumeRoleWithWebIdentity" || r.PostForm.Get("RoleArn") != "arn:aws:iam::123456789012:role/k9w-backup" {
			w.WriteHeader(400)
			fmt.Fprint(w, `<ErrorResponse><Error><Code>ValidationError</Code><Message>bad</Message></Error></ErrorResponse>`)
			return
		}
		if gotToken == "expired-jwt" {
			w.WriteHeader(400)
			fmt.Fprint(w, `<ErrorResponse><Error><Type>Sender</Type><Code>ExpiredTokenException</Code><Message>Token expired: current date/time 1 must be before the expiration date/time 0</Message></Error></ErrorResponse>`)
			return
		}
		fmt.Fprint(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <AssumeRoleWithWebIdentityResult>
    <Credentials>
      <AccessKeyId>ASIAEXAMPLE</AccessKeyId>
      <SecretAccessKey>temp-secret</SecretAccessKey>
      <SessionToken>temp-token</SessionToken>
      <Expiration>2026-12-02T03:00:00Z</Expiration>
    </Credentials>
  </AssumeRoleWithWebIdentityResult>
</AssumeRoleWithWebIdentityResponse>`)
	}))
	defer sts.Close()
	tok := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tok, []byte("jwt-1\n"), 0o600)
	now := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)
	w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/k9w-backup", TokenFile: tok, STSEndpoint: sts.URL, AllowLoopbackHTTP: true, Now: func() time.Time { return now }}
	c, err := w.Retrieve(context.Background())
	if err != nil || c.AccessKeyID != "ASIAEXAMPLE" || c.SessionToken != "temp-token" || gotToken != "jwt-1" {
		t.Fatalf("%v %v %q", err, c, gotToken)
	}
	// Cached until 5 minutes before the end.
	now = now.Add(50 * time.Minute)
	if _, err := w.Retrieve(context.Background()); err != nil || calls != 1 {
		t.Fatalf("cache: %v %d", err, calls)
	}
	now = now.Add(6 * time.Minute)
	_ = os.WriteFile(tok, []byte("expired-jwt"), 0o600)
	_, err = w.Retrieve(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ExpiredTokenException") || strings.Contains(err.Error(), "expired-jwt") || calls != 2 {
		t.Fatalf("renewal: %v %d", err, calls)
	}
}

// STS: a redirect is not followed (it would replay the token), and a slow
// exchange does not hold up a caller with fresh credentials.
func TestWebIdentityNoRedirectNoLockDuringExchange(t *testing.T) {
	var elsewhere bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere = true }))
	defer other.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	tok := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tok, []byte("jwt"), 0o600)
	w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: tok, STSEndpoint: redirect.URL, AllowLoopbackHTTP: true}
	if _, err := w.Retrieve(context.Background()); err == nil || !strings.Contains(err.Error(), "307") || elsewhere {
		t.Fatalf("redirect: %v, followed %v", err, elsewhere)
	}
	if c := STSClient(nil); c.Timeout != stsTimeout || c.CheckRedirect == nil {
		t.Fatal("the STS client has no timeout or follows redirects")
	}

	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	w = &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: tok, STSEndpoint: slow.URL, AllowLoopbackHTTP: true}
	go func() { _, _ = w.Retrieve(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	done := make(chan struct{})
	go func() {
		// Free (a short hold to read the cache is fine) while STS hangs.
		for !w.mu.TryLock() {
			time.Sleep(time.Millisecond)
		}
		w.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the mutex is held during the STS exchange")
	}
}

func TestListBounds(t *testing.T) {
	var page strings.Builder
	page.WriteString(`<ListBucketResult>`)
	for i := range listPage + 1 {
		fmt.Fprintf(&page, `<Contents><Key>k/%d</Key><Size>1</Size></Contents>`, i)
	}
	page.WriteString(`<IsTruncated>false</IsTruncated></ListBucketResult>`)
	big := page.String()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, big) }))
	defer srv.Close()
	c, err := New(Config{Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true, Creds: staticCreds{Credentials{AccessKeyID: "a", SecretAccessKey: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.List(context.Background(), "k/"); err == nil || !strings.Contains(err.Error(), "more than the 1000 asked for") {
		t.Fatalf("oversized page: %v", err)
	}
	// Endless truncated pages stop at MaxListObjects.
	var full strings.Builder
	full.WriteString(`<ListBucketResult>`)
	for i := range listPage {
		fmt.Fprintf(&full, `<Contents><Key>k/%d</Key><Size>1</Size></Contents>`, i)
	}
	full.WriteString(`<IsTruncated>true</IsTruncated><NextContinuationToken>t</NextContinuationToken></ListBucketResult>`)
	fp := full.String()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, fp) }))
	defer srv2.Close()
	c, _ = New(Config{Endpoint: srv2.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true, Creds: staticCreds{Credentials{AccessKeyID: "a", SecretAccessKey: "b"}}})
	if _, err := c.List(context.Background(), "k/"); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("endless listing: %v", err)
	}
}
