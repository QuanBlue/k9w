package ws

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// An upload succeeds only when the file in the container has its full size.
func TestUploadChecksTheWrittenSize(t *testing.T) {
	dev := kube.DevIdentity()
	data := bytes.Repeat([]byte("k9w!"), 20000)
	for _, tc := range []struct {
		name string
		set  func(*fileStreamer)
		code int
		msg  string
	}{
		{"whole", func(*fileStreamer) {}, 200, ""},
		{"whole without head", func(f *fileStreamer) { f.noHead = true }, 200, ""},
		{"cut", func(f *fileStreamer) { f.lose = 47232 }, 422, "only 32768 of 80000 bytes arrived"},
		{"size unknown", func(f *fileStreamer) { f.noSize = true }, 422, "cannot tell whether"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTransferEnv(t, nil)
			e.fs.fmu.Lock()
			tc.set(e.fs)
			e.fs.fmu.Unlock()
			w := e.upload(dev, e.token, "/tmp", "a.zip", data, int64(len(data)))
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.msg) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			want := "success"
			if tc.code != 200 {
				want = "failed"
				if c := errCodeOf(t, w); c != "write_failed" {
					t.Fatalf("code %s", c)
				}
			}
			if ev := e.lastAudit(t); (ev.Outcome == "success") != (want == "success") {
				t.Fatalf("audit %+v", ev)
			}
		})
	}
	e := newTransferEnv(t, nil)
	if w := e.upload(dev, e.token, "/tmp", "empty", nil, 0); w.Code != 200 {
		t.Fatalf("empty file %d %s", w.Code, w.Body)
	}
	if w := e.upload(dev, e.token, "/tmp", "short", []byte("abc"), 10); w.Code != 400 || errCodeOf(t, w) != "incomplete_body" {
		t.Fatalf("short body %d %s", w.Code, w.Body)
	}
}

// The stdin of an upload has no end until the script ended.
func TestUploadBodyStaysOpen(t *testing.T) {
	ended := make(chan struct{})
	b := &uploadBody{r: strings.NewReader("abc"), want: 3, cat: make(chan struct{}), ended: ended}
	buf := make([]byte, 8)
	if n, err := b.Read(buf); n != 3 || err != nil {
		t.Fatalf("read %d %v", n, err)
	}
	done := make(chan error, 1)
	go func() { _, err := b.Read(buf); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("stdin ended early: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(ended)
	if err := <-done; !errors.Is(err, io.EOF) {
		t.Fatalf("after the script: %v", err)
	}
}

// The script itself, in a real shell, with stdin left open as in an upload.
func TestUploadScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	tools := t.TempDir() // a PATH without head
	for _, n := range []string{"cat", "stat", "wc"} {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Skip("no " + n)
		}
		if err := os.Symlink(p, filepath.Join(tools, n)); err != nil {
			t.Fatal(err)
		}
	}
	data := make([]byte, 300001)
	_, _ = rand.Read(data)
	for _, tc := range []struct{ name, path, first string }{{"head", os.Getenv("PATH"), "head"}, {"cat", tools, "cat"}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dst := filepath.Join(dir, "a b'$(x).zip")
			cmd := exec.Command(sh, "-c", uploadScript, "sh", dir, dst, strconv.Itoa(len(data)))
			cmd.Env = []string{"PATH=" + tc.path}
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			cmd.Stdout = &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_, _ = in.Write(data)
			if tc.first == "cat" {
				_ = in.Close()
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Fields(out.String()); len(got) != 2 || got[0] != tc.first || got[1] != "300001" {
				t.Fatalf("output %q", out.String())
			}
			if b, _ := os.ReadFile(dst); !bytes.Equal(b, data) {
				t.Fatal("content differs")
			}
		})
	}
	err = exec.Command(sh, "-c", uploadScript, "sh", "/nope", "/nope/x", "1").Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != exitNoDir {
		t.Fatalf("missing directory: %v", err)
	}
	dir := t.TempDir()
	if err := exec.Command(sh, "-c", uploadScript, "sh", dir, dir, "1").Run(); err == nil {
		t.Fatal("writing over a directory must fail")
	}
}
