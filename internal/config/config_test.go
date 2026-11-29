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
		{"https://W9S.Example.COM", "https://w9s.example.com"},
		{"https://w9s.example.com:443", "https://w9s.example.com"},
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
		{"https://w9s.a.com", "", true},
		{"https://w9s.a.com/", "", true},
		{"https://admin.a.com/w9s", "/w9s", true},
		{"https://admin.a.com/w9s/", "/w9s", true},
		{"https://admin.a.com/a/w9s", "/a/w9s", true},
		{"https://admin.a.com/m/w9s/", "/m/w9s", true},
		{"https://admin.a.com/A-z_0.9~x", "/A-z_0.9~x", true},
		{"https://admin.a.com/..w9s", "/..w9s", true},
		{"http://127.0.0.1:8084/a/w9s", "/a/w9s", true},
		{"https://a.com" + long, long, true},
		{"https://a.com" + long + "b", "", false},
		{"https://a.com//", "", false},
		{"https://a.com//w9s", "", false},
		{"https://a.com/a//w9s", "", false},
		{"https://a.com/w9s//", "", false},
		{"https://a.com/.", "", false},
		{"https://a.com/..", "", false},
		{"https://a.com/a/../w9s", "", false},
		{"https://a.com/a/./w9s", "", false},
		{"https://a.com/w9s/..", "", false},
		{"https://a.com/w9s%2Fx", "", false},
		{"https://a.com/w9s%2fx", "", false},
		{"https://a.com/%2e%2e", "", false},
		{"https://a.com/%77%39%73", "", false},
		{"https://a.com/w%209s", "", false},
		{"https://a.com/w9s?", "", false},
		{"https://a.com/w9s?x=1", "", false},
		{"https://a.com/w9s#", "", false},
		{"https://a.com/w9s#x", "", false},
		{"https://a.com/w9s;x", "", false},
		{"https://a.com/w9s:x", "", false},
		{"https://a.com/w9s@x", "", false},
		{"https://a.com/w9s+x", "", false},
		{"https://a.com/w\\9s", "", false},
		{"https://a.com/w9s x", "", false},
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
	c, err := Load([]string{"--dev-kubeconfig", "--listen", "127.0.0.1:8084", "--external-url", "http://127.0.0.1:8084/a/w9s/"}, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.BasePath != "/a/w9s" || c.Origin() != "http://127.0.0.1:8084" || c.AppURL() != "http://127.0.0.1:8084/a/w9s/" {
		t.Fatalf("base %q origin %q app %q", c.BasePath, c.Origin(), c.AppURL())
	}
	c, err = Load([]string{"--kubeconfig=/k", "--users-file=/tmp/u.json"}, env(map[string]string{"W9S_EXTERNAL_URL": "https://admin.a.com/m/w9s"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.BasePath != "/m/w9s" || c.Origin() != "https://admin.a.com" {
		t.Fatalf("env: base %q origin %q", c.BasePath, c.Origin())
	}
	c, err = Load([]string{"--dev-kubeconfig"}, env(nil), io.Discard)
	if err != nil || c.BasePath != "" {
		t.Fatalf("dev default: %v %q", err, c.BasePath)
	}
	// Dev mode keeps the loopback rule with a path.
	if _, err := Load([]string{"--dev-kubeconfig", "--external-url", "http://evil.example.com/a/w9s"}, env(nil), io.Discard); err == nil {
		t.Fatal("dev mode accepted a non-loopback external URL")
	}
	if _, err := Load([]string{"--dev-kubeconfig", "--external-url", "http://127.0.0.1:8080/a/../w9s"}, env(nil), io.Discard); err == nil {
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
			args:    []string{"--external-url", "https://w9s.example.com", "--listen", "0.0.0.0:8080"},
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
				if !c.Require2FA || c.SessionIdle != 30*time.Minute || c.SessionMax != 12*time.Hour || c.ExecIdleTimeout != 15*time.Minute {
					t.Fatalf("defaults %+v", c)
				}
				if strings.Join(c.Groups, ",") != "w9s:viewer,w9s:editor,w9s:admin" || len(c.TrustedProxies) != 0 {
					t.Fatalf("groups %v proxies %v", c.Groups, c.TrustedProxies)
				}
			},
		},
		{
			name:    "local mode needs users file",
			args:    []string{"--kubeconfig=/kc", "--external-url", "http://127.0.0.1:8080"},
			wantErr: "requires --users-file",
		},
		{
			name:    "local mode refuses http on a real host",
			args:    []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://w9s.example.com"},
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
				"--groups", "w9s:viewer,team:ops", "--require-2fa=false", "--session-idle-timeout", "10m", "--exec-idle-timeout", "5m"},
			env: map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443", "W9S_EXTERNAL_URL": "https://w9s.example.com",
				"W9S_SESSION_ABSOLUTE_TIMEOUT": "8h"},
			check: func(t *testing.T, c *Config) {
				if c.Mode != ModeInCluster || c.Origin() != "https://w9s.example.com" || c.Require2FA {
					t.Fatalf("got %+v", c)
				}
				if fmt.Sprint(c.TrustedProxies) != "[10.0.0.0/8 192.168.1.7/32 fd00::/8]" || fmt.Sprint(c.Groups) != "[w9s:viewer team:ops]" {
					t.Fatalf("proxies %v groups %v", c.TrustedProxies, c.Groups)
				}
				if c.SessionIdle != 10*time.Minute || c.SessionMax != 8*time.Hour || c.ExecIdleTimeout != 5*time.Minute {
					t.Fatalf("timeouts %+v", c)
				}
			},
		},
		{
			name:    "in-cluster refuses users file",
			args:    []string{"--users-file=/u", "--external-url", "https://w9s.example.com"},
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
			name:    "system group refused",
			args:    []string{"--dev-kubeconfig", "--groups", "w9s:viewer,system:masters"},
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
			env:     map[string]string{"W9S_EXEC_IDLE_TIMEOUT": "soon"},
			wantErr: "invalid duration",
		},
		{
			name:    "exec idle timeout zero",
			args:    []string{"--dev-kubeconfig", "--exec-idle-timeout", "0s"},
			wantErr: "exec-idle-timeout",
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
				if c.Features != DefaultFeatures() || c.MaxSubscriptions != 8 {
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
			env:     map[string]string{"W9S_LISTEN": ":8080"},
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
			env:  map[string]string{"W9S_LISTEN": "0.0.0.0:1"},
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
			name:    "unsafe feature rejected",
			args:    []string{"--dev-kubeconfig", "--feature-port-forward"},
			wantErr: "not available",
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
			env:  map[string]string{"W9S_READ_ONLY": "false", "W9S_FEATURE_SECRET_REVEAL": "true"},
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
			name:    "ai from env needs a config file",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"W9S_FEATURE_AI": "true"},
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
			env:  map[string]string{"W9S_FEATURE_AI": "true", "W9S_AI_CONFIG": "/etc/w9s/ai.yaml"},
			check: func(t *testing.T, c *Config) {
				if !c.Features.AI || c.AIConfig != "/etc/w9s/ai.yaml" {
					t.Fatalf("features %+v ai-config %q", c.Features, c.AIConfig)
				}
			},
		},
		{
			name: "ai config without the feature is ignored",
			args: []string{"--dev-kubeconfig", "--ai-config=/etc/w9s/ai.yaml"},
			check: func(t *testing.T, c *Config) {
				if c.Features.AI || len(c.Features.Risky()) != 0 {
					t.Fatalf("features %+v", c.Features)
				}
			},
		},
		{
			name:    "port forward from env rejected",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"W9S_FEATURE_PORT_FORWARD": "true"},
			wantErr: "port-forward",
		},
		{
			name:    "bad env bool",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"W9S_READ_ONLY": "maybe"},
			wantErr: "invalid boolean",
		},
		{
			name:    "bad log level",
			args:    []string{"--dev-kubeconfig", "--log-level", "loud"},
			wantErr: "log-level",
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
	u, _ := ParseExternalURL("https://w9s.example.com")
	c := &Config{Listen: "0.0.0.0:8080", ExternalURL: u, Features: DefaultFeatures(), MaxSubscriptions: 8}
	if err := c.Validate(); !errors.Is(err, ErrNoMode) {
		t.Fatalf("err = %v", err)
	}
	c.Mode, c.Dev = ModeInCluster, true
	if err := c.Validate(); err == nil {
		t.Fatal("Dev flag with in-cluster mode accepted")
	}
}
