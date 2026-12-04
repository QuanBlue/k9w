package objstore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func jwt(t *testing.T, claims map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return []byte("eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln\n")
}

func TestCheckTokenAudience(t *testing.T) {
	const iss = "https://oidc.eks.eu-west-1.amazonaws.com/id/ABC"
	api := jwt(t, map[string]any{"iss": iss, "aud": []string{"https://kubernetes.default.svc", "vault-like.example"}})
	for _, tc := range []struct {
		aud      any
		declared []string
		ok       bool
	}{
		{"sts.amazonaws.com", nil, true},
		{[]string{"minio"}, nil, true},
		{nil, nil, false},
		{"", nil, false},
		{[]string{}, nil, false},
		{"api", nil, false},
		{"k3s", nil, false},
		{"https://kubernetes.default.svc", nil, false},
		{"HTTPS://Kubernetes.Default.SVC.cluster.local/", nil, false},
		{"https://container.googleapis.com/v1/projects/p/locations/l/clusters/c", nil, false},
		{iss, nil, false},
		{iss + "/", nil, false},
		// Shared with the pod's own token.
		{"vault-like.example", nil, false},
		{[]string{"sts.amazonaws.com", "api"}, nil, false},
		// The operator's --api-audiences.
		{"my-api", []string{"other", "my-api"}, false},
		{"my-api", nil, true},
	} {
		claims := map[string]any{"iss": iss}
		if tc.aud != nil {
			claims["aud"] = tc.aud
		}
		tok := jwt(t, claims)
		err := CheckTokenAudience(tok, api, tc.declared)
		if (err == nil) != tc.ok {
			t.Errorf("aud %v declared %v: %v", tc.aud, tc.declared, err)
		}
		if err != nil && strings.Contains(err.Error(), "eyJ") {
			t.Errorf("the error holds the token: %v", err)
		}
	}
	if err := CheckTokenAudience([]byte("opaque-token"), api, nil); err != nil {
		t.Errorf("not a JWT: %v", err)
	}
}

// The exchange never sends a token the API server accepts.
func TestWebIdentityKeepsAPITokensHome(t *testing.T) {
	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the token reached STS")
	}))
	defer sts.Close()
	dir := t.TempDir()
	tok := filepath.Join(dir, "token")
	if err := os.WriteFile(tok, jwt(t, map[string]any{"aud": "my-api"}), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &WebIdentity{RoleARN: "arn:aws:iam::123456789012:role/r", TokenFile: tok, STSEndpoint: sts.URL, AllowLoopbackHTTP: true, APIAudiences: []string{"my-api"}}
	if _, err := w.Retrieve(context.Background()); err == nil || !strings.Contains(err.Error(), "audience") {
		t.Fatalf("Retrieve: %v", err)
	}
}
