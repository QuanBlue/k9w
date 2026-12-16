package config

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func TestParseAccessNamespaces(t *testing.T) {
	cases := []struct {
		in      string
		want    []string
		wantErr bool
	}{
		{in: "", want: nil},
		{in: " , , ", want: nil},
		{in: "default,dms-helpcenter,dms4,dms4-report,kafka-kraft", want: []string{"default", "dms-helpcenter", "dms4", "dms4-report", "kafka-kraft"}},
		{in: " team-a , team-b , team-a ", want: []string{"team-a", "team-b"}},
		{in: "Bad_NS", wantErr: true},
		{in: "-leading", wantErr: true},
		{in: "trailing-", wantErr: true},
		{in: strings.Repeat("a", 64), wantErr: true},
	}
	for _, tc := range cases {
		got, err := ParseAccessNamespaces(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseAccessNamespaces(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && !slices.Equal(got, tc.want) {
			t.Errorf("ParseAccessNamespaces(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestLoadAccessNamespacesEnvAndFlag(t *testing.T) {
	env := map[string]string{
		"KUBERNETES_SERVICE_HOST": "10.96.0.1",
		"KUBERNETES_SERVICE_PORT": "443",
		"K9W_EXTERNAL_URL":        "https://k9w.example.com",
		"K9W_ACCESS_NAMESPACES":   "default,dms4,kafka-kraft",
	}
	getenv := func(k string) string { return env[k] }

	cfg, err := Load(nil, getenv, io.Discard)
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if !slices.Equal(cfg.AccessNamespaces, []string{"default", "dms4", "kafka-kraft"}) {
		t.Fatalf("AccessNamespaces = %v, want [default dms4 kafka-kraft]", cfg.AccessNamespaces)
	}
	if cfg.Sources["access-namespaces"] != "env" {
		t.Fatalf("source = %q, want env", cfg.Sources["access-namespaces"])
	}

	// Flag overrides env.
	cfg2, err := Load([]string{"--access-namespaces=alpha,beta"}, getenv, io.Discard)
	if err != nil {
		t.Fatalf("Load flag: %v", err)
	}
	if !slices.Equal(cfg2.AccessNamespaces, []string{"alpha", "beta"}) {
		t.Fatalf("flag AccessNamespaces = %v, want [alpha beta]", cfg2.AccessNamespaces)
	}
	if cfg2.Sources["access-namespaces"] != "flag" {
		t.Fatalf("source = %q, want flag", cfg2.Sources["access-namespaces"])
	}

	// Empty env leaves AccessNamespaces empty without error.
	env["K9W_ACCESS_NAMESPACES"] = ""
	cfg3, err := Load(nil, getenv, io.Discard)
	if err != nil {
		t.Fatalf("Load empty: %v", err)
	}
	if len(cfg3.AccessNamespaces) != 0 {
		t.Fatalf("empty AccessNamespaces = %v, want empty", cfg3.AccessNamespaces)
	}

	// Invalid namespace fails Load.
	if _, err := Load([]string{"--access-namespaces=NotValid"}, getenv, io.Discard); err == nil {
		t.Fatal("expected error for invalid --access-namespaces")
	}
}
