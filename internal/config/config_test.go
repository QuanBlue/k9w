package config

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestValidateDevListen(t *testing.T) {
	tests := []struct {
		listen string
		ok     bool
	}{
		{"127.0.0.1:8080", true},
		{"127.0.0.1:0", true},
		{"0.0.0.0:8080", false},
		{":8080", false},
		{"localhost:8080", false},
		{"[::1]:8080", false},
		{"[::]:8080", false},
		{"192.168.1.10:8080", false},
		{"127.0.0.2:8080", false},
		{"127.0.0.1", false},
		{"127.0.0.1:http", false},
		{"127.0.0.1:99999", false},
	}
	for _, tt := range tests {
		t.Run(tt.listen, func(t *testing.T) {
			err := ValidateDevListen(tt.listen)
			if (err == nil) != tt.ok {
				t.Fatalf("ValidateDevListen(%q) err=%v, want ok=%v", tt.listen, err, tt.ok)
			}
		})
	}
}

func TestParseExternalURL(t *testing.T) {
	tests := []struct {
		in     string
		origin string // "" means error expected
	}{
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"http://127.0.0.1:8080/", "http://127.0.0.1:8080"},
		{"https://K9W.Example.COM", "https://k9w.example.com"},
		{"https://k9w.example.com:443", "https://k9w.example.com"},
		{"http://localhost:80", "http://localhost"},
		{"http://[::1]:8080", "http://[::1]:8080"},
		{"ftp://example.com", ""},
		{"example.com", ""},
		{"//example.com", ""},
		{"https://", ""},
		{"https://user:pw@example.com", ""},
		{"https://example.com?x=1", ""},
		{"https://example.com#x", ""},
		{"https://example.com:0", ""},
		{"https://example.com:70000", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			u, err := ParseExternalURL(tt.in)
			if tt.origin == "" {
				if err == nil {
					t.Fatalf("expected error, got %v", u)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := Origin(u); got != tt.origin {
				t.Fatalf("Origin = %q, want %q", got, tt.origin)
			}
		})
	}
}

func TestParseExternalURLBasePath(t *testing.T) {
	long := "/" + strings.Repeat("a", MaxBasePath-1)
	tests := []struct {
		in   string
		base string
		ok   bool
	}{
		{"https://k9w.a.com", "", true},
		{"https://k9w.a.com/", "", true},
		{"https://admin.a.com/k9w", "/k9w", true},
		{"https://admin.a.com/k9w/", "/k9w", true},
		{"https://admin.a.com/a/k9w", "/a/k9w", true},
		{"https://admin.a.com/m/k9w/", "/m/k9w", true},
		{"https://admin.a.com/A-z_0.9~x", "/A-z_0.9~x", true},
		{"https://admin.a.com/..k9w", "/..k9w", true},
		{"http://127.0.0.1:8084/a/k9w", "/a/k9w", true},
		{"https://a.com" + long, long, true},
		{"https://a.com" + long + "b", "", false},
		{"https://a.com//", "", false},
		{"https://a.com//k9w", "", false},
		{"https://a.com/a//k9w", "", false},
		{"https://a.com/k9w//", "", false},
		{"https://a.com/.", "", false},
		{"https://a.com/..", "", false},
		{"https://a.com/a/../k9w", "", false},
		{"https://a.com/a/./k9w", "", false},
		{"https://a.com/k9w/..", "", false},
		{"https://a.com/k9w%2Fx", "", false},
		{"https://a.com/k9w%2fx", "", false},
		{"https://a.com/%2e%2e", "", false},
		{"https://a.com/%77%39%73", "", false},
		{"https://a.com/w%209s", "", false},
		{"https://a.com/k9w?", "", false},
		{"https://a.com/k9w?x=1", "", false},
		{"https://a.com/k9w#", "", false},
		{"https://a.com/k9w#x", "", false},
		{"https://a.com/k9w;x", "", false},
		{"https://a.com/k9w:x", "", false},
		{"https://a.com/k9w@x", "", false},
		{"https://a.com/k9w+x", "", false},
		{"https://a.com/w\\9s", "", false},
		{"https://a.com/k9w x", "", false},
		{"https://a.com/wé", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			u, err := ParseExternalURL(tt.in)
			if !tt.ok {
				if err == nil {
					t.Fatalf("expected error, got path %q", u.Path)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if u.Path != tt.base {
				t.Fatalf("base = %q, want %q", u.Path, tt.base)
			}
			if o := Origin(u); strings.Count(o, "/") != 2 {
				t.Fatalf("origin carries the path: %q", o)
			}
		})
	}
}

func TestLoadBasePath(t *testing.T) {
	c, err := Load([]string{"--dev-kubeconfig", "--listen", "127.0.0.1:8084", "--external-url", "http://127.0.0.1:8084/a/k9w/"}, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.BasePath != "/a/k9w" || c.Origin() != "http://127.0.0.1:8084" || c.AppURL() != "http://127.0.0.1:8084/a/k9w/" {
		t.Fatalf("base %q origin %q app %q", c.BasePath, c.Origin(), c.AppURL())
	}
	c, err = Load([]string{"--kubeconfig=/k", "--users-file=/tmp/u.json"}, env(map[string]string{"K9W_EXTERNAL_URL": "https://admin.a.com/m/k9w"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.BasePath != "/m/k9w" || c.Origin() != "https://admin.a.com" {
		t.Fatalf("env: base %q origin %q", c.BasePath, c.Origin())
	}
	c, err = Load([]string{"--dev-kubeconfig"}, env(nil), io.Discard)
	if err != nil || c.BasePath != "" {
		t.Fatalf("dev default: %v %q", err, c.BasePath)
	}
	// Dev mode keeps the loopback rule with a path.
	if _, err := Load([]string{"--dev-kubeconfig", "--external-url", "http://evil.example.com/a/k9w"}, env(nil), io.Discard); err == nil {
		t.Fatal("dev mode accepted a non-loopback external URL")
	}
	if _, err := Load([]string{"--dev-kubeconfig", "--external-url", "http://127.0.0.1:8080/a/../k9w"}, env(nil), io.Discard); err == nil {
		t.Fatal("accepted ..")
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
		check   func(*testing.T, *Config)
	}{
		{
			name:    "no mode refuses to start",
			args:    nil,
			wantErr: "no mode",
		},
		{
			name:    "no mode even with external URL",
			args:    []string{"--external-url", "https://k9w.example.com", "--listen", "0.0.0.0:8080"},
			wantErr: "no mode",
		},
		{
			name: "local mode",
			args: []string{"--kubeconfig=~/kc", "--users-file=/tmp/users.json", "--external-url", "http://localhost:8080", "--context", "kind-x"},
			env:  map[string]string{"HOME": "/home/x"},
			check: func(t *testing.T, c *Config) {
				if c.Mode != ModeLocal || c.Dev || c.Kubeconfig != "/home/x/kc" || c.UsersFile != "/tmp/users.json" || c.Context != "kind-x" {
					t.Fatalf("got %+v", c)
				}
				if c.ExecMaxLifetime != 4*time.Hour || c.MaxShellsPerUser != 8 || c.StreamRecheckInterval != time.Minute {
					t.Errorf("stream defaults: %v %d %v", c.ExecMaxLifetime, c.MaxShellsPerUser, c.StreamRecheckInterval)
				}
				if c.TOTPIssuer != "k9w" || c.SessionIdle != 30*time.Minute || c.SessionMax != 12*time.Hour || c.ExecIdleTimeout != 15*time.Minute {
					t.Fatalf("defaults %+v", c)
				}
				if strings.Join(c.Groups, ",") != "k9w:viewer,k9w:editor,k9w:super-admin" || c.InstallName != "local" || len(c.TrustedProxies) != 0 {
					t.Fatalf("groups %v proxies %v", c.Groups, c.TrustedProxies)
				}
			},
		},
		{
			name:    "data-dir is for a cluster, not local mode",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--data-dir=/var/lib/k9w", "--external-url", "http://127.0.0.1:8080"},
			wantErr: "--data-dir is for a cluster",
		},
		{
			name: "data-dir in a cluster, from the environment",
			args: []string{"--external-url", "https://k9w.example.com", "--listen", "0.0.0.0:8080"},
			env:  map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBERNETES_SERVICE_PORT": "443", "K9W_DATA_DIR": "/var/lib/k9w"},
			check: func(t *testing.T, c *Config) {
				if c.Mode != ModeInCluster || c.DataDir != "/var/lib/k9w" {
					t.Fatalf("got %+v", c)
				}
			},
		},
		{
			name:    "require-2fa=false refuses to start",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--require-2fa=false"},
			wantErr: "a second factor (TOTP or passkey) is mandatory",
		},
		{
			name:    "K9W_REQUIRE_2FA=false refuses to start",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"},
			env:     map[string]string{"K9W_REQUIRE_2FA": "false"},
			wantErr: "a second factor (TOTP or passkey) is mandatory",
		},
		{
			name:    "absolute timeout above 12h",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--session-absolute-timeout", "13h"},
			wantErr: "a login lasts at most 12h0m0s",
		},
		{
			name:    "idle above absolute",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--session-absolute-timeout", "4h", "--session-idle-timeout", "5h"},
			wantErr: "--session-idle-timeout <=",
		},
		{
			name: "idle follows a lowered absolute timeout",
			args: []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--session-absolute-timeout", "20m"},
			check: func(t *testing.T, c *Config) {
				if c.SessionIdle != 20*time.Minute || c.SessionMax != 20*time.Minute {
					t.Fatalf("idle %s max %s", c.SessionIdle, c.SessionMax)
				}
			},
		},
		{
			name: "issuer from the environment",
			args: []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"},
			env:  map[string]string{"K9W_TOTP_ISSUER": "Acme & Co"},
			check: func(t *testing.T, c *Config) {
				if c.TOTPIssuer != "Acme & Co" {
					t.Fatalf("issuer %q", c.TOTPIssuer)
				}
			},
		},
		{
			name:    "issuer with a colon",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--totp-issuer", "a:b"},
			wantErr: "totp-issuer",
		},
		{
			name:    "local mode needs users file",
			args:    []string{"--kubeconfig=/kc", "--external-url", "http://127.0.0.1:8080"},
			wantErr: "requires --users-file",
		},
		{
			name:    "local mode refuses http on a real host",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://k9w.example.com"},
			wantErr: "loopback",
		},
		{
			name:    "local mode needs external URL",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u"},
			wantErr: "external-url",
		},
		{
			name:    "dev and kubeconfig exclude each other",
			args:    []string{"--dev-kubeconfig", "--kubeconfig=/kc"},
			wantErr: "exclude",
		},
		{
			name:    "dev with users file",
			args:    []string{"--dev-kubeconfig", "--users-file=/u"},
			wantErr: "local mode",
		},
		{
			name:    "in-cluster needs external URL",
			env:     map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"},
			wantErr: "in-cluster mode requires --external-url",
		},
		{
			name: "in-cluster",
			args: []string{"--listen", "0.0.0.0:8080", "--trusted-proxies", "10.0.0.0/8, 192.168.1.7,fd00::/8",
				"--groups", "k9w:viewer,team:ops", "--require-2fa=true", "--totp-issuer", "Acme Corp", "--session-idle-timeout", "10m", "--exec-idle-timeout", "5m"},
			env: map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443", "K9W_EXTERNAL_URL": "https://k9w.example.com",
				"K9W_SESSION_ABSOLUTE_TIMEOUT": "8h"},
			check: func(t *testing.T, c *Config) {
				if c.Mode != ModeInCluster || c.Origin() != "https://k9w.example.com" || c.TOTPIssuer != "Acme Corp" {
					t.Fatalf("got %+v", c)
				}
				if fmt.Sprint(c.TrustedProxies) != "[10.0.0.0/8 192.168.1.7/32 fd00::/8]" || fmt.Sprint(c.Groups) != "[k9w:viewer team:ops]" {
					t.Fatalf("proxies %v groups %v", c.TrustedProxies, c.Groups)
				}
				if c.SessionIdle != 10*time.Minute || c.SessionMax != 8*time.Hour || c.ExecIdleTimeout != 5*time.Minute {
					t.Fatalf("timeouts %+v", c)
				}
			},
		},
		{
			name:    "in-cluster refuses users file",
			args:    []string{"--users-file=/u", "--external-url", "https://k9w.example.com"},
			env:     map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"},
			wantErr: "local mode",
		},
		{
			name:    "bad trusted proxy",
			args:    []string{"--dev-kubeconfig", "--trusted-proxies", "10.0.0.0/33"},
			wantErr: "trusted-proxies",
		},
		{
			name:    "trust everyone refused",
			args:    []string{"--dev-kubeconfig", "--trusted-proxies", "0.0.0.0/0"},
			wantErr: "trusted-proxies",
		},
		{
			name:    "two halves refused",
			args:    []string{"--dev-kubeconfig", "--trusted-proxies", "0.0.0.0/1,128.0.0.0/1"},
			wantErr: "trusted-proxies",
		},
		{
			name:    "many /8s refused",
			args:    []string{"--dev-kubeconfig", "--trusted-proxies", "10.0.0.0/8,11.0.0.0/8,12.0.0.0/8"},
			wantErr: "too many",
		},
		{
			name:    "wide IPv6 refused",
			args:    []string{"--dev-kubeconfig", "--trusted-proxies", "::/1,8000::/1"},
			wantErr: "trusted-proxies",
		},
		{
			name:    "system group refused",
			args:    []string{"--dev-kubeconfig", "--groups", "k9w:viewer,system:masters"},
			wantErr: "reserved",
		},
		{
			name:    "empty groups refused",
			args:    []string{"--dev-kubeconfig", "--groups", " , "},
			wantErr: "groups",
		},
		{
			name:    "idle longer than absolute",
			args:    []string{"--dev-kubeconfig", "--session-idle-timeout", "13h"},
			wantErr: "session timeouts",
		},
		{
			name:    "bad env duration",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_EXEC_IDLE_TIMEOUT": "soon"},
			wantErr: "invalid duration",
		},
		{
			name:    "exec idle timeout zero",
			args:    []string{"--dev-kubeconfig", "--exec-idle-timeout", "0s"},
			wantErr: "exec-idle-timeout",
		},
		{
			name:    "exec max lifetime above a day",
			args:    []string{"--dev-kubeconfig", "--exec-max-lifetime", "25h"},
			wantErr: "exec-max-lifetime",
		},
		{
			name:    "no shells per user",
			args:    []string{"--dev-kubeconfig", "--max-shells-per-user", "0"},
			wantErr: "max-shells-per-user",
		},
		{
			name:    "shells per user env not a number",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_MAX_SHELLS_PER_USER": "many"},
			wantErr: "invalid number",
		},
		{
			name:    "no terminals per user",
			args:    []string{"--dev-kubeconfig", "--terminal-max-sessions", "0"},
			wantErr: "terminal-max-sessions must be between 1 and 32",
		},
		{
			name:    "too many terminals per user",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_TERMINAL_MAX_SESSIONS": "33"},
			wantErr: "terminal-max-sessions must be between 1 and 32",
		},
		{
			name:    "terminal file limit below 1 MiB",
			args:    []string{"--dev-kubeconfig", "--terminal-file-max-bytes", "1048575"},
			wantErr: "terminal-file-max-bytes",
		},
		{
			name:    "terminal file limit above 100 MiB",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_TERMINAL_FILE_MAX_BYTES": "104857601"},
			wantErr: "terminal-file-max-bytes",
		},
		{
			name:    "terminal file limit not a number",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_TERMINAL_FILE_MAX_BYTES": "20MiB"},
			wantErr: "invalid number",
		},
		{
			name: "terminal limits",
			args: []string{"--dev-kubeconfig", "--terminal-max-sessions", "12"},
			env:  map[string]string{"K9W_TERMINAL_FILE_MAX_BYTES": "52428800", "K9W_MAX_SHELLS_PER_USER": "3"},
			check: func(t *testing.T, c *Config) {
				// The deprecated alias does not win over the new setting.
				if c.TerminalMaxSessions != 12 || c.TerminalFileMaxBytes != 50<<20 || c.Sources["terminal-max-sessions"] != "flag" || c.Sources["terminal-file-max-bytes"] != "env" {
					t.Errorf("terminal: %d %d %v", c.TerminalMaxSessions, c.TerminalFileMaxBytes, c.Sources)
				}
			},
		},
		{
			name: "terminal defaults and the old shell cap",
			args: []string{"--dev-kubeconfig", "--max-shells-per-user", "50"},
			check: func(t *testing.T, c *Config) {
				// Alone, the old cap applies, cut to the new maximum.
				if c.TerminalMaxSessions != 32 || c.TerminalFileMaxBytes != DefaultTerminalFileMaxBytes {
					t.Errorf("terminal: %d %d", c.TerminalMaxSessions, c.TerminalFileMaxBytes)
				}
			},
		},
		{
			name:    "stream recheck too often",
			args:    []string{"--dev-kubeconfig", "--stream-recheck-interval", "1s"},
			wantErr: "stream-recheck-interval",
		},
		{
			name: "stream limits",
			args: []string{"--dev-kubeconfig", "--exec-max-lifetime", "30m"},
			env:  map[string]string{"K9W_MAX_SHELLS_PER_USER": "3", "K9W_STREAM_RECHECK_INTERVAL": "15s"},
			check: func(t *testing.T, c *Config) {
				if c.ExecMaxLifetime != 30*time.Minute || c.MaxShellsPerUser != 3 || c.TerminalMaxSessions != 3 || c.StreamRecheckInterval != 15*time.Second {
					t.Errorf("limits: %v %d %v", c.ExecMaxLifetime, c.MaxShellsPerUser, c.StreamRecheckInterval)
				}
				if c.Sources["exec-max-lifetime"] != "flag" || c.Sources["max-shells-per-user"] != "env" {
					t.Errorf("sources: %v %v", c.Sources["exec-max-lifetime"], c.Sources["max-shells-per-user"])
				}
			},
		},
		{
			name: "dev defaults",
			args: []string{"--dev-kubeconfig"},
			check: func(t *testing.T, c *Config) {
				if !c.Dev || c.Kubeconfig != "" || c.Listen != DefaultListen {
					t.Fatalf("got %+v", c)
				}
				if c.Origin() != "http://127.0.0.1:8080" {
					t.Fatalf("origin %q", c.Origin())
				}
				if c.Features != DefaultFeatures() || c.MaxSubscriptions != 12 {
					t.Fatalf("features %+v max %d", c.Features, c.MaxSubscriptions)
				}
			},
		},
		{
			name: "dev with path",
			args: []string{"--dev-kubeconfig=/tmp/kc"},
			check: func(t *testing.T, c *Config) {
				if c.Kubeconfig != "/tmp/kc" {
					t.Fatalf("kubeconfig %q", c.Kubeconfig)
				}
			},
		},
		{
			name: "dev path with tilde",
			args: []string{"--dev-kubeconfig=~/kc"},
			env:  map[string]string{"HOME": "/home/x"},
			check: func(t *testing.T, c *Config) {
				if c.Kubeconfig != "/home/x/kc" {
					t.Fatalf("kubeconfig %q", c.Kubeconfig)
				}
			},
		},
		{
			name:    "dev path without equals is rejected",
			args:    []string{"--dev-kubeconfig", "/tmp/kc"},
			wantErr: "unexpected argument",
		},
		{
			name:    "dev refuses 0.0.0.0",
			args:    []string{"--dev-kubeconfig", "--listen", "0.0.0.0:8080"},
			wantErr: "refuses to listen",
		},
		{
			name:    "dev refuses env listen on all interfaces",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_LISTEN": ":8080"},
			wantErr: "refuses to listen",
		},
		{
			name:    "dev refuses non-loopback external URL",
			args:    []string{"--dev-kubeconfig", "--external-url", "https://evil.example.com"},
			wantErr: "loopback",
		},
		{
			name: "dev with vite origin",
			args: []string{"--dev-kubeconfig", "--external-url", "http://localhost:5173"},
			check: func(t *testing.T, c *Config) {
				if c.Origin() != "http://localhost:5173" {
					t.Fatalf("origin %q", c.Origin())
				}
			},
		},
		{
			name: "external URL default follows listen",
			args: []string{"--dev-kubeconfig", "--listen", "127.0.0.1:9999"},
			check: func(t *testing.T, c *Config) {
				if c.Origin() != "http://127.0.0.1:9999" {
					t.Fatalf("origin %q", c.Origin())
				}
			},
		},
		{
			name: "flag wins over env",
			args: []string{"--dev-kubeconfig", "--listen", "127.0.0.1:7000"},
			env:  map[string]string{"K9W_LISTEN": "0.0.0.0:1"},
			check: func(t *testing.T, c *Config) {
				if c.Listen != "127.0.0.1:7000" {
					t.Fatalf("listen %q", c.Listen)
				}
			},
		},
		{
			name: "exec can be enabled",
			args: []string{"--dev-kubeconfig", "--feature-exec"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.Exec || !c.Features.ReadOnly {
					t.Fatalf("features %+v", c.Features)
				}
			},
		},
		{
			name: "exec off by default",
			args: []string{"--dev-kubeconfig"},
			check: func(t *testing.T, c *Config) {
				if c.Features.Exec {
					t.Fatal("exec on by default")
				}
			},
		},
		{
			name: "port forward off by default",
			args: []string{"--dev-kubeconfig"},
			check: func(t *testing.T, c *Config) {
				if c.Features.PortForward || c.PortForwardOrigin != "" {
					t.Fatalf("features %+v, origin %q", c.Features, c.PortForwardOrigin)
				}
			},
		},
		{
			name: "port forward on its own origin",
			args: []string{"--dev-kubeconfig", "--feature-port-forward", "--port-forward-origin=http://LocalHost:8080/"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.PortForward || c.PortForwardOrigin != "http://localhost:8080" {
					t.Fatalf("features %+v, origin %q", c.Features, c.PortForwardOrigin)
				}
				if got := strings.Join(c.Features.Risky(), "; "); got != "port forwarding (--feature-port-forward)" {
					t.Fatalf("risky %q", got)
				}
			},
		},
		{
			name:    "port forward origin like the app's",
			args:    []string{"--dev-kubeconfig", "--feature-port-forward", "--port-forward-origin=http://127.0.0.1:8080"},
			wantErr: "another host or port",
		},
		{
			name:    "port forward origin with a path",
			args:    []string{"--dev-kubeconfig", "--port-forward-origin=http://localhost:8080/pf"},
			wantErr: "must not have a path",
		},
		{
			name:    "port forward origin over plain http",
			args:    []string{"--dev-kubeconfig", "--port-forward-origin=http://pf.example.com"},
			wantErr: "use https",
		},
		{
			name:    "port forward origin outside loopback in dev mode",
			args:    []string{"--dev-kubeconfig", "--port-forward-origin=https://pf.example.com"},
			wantErr: "loopback",
		},
		{
			name: "read-only off and secret reveal accepted",
			args: []string{"--dev-kubeconfig", "--read-only=false", "--feature-secret-reveal"},
			check: func(t *testing.T, c *Config) {
				if c.Features.ReadOnly || !c.Features.SecretReveal || c.Features.Exec {
					t.Fatalf("features %+v", c.Features)
				}
				if got := strings.Join(c.Features.Risky(), "; "); got != "write (--read-only=false); secret reveal (--feature-secret-reveal)" {
					t.Fatalf("risky %q", got)
				}
			},
		},
		{
			name: "write features from env",
			args: []string{"--dev-kubeconfig"},
			env:  map[string]string{"K9W_READ_ONLY": "false", "K9W_FEATURE_SECRET_REVEAL": "true"},
			check: func(t *testing.T, c *Config) {
				if c.Features.ReadOnly || !c.Features.SecretReveal {
					t.Fatalf("features %+v", c.Features)
				}
			},
		},
		{
			name: "defaults stay read-only",
			args: []string{"--dev-kubeconfig"},
			check: func(t *testing.T, c *Config) {
				if c.Features != DefaultFeatures() || len(c.Features.Risky()) != 0 {
					t.Fatalf("features %+v", c.Features)
				}
			},
		},
		{
			name:    "ai needs a config file",
			args:    []string{"--dev-kubeconfig", "--feature-ai"},
			wantErr: "--feature-ai requires --ai-config",
		},
		{
			name: "ai with accounts needs no config file",
			args: []string{"--kubeconfig=/k", "--users-file=/u/users.json", "--external-url=http://localhost:8080", "--feature-ai"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.AI || c.AIConfig != "" || c.Mode != ModeLocal {
					t.Fatalf("features %+v ai-config %q mode %s", c.Features, c.AIConfig, c.Mode)
				}
			},
		},
		{
			name:    "ai from env needs a config file",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_FEATURE_AI": "true"},
			wantErr: "--ai-config",
		},
		{
			name: "ai on with config",
			args: []string{"--dev-kubeconfig", "--feature-ai", "--ai-config=~/ai.yaml"},
			env:  map[string]string{"HOME": "/home/x"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.AI || c.AIConfig != "/home/x/ai.yaml" {
					t.Fatalf("features %+v ai-config %q", c.Features, c.AIConfig)
				}
				if got := strings.Join(c.Features.Risky(), "; "); !strings.Contains(got, "AI assistant (--feature-ai)") {
					t.Fatalf("risky %q", got)
				}
			},
		},
		{
			name: "ai from env",
			args: []string{"--dev-kubeconfig"},
			env:  map[string]string{"K9W_FEATURE_AI": "true", "K9W_AI_CONFIG": "/etc/k9w/ai.yaml"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.AI || c.AIConfig != "/etc/k9w/ai.yaml" {
					t.Fatalf("features %+v ai-config %q", c.Features, c.AIConfig)
				}
			},
		},
		{
			name: "ai config without the feature is ignored",
			args: []string{"--dev-kubeconfig", "--ai-config=/etc/k9w/ai.yaml"},
			check: func(t *testing.T, c *Config) {
				if c.Features.AI || len(c.Features.Risky()) != 0 {
					t.Fatalf("features %+v", c.Features)
				}
			},
		},
		{
			name: "clusters config flag expands home",
			args: []string{"--kubeconfig=/k", "--users-file=/u/users.json", "--external-url=http://localhost:8080", "--clusters-config=~/clusters.yaml"},
			env:  map[string]string{"HOME": "/home/x"},
			check: func(t *testing.T, c *Config) {
				if c.ClustersConfig != "/home/x/clusters.yaml" {
					t.Fatalf("clusters-config %q", c.ClustersConfig)
				}
			},
		},
		{
			name: "clusters config from env",
			args: []string{"--kubeconfig=/k", "--users-file=/u/users.json", "--external-url=http://localhost:8080"},
			env:  map[string]string{"K9W_CLUSTERS_CONFIG": "/etc/k9w/clusters/config.yaml"},
			check: func(t *testing.T, c *Config) {
				if c.ClustersConfig != "/etc/k9w/clusters/config.yaml" {
					t.Fatalf("clusters-config %q", c.ClustersConfig)
				}
			},
		},
		{
			name:    "clusters config refused in dev mode",
			args:    []string{"--dev-kubeconfig", "--clusters-config=/etc/k9w/clusters.yaml"},
			wantErr: "--clusters-config is not supported in dev mode",
		},
		{
			name: "metrics config from flag",
			args: []string{"--dev-kubeconfig", "--metrics-config=~/metrics.yaml"},
			env:  map[string]string{"HOME": "/home/x"},
			check: func(t *testing.T, c *Config) {
				if c.MetricsConfig != "/home/x/metrics.yaml" {
					t.Fatalf("metrics-config %q", c.MetricsConfig)
				}
			},
		},
		{
			name: "metrics config from env",
			args: []string{"--dev-kubeconfig"},
			env:  map[string]string{"K9W_METRICS_CONFIG": " /etc/k9w/metrics/config.yaml "},
			check: func(t *testing.T, c *Config) {
				if c.MetricsConfig != "/etc/k9w/metrics/config.yaml" {
					t.Fatalf("metrics-config %q", c.MetricsConfig)
				}
			},
		},
		{
			name: "port forward from env",
			args: []string{"--dev-kubeconfig"},
			env:  map[string]string{"K9W_FEATURE_PORT_FORWARD": "true", "K9W_PORT_FORWARD_ORIGIN": "http://[::1]:8080"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.PortForward || c.PortForwardOrigin != "http://[::1]:8080" {
					t.Fatalf("features %+v, origin %q", c.Features, c.PortForwardOrigin)
				}
			},
		},
		{
			name:    "bad env bool",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"K9W_READ_ONLY": "maybe"},
			wantErr: "invalid boolean",
		},
		{
			name:    "bad log level",
			args:    []string{"--dev-kubeconfig", "--log-level", "loud"},
			wantErr: "log-level",
		},
		{
			name: "timezone flag",
			args: []string{"--dev-kubeconfig", "--timezone", "Asia/Ho_Chi_Minh"},
			check: func(t *testing.T, c *Config) {
				if c.Timezone != "Asia/Ho_Chi_Minh" || c.Sources["timezone"] != "flag" {
					t.Fatalf("timezone = %q (%q)", c.Timezone, c.Sources["timezone"])
				}
			},
		},
		{
			name: "timezone env",
			args: []string{"--dev-kubeconfig"},
			env:  map[string]string{"K9W_TIMEZONE": "UTC"},
			check: func(t *testing.T, c *Config) {
				if c.Timezone != "UTC" || c.Sources["timezone"] != "env" {
					t.Fatalf("timezone = %q (%q)", c.Timezone, c.Sources["timezone"])
				}
			},
		},
		{
			name:    "bad timezone Local",
			args:    []string{"--dev-kubeconfig", "--timezone", "Local"},
			wantErr: "timezone",
		},
		{
			name:    "bad timezone unknown",
			args:    []string{"--dev-kubeconfig", "--timezone", "Mars/Olympus"},
			wantErr: "timezone",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Load(tt.args, env(tt.env), io.Discard)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tt.check(t, c)
		})
	}
}

func TestValidateRequiresMode(t *testing.T) {
	u, _ := ParseExternalURL("https://k9w.example.com")
	c := &Config{Listen: "0.0.0.0:8080", ExternalURL: u, Features: DefaultFeatures(), MaxSubscriptions: 8}
	if err := c.Validate(); !errors.Is(err, ErrNoMode) {
		t.Fatalf("err = %v", err)
	}
	c.Mode, c.Dev = ModeInCluster, true
	if err := c.Validate(); err == nil {
		t.Fatal("Dev flag with in-cluster mode accepted")
	}
}

func TestAICIDRFlags(t *testing.T) {
	base := []string{"--kubeconfig=/k", "--users-file=/tmp/u.json", "--external-url", "http://localhost:8080"}
	load := func(args []string, e map[string]string) (*Config, error) {
		return Load(append(append([]string{}, base...), args...), env(e), io.Discard)
	}
	c, err := load([]string{"--ai-allow-cidrs=10.1.0.0/16", "--ai-deny-cidrs=10.2.0.0/16,192.168.0.0/16"}, nil)
	if err != nil || len(c.AIAllowCIDRs) != 1 || len(c.AIDenyCIDRs) != 2 {
		t.Fatalf("%v %+v", err, c)
	}
	c, err = load(nil, map[string]string{"K9W_AI_DENY_CIDRS": "10.0.0.0/8"})
	if err != nil || len(c.AIDenyCIDRs) != 1 {
		t.Fatalf("env: %v %+v", err, c)
	}
	if _, err := load([]string{"--ai-deny-cidrs=nonsense"}, nil); err == nil || !strings.Contains(err.Error(), "--ai-deny-cidrs") {
		t.Fatalf("%v", err)
	}
	if _, err := load([]string{"--ai-allow-cidrs=nonsense"}, nil); err == nil || !strings.Contains(err.Error(), "--ai-allow-cidrs") {
		t.Fatalf("%v", err)
	}
}

func TestVolumeStatsFlags(t *testing.T) {
	base := []string{"--kubeconfig=/k", "--users-file=/tmp/u.json", "--external-url", "http://localhost:8080"}
	load := func(args []string, e map[string]string) (*Config, error) {
		return Load(append(append([]string{}, base...), args...), env(e), io.Discard)
	}
	c, err := load(nil, nil)
	if err != nil || c.VolumeStats.Enabled || c.VolumeStats.Port != 10250 || c.VolumeStats.Interval != time.Minute {
		t.Fatalf("defaults: %v %+v", err, c.VolumeStats)
	}
	c, err = load([]string{"--volume-stats", "--volume-stats-interval=30s", "--volume-stats-token-file=/t", "--volume-stats-insecure-skip-tls-verify"}, nil)
	if err != nil || !c.VolumeStats.Enabled || !c.VolumeStats.InsecureSkipTLSVerify || c.VolumeStats.Interval != 30*time.Second {
		t.Fatalf("flags: %v %+v", err, c.VolumeStats)
	}
	c, err = load(nil, map[string]string{"K9W_VOLUME_STATS": "true", "K9W_VOLUME_STATS_PORT": "10255", "K9W_VOLUME_STATS_CA_FILE": "/ca"})
	if err != nil || !c.VolumeStats.Enabled || c.VolumeStats.Port != 10255 || c.VolumeStats.CAFile != "/ca" || c.Sources["volume-stats"] != "env" {
		t.Fatalf("env: %v %+v", err, c.VolumeStats)
	}
	for name, args := range map[string][]string{
		// The kubeconfig credentials never go over an unverified connection.
		"insecure without a dedicated token": {"--volume-stats", "--volume-stats-insecure-skip-tls-verify"},
		"insecure with a CA file":            {"--volume-stats", "--volume-stats-insecure-skip-tls-verify", "--volume-stats-token-file=/t", "--volume-stats-ca-file=/ca"},
		"token file and service account":     {"--volume-stats", "--volume-stats-token-file=/t", "--volume-stats-service-account=sa"},
		"service account outside a cluster":  {"--volume-stats", "--volume-stats-service-account=sa"},
		"interval too short":                 {"--volume-stats", "--volume-stats-interval=1s"},
		"bad port":                           {"--volume-stats", "--volume-stats-port=70000"},
	} {
		if _, err := load(args, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Off: nothing is checked, the settings stay inert.
	if _, err := load([]string{"--volume-stats-insecure-skip-tls-verify"}, nil); err != nil {
		t.Errorf("settings of a disabled feature rejected: %v", err)
	}
	if _, err := load(nil, map[string]string{"K9W_VOLUME_STATS": "maybe"}); err == nil {
		t.Error("bad boolean accepted")
	}
	// In a cluster the service account is accepted; insecure with it too.
	cc := &Config{Mode: ModeInCluster, VolumeStats: VolumeStats{Enabled: true, Port: 10250, Interval: time.Minute, ServiceAccount: "k9w-volstats", InsecureSkipTLSVerify: true}}
	// In a cluster k9w's own (impersonating) token is never the fallback.
	own := VolumeStats{Enabled: true, Port: 10250, Interval: time.Minute}
	if err := own.validate(ModeInCluster); err == nil {
		t.Error("in-cluster without a dedicated token accepted")
	}
	if err := cc.VolumeStats.validate(cc.Mode); err != nil {
		t.Errorf("in-cluster service account: %v", err)
	}
}

func TestParseGroupsRefusesNamespaceRoleGroups(t *testing.T) {
	if _, err := ParseGroups("k9w:viewer,k9w:ns:a:admin"); err == nil {
		t.Fatal("accepted")
	}
}

func TestCheckTrustedProxies(t *testing.T) {
	for _, ok := range []string{
		"10.0.0.0/8,172.16.0.0/12,192.168.0.0/16",
		"fc00::/7",
		"10.0.0.0/8,fc00::/7,127.0.0.1",
		"",
	} {
		ps, err := ParseCIDRs(ok)
		if err == nil {
			err = CheckTrustedProxies(ps)
		}
		if err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"0.0.0.0/1,128.0.0.0/1", "8.0.0.0/7", "::/6", "10.0.0.0/8,11.0.0.0/8,12.0.0.0/8"} {
		ps, err := ParseCIDRs(bad)
		if err == nil {
			err = CheckTrustedProxies(ps)
		}
		if err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// assess-1 authz-10: kubeadm's groups are reserved like system: ones.
func TestParseGroupsRefusesKubeadmGroups(t *testing.T) {
	if _, err := ParseGroups("k9w:viewer,kubeadm:cluster-admins"); err == nil {
		t.Fatal("accepted")
	}
}

// assess-1 authz-1: the install name names the impersonated user.
func TestInstallName(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		v    string
		mode Mode
		env  map[string]string
		want string
	}{
		{"", ModeLocal, nil, "local"},
		{"", ModeInCluster, map[string]string{"POD_NAMESPACE": "k9w-prod"}, "k9w-prod"},
		{" team.a ", ModeLocal, nil, "team.a"},
	} {
		got, err := InstallName(c.v, c.mode, env(c.env))
		if err != nil || got != c.want {
			t.Errorf("%q %s: %q %v", c.v, c.mode, got, err)
		}
	}
	for _, bad := range []string{"A", "a_b", "a..b", ".a", strings.Repeat("a", 64), "k9w:x"} {
		if _, err := InstallName(bad, ModeLocal, env(nil)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestStateTimeouts(t *testing.T) {
	overrides := map[string]string{"K9W_STATE_READ_TIMEOUT": "45s", "K9W_STATE_UNREADABLE_AFTER": "3m"}
	for _, tc := range []struct {
		name        string
		env         map[string]string
		flags       []string
		read, after time.Duration
		wantErr     string
	}{
		{"defaults", nil, nil, 20 * time.Second, 2 * time.Minute, ""},
		{"environment", overrides, nil, 45 * time.Second, 3 * time.Minute, ""},
		{"flags override environment", overrides, []string{"--state-read-timeout=5s", "--state-unreadable-after=30s"}, 5 * time.Second, 30 * time.Second, ""},
		{"upper bounds", nil, []string{"--state-read-timeout=2m", "--state-unreadable-after=15m"}, 2 * time.Minute, 15 * time.Minute, ""},
		{"equal", nil, []string{"--state-read-timeout=120s"}, 2 * time.Minute, 2 * time.Minute, ""},
		{"invalid read", map[string]string{"K9W_STATE_READ_TIMEOUT": "slow"}, nil, 0, 0, "K9W_STATE_READ_TIMEOUT: invalid duration"},
		{"invalid window", map[string]string{"K9W_STATE_UNREADABLE_AFTER": "later"}, nil, 0, 0, "K9W_STATE_UNREADABLE_AFTER: invalid duration"},
		{"short read", nil, []string{"--state-read-timeout=4999ms"}, 0, 0, "--state-read-timeout must be between 5s and 2m"},
		{"long read", nil, []string{"--state-read-timeout=2m1s"}, 0, 0, "--state-read-timeout must be between 5s and 2m"},
		{"short window", nil, []string{"--state-unreadable-after=29s"}, 0, 0, "--state-unreadable-after must be between 30s and 15m"},
		{"long window", nil, []string{"--state-unreadable-after=15m1s"}, 0, 0, "--state-unreadable-after must be between 30s and 15m"},
		{"window below read", overrides, []string{"--state-unreadable-after=44s"}, 0, 0, "--state-unreadable-after must be at least --state-read-timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(append([]string{"--dev-kubeconfig"}, tc.flags...), env(tc.env), io.Discard)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.StateReadTimeout != tc.read || cfg.StateUnreadableAfter != tc.after {
				t.Fatalf("got %s/%s, want %s/%s", cfg.StateReadTimeout, cfg.StateUnreadableAfter, tc.read, tc.after)
			}
		})
	}
}
