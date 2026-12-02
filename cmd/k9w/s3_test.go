package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/store"
)

// s3Fake is a path-style bucket "bkt" that checks a request is signed.
type s3Fake struct {
	mu      sync.Mutex
	objects map[string][]byte
	meta    map[string]http.Header
}

func newS3Fake(t *testing.T) (*s3Fake, *httptest.Server) {
	f := &s3Fake{objects: map[string][]byte{}, meta: map[string]http.Header{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *s3Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKIDTEST/") {
		w.WriteHeader(403)
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/bkt/")
	if !ok && r.URL.Path != "/bkt" {
		w.WriteHeader(404)
		fmt.Fprint(w, `<Error><Code>NoSuchBucket</Code><Message>no bucket</Message></Error>`)
		return
	}
	switch {
	case r.Method == http.MethodGet && key == "":
		var b strings.Builder
		b.WriteString(`<ListBucketResult>`)
		keys := make([]string, 0, len(f.objects))
		for k := range f.objects {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				fmt.Fprintf(&b, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-12-01T02:00:00Z</LastModified></Contents>`, k, len(f.objects[k]))
			}
		}
		b.WriteString(`<IsTruncated>false</IsTruncated></ListBucketResult>`)
		_, _ = io.WriteString(w, b.String())
	case r.Method == http.MethodPut:
		if _, ok := f.objects[key]; ok && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(412)
			return
		}
		f.objects[key], _ = io.ReadAll(r.Body)
		f.meta[key] = r.Header.Clone()
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		b, ok := f.objects[key]
		if !ok {
			w.WriteHeader(404)
			fmt.Fprint(w, `<Error><Code>NoSuchKey</Code></Error>`)
			return
		}
		for k, v := range f.meta[key] {
			if strings.HasPrefix(strings.ToLower(k), "x-amz-meta-") {
				w.Header()[k] = v
			}
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	default:
		w.WriteHeader(405)
	}
}

func (f *s3Fake) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// A CLI upload carries the tag the scheduler's retention verifies (ADR 0020):
// the same MAC of key and file hash, from the installation's integrity key.
func TestBackupUploadOriginTag(t *testing.T) {
	fake, srv := newS3Fake(t)
	env := map[string]string{
		"K9W_BACKUP_S3_ENDPOINT": srv.URL, "K9W_BACKUP_S3_PATH_STYLE": "true", "K9W_BACKUP_S3_ALLOW_HTTP": "true",
		"AWS_ACCESS_KEY_ID": "AKIDTEST", "AWS_SECRET_ACCESS_KEY": "not-a-real-secret-0123456789",
	}
	getenv := func(k string) string { return env[k] }
	src := localInstall(t, "alice")
	id, err := backup.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	env["K9W_BACKUP_RECIPIENTS"] = id.Recipient().String()
	var so, se bytes.Buffer
	if code := backupCommand([]string{"--users-file", src, "--to", "s3://bkt/k9w/"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("backup: %d %s", code, se.String())
	}
	keys := fake.keys()
	if len(keys) != 1 {
		t.Fatalf("keys %v", keys)
	}
	h := fake.meta[keys[0]]
	sha, got := h.Get("X-Amz-Meta-K9w-Sha256"), h.Get("X-Amz-Meta-K9w-Origin")
	if sha == "" || got == "" {
		t.Fatalf("no origin tag on the upload: %v", h)
	}
	// What the scheduler would compute for this object, from the same keys.
	le, err := backup.LocalEnv(src)
	if err != nil {
		t.Fatal(err)
	}
	res, err := backup.Export(context.Background(), le, io.Discard, backup.ExportOptions{Version: "test"}, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if want := res.OriginTag(keys[0], sha); got != want {
		t.Fatalf("origin %q, want %q", got, want)
	}
	// Bound to the key: the tag of another key does not verify.
	if got == res.OriginTag("k9w/other.k9wb", sha) {
		t.Fatal("the tag does not depend on the key")
	}
}

func TestBackupRestoreS3(t *testing.T) {
	fake, srv := newS3Fake(t)
	env := map[string]string{
		"K9W_BACKUP_S3_ENDPOINT": srv.URL, "K9W_BACKUP_S3_PATH_STYLE": "true", "K9W_BACKUP_S3_ALLOW_HTTP": "true",
		"AWS_ACCESS_KEY_ID": "AKIDTEST", "AWS_SECRET_ACCESS_KEY": "not-a-real-secret-0123456789",
	}
	getenv := func(k string) string { return env[k] }
	src := localInstall(t, "alice")
	dst := localInstall(t, "bob")

	// keygen: an age identity file, mode 0600.
	idf := filepath.Join(t.TempDir(), "id.txt")
	var so, se bytes.Buffer
	if code := backupCommand([]string{"keygen", "--out", idf}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("keygen: %d %s", code, se.String())
	}
	pub := strings.TrimSpace(strings.TrimPrefix(se.String(), "Public key:"))
	if st, err := os.Stat(idf); err != nil || st.Mode().Perm() != 0o600 || !strings.HasPrefix(pub, "age1") {
		t.Fatalf("keygen: %v %q", err, pub)
	}

	// Backup to a prefix: recipients from the environment.
	env["K9W_BACKUP_RECIPIENTS"] = pub
	se.Reset()
	if code := backupCommand([]string{"--users-file", src, "--to", "s3://bkt/k9w/"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("backup: %d %s", code, se.String())
	}
	keys := fake.keys()
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "k9w/k9w-backup-") || !strings.Contains(se.String(), `"action":"backup_upload"`) || !strings.Contains(se.String(), "trigger=cli") || !strings.Contains(se.String(), "conversations=excluded") {
		t.Fatalf("backup: %v %s", keys, se.String())
	}
	if strings.Contains(se.String(), env["AWS_SECRET_ACCESS_KEY"]) {
		t.Fatal("the secret key is in the output")
	}
	key := keys[0]
	// Never over an existing object.
	se.Reset()
	if code := backupCommand([]string{"--users-file", src, "--to", "s3://bkt/" + key}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 1 || !strings.Contains(se.String(), "exists already") {
		t.Fatalf("overwrite: %d %s", code, se.String())
	}

	// list.
	so.Reset()
	se.Reset()
	if code := backupCommand([]string{"list", "s3://bkt/k9w/"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 || !strings.Contains(so.String(), key) || !strings.Contains(so.String(), "scheduled") {
		t.Fatalf("list: %d %s %s", code, so.String(), se.String())
	}

	// Restore with another identity: refused, nothing written.
	other, _ := backup.GenerateIdentity()
	of := filepath.Join(t.TempDir(), "other.txt")
	_ = os.WriteFile(of, []byte(other.String()+"\n"), 0o600)
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--from", "s3://bkt/" + key, "--identity", of, "--yes-i-typed", "restore"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 1 || !strings.Contains(se.String(), "Nothing was written") {
		t.Fatalf("wrong identity: %d %s", code, se.String())
	}
	// Dry run.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--from", "s3://bkt/" + key, "--identity", idf, "--dry-run"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 || !strings.Contains(se.String(), "s3://bkt/"+key) {
		t.Fatalf("dry run: %d %s", code, se.String())
	}
	// The restore: the safety backup goes to k9w/safety/.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--from", "s3://bkt/" + key, "--identity", idf, "--yes-i-typed", "restore"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("restore: %d %s", code, se.String())
	}
	if !strings.Contains(se.String(), "source=s3") {
		t.Fatalf("audit: %s", se.String())
	}
	us := store.NewUserStore(store.NewFileBackend(dst))
	if l, err := us.List(context.Background()); err != nil || len(l) != 1 || l[0].Username != "alice" {
		t.Fatalf("users after restore %+v %v", l, err)
	}
	keys = fake.keys()
	if len(keys) != 2 || !strings.HasPrefix(keys[1], "k9w/safety/k9w-safety-") {
		t.Fatalf("safety: %v", keys)
	}
	// The safety backup opens with the identity, and brings bob back.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--from", "s3://bkt/" + keys[1], "--identity", idf, "--yes-i-typed", "restore", "--safety-out", filepath.Join(t.TempDir(), "s.k9wb")}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 0 {
		t.Fatalf("restore of the safety backup: %d %s", code, se.String())
	}
	if l, _ := us.List(context.Background()); len(l) != 1 || l[0].Username != "bob" {
		t.Fatalf("users after the safety restore %+v", l)
	}

	// Errors before anything happens.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--users-file", src, "--to", "s3://bkt/x/", "--out", "f"}, "exclude"},
		{[]string{"--users-file", src, "--to", "s3://bkt/x/", "--recipient", "age1nope"}, "recipient"},
		{[]string{"--users-file", src, "--to", "s3://BAD_bucket/x"}, "bucket"},
	} {
		se.Reset()
		if code := backupCommand(c.args, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 2 || !strings.Contains(se.String(), c.want) {
			t.Errorf("%v: %d %s", c.args, code, se.String())
		}
	}
	se.Reset()
	if code := restoreCommand([]string{"--users-file", dst, "--from", "s3://bkt/k9w/", "--identity", idf}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 2 || !strings.Contains(se.String(), "key of a backup") {
		t.Errorf("prefix: %d %s", code, se.String())
	}
	delete(env, "AWS_ACCESS_KEY_ID")
	se.Reset()
	if code := backupCommand([]string{"list", "s3://bkt/"}, strings.NewReader(""), &so, &se, getenv, noContainerLog); code != 2 || !strings.Contains(se.String(), "no credentials") {
		t.Errorf("no credentials: %d %s", code, se.String())
	}
}

// The region is put in the default endpoint and the STS host, and the STS
// endpoint receives the web identity token: both are checked before any
// request, with the same rules as the server's configuration.
func TestS3FlagsCheckRegionAndSTSEndpoint(t *testing.T) {
	env := map[string]string{"AWS_ACCESS_KEY_ID": "AKIDTEST", "AWS_SECRET_ACCESS_KEY": "not-a-real-secret-0123456789"}
	getenv := func(k string) string { return env[k] }
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"list", "--s3-region", "evil.example/x", "s3://bkt/"}, "region"},
		{[]string{"list", "--s3-region", "US-EAST-1", "s3://bkt/"}, "region"},
		{[]string{"list", "--s3-role-arn", "arn:aws:iam::123456789012:role/r", "--s3-web-identity-token-file", "/t", "--s3-sts-endpoint", "http://sts.example", "s3://bkt/"}, "https"},
		{[]string{"list", "--s3-role-arn", "arn:aws:iam::123456789012:role/r", "--s3-web-identity-token-file", "/t", "--s3-sts-endpoint", "https://u:secret@sts.example", "s3://bkt/"}, "https"},
	} {
		var so, se bytes.Buffer
		code := backupCommand(c.args, strings.NewReader(""), &so, &se, getenv, noContainerLog)
		if code != 2 || !strings.Contains(se.String(), c.want) || strings.Contains(se.String(), "secret@") {
			t.Errorf("%v: %d %s", c.args, code, se.String())
		}
	}
	// A good region and the AWS default endpoint built from it are accepted
	// (the request itself fails: nobody answers).
	env["K9W_BACKUP_S3_REGION"] = "eu-west-1"
	var f s3Flags
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	f.add(fs, getenv)
	if c, err := f.client("bkt", getenv); err != nil || c.Endpoint() != "https://s3.eu-west-1.amazonaws.com" {
		t.Fatalf("%v", err)
	}
}
