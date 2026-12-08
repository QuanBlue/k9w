package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/config"
)

func TestCgroupMemoryLimit(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  int64
		ok    bool
	}{
		{"v2 limit", map[string]string{"/sys/fs/cgroup/memory.max": "134217728\n"}, 134217728, true},
		{"v2 unlimited", map[string]string{"/sys/fs/cgroup/memory.max": "max\n"}, 0, false},
		{"v1 limit", map[string]string{"/sys/fs/cgroup/memory/memory.limit_in_bytes": "67108864"}, 67108864, true},
		{"v1 unlimited", map[string]string{"/sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712"}, 0, false},
		{"garbage", map[string]string{"/sys/fs/cgroup/memory.max": "lots"}, 0, false},
		{"none", nil, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			read := func(p string) ([]byte, error) {
				if v, ok := tt.files[p]; ok {
					return []byte(v), nil
				}
				return nil, errors.New("missing")
			}
			got, ok := cgroupMemoryLimit(read)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("got %d %v, want %d %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestRun(t *testing.T) {
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	err := os.WriteFile(kc, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// A users file readable by others is refused at start.
	loose := filepath.Join(t.TempDir(), "users.json")
	if err := os.WriteFile(loose, []byte(`{"version":1,"data":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"version"}, 0, "k9w dev (commit unknown"},
		{[]string{"help"}, 0, "k9w serve"},
		{nil, 2, "Usage"},
		{[]string{"bogus"}, 2, "unknown command"},
		{[]string{"serve"}, 1, "no mode"},
		{[]string{"serve", "--dev-kubeconfig", "--listen", "0.0.0.0:8080"}, 1, "refuses to listen"},
		{[]string{"serve", "--kubeconfig=" + kc, "--users-file=/nonexistent/dir/users.json", "--external-url", "http://127.0.0.1:8080"}, 1, "local mode: users file /nonexistent/dir/users.json: directory /nonexistent/dir does not exist"},
		{[]string{"serve", "--kubeconfig=" + kc, "--users-file=" + loose, "--external-url", "http://127.0.0.1:8080"}, 1, "chmod 600"},
		{[]string{"serve", "--kubeconfig=" + kc, "--users-file=" + loose, "--external-url", "http://k9w.example.com"}, 1, "loopback"},
		{[]string{"serve", "--kubeconfig=/nonexistent/kc", "--users-file=/tmp/u", "--external-url", "http://127.0.0.1:8080"}, 1, "local mode:"},
		{[]string{"serve", "--dev-kubeconfig", "--port-forward-origin=http://127.0.0.1:8080"}, 1, "another host or port"},
		{[]string{"user"}, 2, "missing command"},
		{[]string{"user", "-h"}, 0, "add <name> --group"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var out bytes.Buffer
			if code := run(tt.args, strings.NewReader(""), &out, &out); code != tt.code {
				t.Fatalf("code %d, want %d: %s", code, tt.code, out.String())
			}
			if !strings.Contains(out.String(), tt.out) {
				t.Fatalf("output %q lacks %q", out.String(), tt.out)
			}
		})
	}
}

func TestMainAndOpenContainerLogStatError(t *testing.T) {
	origArgs, origExit := os.Args, osExit
	t.Cleanup(func() { os.Args, osExit = origArgs, origExit })
	gotCode := -1
	osArgs := []string{"k9w", "version"}
	os.Args = osArgs
	osExit = func(code int) { gotCode = code }
	main()
	if gotCode != 0 {
		t.Fatalf("main() exited %d, want 0", gotCode)
	}

	dir := t.TempDir()
	bin := filepath.Join(dir, "k9w")
	out := filepath.Join(dir, "out")
	if err := os.WriteFile(bin, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	origStat := statFile
	boom := errors.New("stat failed")
	statFile = func(*os.File) (os.FileInfo, error) { return nil, boom }
	t.Cleanup(func() { statFile = origStat })
	if _, err := openContainerLog(bin, bin, out); !errors.Is(err, boom) {
		t.Fatalf("openContainerLog = %v, want %v", err, boom)
	}

	// announce logs the unbuilt frontend warning regardless of whether web/dist exists on disk.
	origBuilt := webBuilt
	webBuilt = func() bool { return false }
	t.Cleanup(func() { webBuilt = origBuilt })
	var logBuf bytes.Buffer
	announce(slog.New(slog.NewTextHandler(&logBuf, nil)), io.Discard, &config.Config{
		Mode:        config.ModeInCluster,
		ExternalURL: &url.URL{Scheme: "https", Host: "k9w.example"},
	}, &app.App{}, "127.0.0.1:8080")
	if !strings.Contains(logBuf.String(), "frontend not built") {
		t.Fatalf("announce did not warn about unbuilt frontend: %s", logBuf.String())
	}
}
