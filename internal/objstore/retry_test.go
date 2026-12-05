package objstore

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the ETag of a plain PUT
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fastRetries makes the waits between attempts short for one test.
func fastRetries(t *testing.T, d ...time.Duration) {
	t.Helper()
	old := retryDelays
	if len(d) == 0 {
		d = []time.Duration{time.Millisecond, time.Millisecond}
	}
	retryDelays = d
	t.Cleanup(func() { retryDelays = old })
}

// resetConn cuts the connection of w with a TCP reset (RST), as a storage
// or a proxy that drops the request does.
func resetConn(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetLinger(0)
	}
	_ = conn.Close()
}

// flakyS3 answers each request with script[n] (the last one repeats):
// "reset" cuts the connection, "store+reset" keeps the body and then cuts
// it (the answer is lost), a number is that status, "" is success.
type flakyS3 struct {
	t      *testing.T
	script []string
	etag   string // the ETag HEAD answers; "" for the MD5 of what was stored
	ok     string // the body of a success; "" for "ok"

	mu     sync.Mutex
	n      int
	bodies [][]byte
	stored []byte
}

func (f *flakyS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	step := f.script[min(f.n, len(f.script)-1)]
	f.n++
	f.bodies = append(f.bodies, body)
	if r.Method == http.MethodHead && step == "" {
		stored, etag := f.stored, f.etag
		f.mu.Unlock()
		if stored == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if etag == "" {
			sum := md5.Sum(stored) //nolint:gosec // the ETag of a plain PUT
			etag = hex.EncodeToString(sum[:])
		}
		w.Header().Set("ETag", `"`+etag+`"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(stored)))
		return
	}
	if r.Method == http.MethodPut && r.Header.Get("If-None-Match") == "*" && f.stored != nil {
		f.mu.Unlock()
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
		return
	}
	if step == "store+reset" || (step == "" && r.Method == http.MethodPut) {
		f.stored = body
	}
	f.mu.Unlock()
	switch step {
	case "reset", "store+reset":
		resetConn(f.t, w)
	case "":
		ok := f.ok
		if ok == "" {
			ok = "ok"
		}
		_, _ = io.WriteString(w, ok)
	default:
		code, err := strconv.Atoi(step)
		if err != nil {
			f.t.Errorf("script step %q", step)
			code = http.StatusTeapot
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, "<Error><Code>Scripted</Code><Message>scripted</Message></Error>")
	}
}

func (f *flakyS3) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

func newFlakyClient(t *testing.T, f *flakyS3) (*Client, *bytes.Buffer) {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	c, err := New(Config{Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true,
		Creds: staticCreds{Credentials{AccessKeyID: "AKIDRETRY", SecretAccessKey: "s3cr3t-never-shown", SessionToken: "tok-never-shown"}},
		HTTP:  &http.Client{Transport: &http.Transport{DisableKeepAlives: true}},
		Log:   slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return c, &logs
}

func checkLogs(t *testing.T, logs *bytes.Buffer, warnings int) {
	t.Helper()
	s := logs.String()
	if n := strings.Count(s, "object storage: retrying"); n != warnings {
		t.Errorf("%d retry warnings, want %d:\n%s", n, warnings, s)
	}
	for _, secret := range []string{"s3cr3t", "tok-never-shown", "Signature=", "AKIDRETRY"} {
		if strings.Contains(s, secret) {
			t.Errorf("the log holds %q:\n%s", secret, s)
		}
	}
}

func TestPutRetriesAfterAReset(t *testing.T) {
	fastRetries(t)
	f := &flakyS3{script: []string{"reset", ""}}
	c, logs := newFlakyClient(t, f)
	body := bytes.Repeat([]byte("backup "), 10000)
	if err := c.Put(context.Background(), "k9w/a.k9wb", body, PutOptions{IfNoneMatch: true}); err != nil {
		t.Fatal(err)
	}
	if n := f.requests(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	// The second attempt sent the whole body again.
	if !bytes.Equal(f.bodies[1], body) || !bytes.Equal(f.stored, body) {
		t.Fatalf("stored %d bytes of %d", len(f.stored), len(body))
	}
	checkLogs(t, logs, 1)
	if !strings.Contains(logs.String(), "attempt=2") || !strings.Contains(logs.String(), "op=put") {
		t.Errorf("warning: %s", logs)
	}
}

func TestPutGivesUpAfterThreeAttempts(t *testing.T) {
	fastRetries(t)
	for _, step := range []string{"503", "500", "429", "reset"} {
		t.Run(step, func(t *testing.T) {
			f := &flakyS3{script: []string{step}}
			c, logs := newFlakyClient(t, f)
			err := c.Put(context.Background(), "k9w/a.k9wb", []byte("x"), PutOptions{})
			if err == nil {
				t.Fatal("no error")
			}
			if n := f.requests(); n != len(retryDelays)+1 {
				t.Fatalf("%d requests, want %d", n, len(retryDelays)+1)
			}
			if f.stored != nil {
				t.Fatal("something was stored")
			}
			checkLogs(t, logs, len(retryDelays))
			var e *Error
			if step != "reset" && (!errors.As(err, &e) || strconv.Itoa(e.Status) != step) {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestNoRetryOnRefusals(t *testing.T) {
	fastRetries(t)
	for _, step := range []string{"403", "404", "400", "501"} {
		t.Run(step, func(t *testing.T) {
			f := &flakyS3{script: []string{step}}
			c, logs := newFlakyClient(t, f)
			err := c.Put(context.Background(), "k9w/a.k9wb", []byte("x"), PutOptions{})
			var e *Error
			if !errors.As(err, &e) || strconv.Itoa(e.Status) != step {
				t.Fatalf("%v", err)
			}
			if n := f.requests(); n != 1 {
				t.Fatalf("%d requests, want 1", n)
			}
			checkLogs(t, logs, 0)
		})
	}
}

func TestNoRetryWhenTheContextEnds(t *testing.T) {
	fastRetries(t, time.Hour, time.Hour)
	f := &flakyS3{script: []string{"reset"}}
	c, logs := newFlakyClient(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.Put(ctx, "k9w/a.k9wb", []byte("x"), PutOptions{}); err == nil {
		t.Fatal("no error")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the wait did not end with the context")
	}
	if n := f.requests(); n != 1 {
		t.Fatalf("%d requests, want 1", n)
	}
	checkLogs(t, logs, 1)

	// A context already ended: one failed attempt at most, no warning.
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	logs.Reset()
	if err := c.Put(ctx2, "k9w/b.k9wb", []byte("x"), PutOptions{}); err == nil {
		t.Fatal("no error")
	}
	checkLogs(t, logs, 0)
}

func TestGetHeadListRetry(t *testing.T) {
	fastRetries(t)
	f := &flakyS3{script: []string{"502", "reset", ""}}
	c, logs := newFlakyClient(t, f)
	rc, _, err := c.Get(context.Background(), "k9w/a.k9wb")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "ok" || f.requests() != 3 {
		t.Fatalf("%q after %d requests", b, f.requests())
	}
	checkLogs(t, logs, 2)

	f2 := &flakyS3{script: []string{"503", ""},
		ok: `<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>k9w/a.k9wb</Key><Size>2</Size></Contents></ListBucketResult>`}
	c2, logs2 := newFlakyClient(t, f2)
	objs, err := c2.List(context.Background(), "k9w/")
	if err != nil || len(objs) != 1 || f2.requests() != 2 {
		t.Fatalf("%v %v after %d requests", objs, err, f2.requests())
	}
	checkLogs(t, logs2, 1)

	f3 := &flakyS3{script: []string{"reset", ""}, stored: []byte("ab")}
	c3, logs3 := newFlakyClient(t, f3)
	o, err := c3.Head(context.Background(), "k9w/a.k9wb")
	if err != nil || o.Size != 2 || f3.requests() != 2 {
		t.Fatalf("%+v %v after %d requests", o, err, f3.requests())
	}
	checkLogs(t, logs3, 1)
}

// The answer to an If-None-Match PUT is lost after the object was stored: the
// next attempt meets the object (412). It is this body (same MD5): success.
// Another body (or an ETag that is not the MD5): the refusal stands.
func TestPutIfNoneMatchAfterALostAnswer(t *testing.T) {
	fastRetries(t)
	f := &flakyS3{script: []string{"store+reset", ""}}
	c, logs := newFlakyClient(t, f)
	if err := c.Put(context.Background(), "k9w/a.k9wb", []byte("mine"), PutOptions{IfNoneMatch: true}); err != nil {
		t.Fatal(err)
	}
	checkLogs(t, logs, 1)

	f2 := &flakyS3{script: []string{"store+reset", ""}, etag: "0123456789abcdef0123456789abcdef"}
	c2, _ := newFlakyClient(t, f2)
	if err := c2.Put(context.Background(), "k9w/a.k9wb", []byte("mine"), PutOptions{IfNoneMatch: true}); !IsExists(err) {
		t.Fatalf("%v", err)
	}

	// Without a retry, an existing object is refused as before.
	f3 := &flakyS3{script: []string{""}, stored: []byte("mine")}
	c3, _ := newFlakyClient(t, f3)
	if err := c3.Put(context.Background(), "k9w/a.k9wb", []byte("mine"), PutOptions{IfNoneMatch: true}); !IsExists(err) {
		t.Fatalf("%v", err)
	}
}
