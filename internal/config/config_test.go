package config

import (
	"errors"
	"io"
	"strings"
	"testing"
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
		{"https://example.com/w9s", ""},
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

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
		check   func(*testing.T, *Config)
	}{
		{
			name:    "no dev mode refuses to start",
			args:    nil,
			wantErr: "requires authentication",
		},
		{
			name:    "no dev mode even with external URL",
			args:    []string{"--external-url", "https://w9s.example.com", "--listen", "0.0.0.0:8080"},
			wantErr: "requires authentication",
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
			name:    "unsafe feature rejected",
			args:    []string{"--dev-kubeconfig", "--feature-exec"},
			wantErr: "not available",
		},
		{
			name:    "read-only off rejected",
			args:    []string{"--dev-kubeconfig", "--read-only=false"},
			wantErr: "read-only=false",
		},
		{
			name:    "unsafe feature from env rejected",
			args:    []string{"--dev-kubeconfig"},
			env:     map[string]string{"W9S_FEATURE_SECRET_REVEAL": "true"},
			wantErr: "secret-reveal",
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

func TestValidateRequiresDev(t *testing.T) {
	u, _ := ParseExternalURL("https://w9s.example.com")
	c := &Config{Listen: "0.0.0.0:8080", ExternalURL: u, Features: DefaultFeatures(), MaxSubscriptions: 8}
	if err := c.Validate(); !errors.Is(err, ErrInClusterNeedsAuth) {
		t.Fatalf("err = %v", err)
	}
}
