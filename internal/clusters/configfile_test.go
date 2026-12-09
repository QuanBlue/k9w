package clusters

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func selfSignedClientPair(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "k9w-remote"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kd, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}))
	return certPEM, keyPEM
}

func sampleKubeconfigYAML(server, token string) string {
	return "apiVersion: v1\nkind: Config\ncurrent-context: prod\nclusters:\n- name: c\n  cluster:\n    server: " + server + "\ncontexts:\n- name: prod\n  context:\n    cluster: c\n    user: u\nusers:\n- name: u\n  user:\n    token: " + token + "\n"
}

func TestParseAndLoadConfigFile(t *testing.T) {
	dir := t.TempDir()
	api := newFakeAPI(t, true)
	certPEM, keyPEM := selfSignedClientPair(t)

	kcPath := filepath.Join(dir, "prod.kubeconfig")
	tokPath := filepath.Join(dir, "stg.token")
	caPath := filepath.Join(dir, "stg.ca")
	ccPath := filepath.Join(dir, "dev.crt")
	ckPath := filepath.Join(dir, "dev.key")

	if err := os.WriteFile(kcPath, []byte("\n"+sampleKubeconfigYAML("https://prod.example.com:6443", "tok-prod")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokPath, []byte("  tok-stg-newline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caPath, []byte(api.ca()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ccPath, []byte(certPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ckPath, []byte(keyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	cfgYAML := `clusters:
  - id: prod
    displayName: Production EU
    label: PROD
    color: red
    kubeconfigFile: ` + kcPath + `
    access:
      - subject: group
        name: k9w:viewer
        role: viewer
        namespaces: [app, web]
  - id: staging
    displayName: Staging
    label: STG
    color: blue
    server: https://staging.example.com:6443
    tokenFile: ` + tokPath + `
    caFile: ` + caPath + `
    access:
      - subject: user
        name: alice
        role: editor
        namespaces: [staging]
  - id: dev
    server: https://dev.example.com:6443
    clientCertFile: ` + ccPath + `
    clientKeyFile: ` + ckPath + `
  - id: inline-kc
    displayName: Inline KC
    kubeconfig: |
      ` + strings.ReplaceAll(strings.TrimSpace(sampleKubeconfigYAML("https://inline.example.com:6443", "tok-inline")), "\n", "\n      ") + `
`
	cfgPath := filepath.Join(dir, "clusters.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	list, err := LoadConfigFile(cfgPath, kube.DefaultGroups)
	if err != nil {
		t.Fatalf("LoadConfigFile: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("len = %d, want 4", len(list))
	}
	if list[0].Stored.ID != "prod" || list[0].Stored.DisplayName != "Production EU" || !list[0].Stored.Creds.FromKubeconfig || list[0].Stored.Creds.Token != "tok-prod" {
		t.Fatalf("prod = %+v", list[0].Stored)
	}
	if list[0].Look != (Look{Label: "PROD", Color: "red"}) {
		t.Fatalf("prod look = %+v", list[0].Look)
	}
	if list[0].Stored.RBACApplied != AppliedBaseline {
		t.Fatalf("RBACApplied = %q, want %q", list[0].Stored.RBACApplied, AppliedBaseline)
	}
	if list[1].Stored.Creds.Token != "tok-stg-newline" || list[1].Stored.Creds.Fingerprint() == "" {
		t.Fatalf("staging creds not resolved/trimmed: token=%q fp=%q", list[1].Stored.Creds.Token, list[1].Stored.Creds.Fingerprint())
	}
	if list[2].Stored.DisplayName != "dev" || list[2].Stored.Creds.AuthKind() != AuthClientCert {
		t.Fatalf("dev = %+v", list[2].Stored)
	}
	if list[3].Stored.Creds.Token != "tok-inline" {
		t.Fatalf("inline-kc = %+v", list[3].Stored)
	}
}

func TestParseConfigErrors(t *testing.T) {
	dir := t.TempDir()
	emptyFile := filepath.Join(dir, "empty")
	if err := os.WriteFile(emptyFile, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(dir, "big")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("a"), maxTokenBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}

	kc := strings.ReplaceAll(strings.TrimSpace(sampleKubeconfigYAML("https://x.example.com:6443", "t")), "\n", "\n      ")
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "default id forbidden",
			yaml: "clusters:\n  - id: default\n    server: https://x:6443\n    token: t\n",
			want: "reserved",
		},
		{
			name: "duplicate id",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    token: t\n  - id: prod\n    server: https://y:6443\n    token: t\n",
			want: "duplicate cluster id",
		},
		{
			name: "duplicate displayName",
			yaml: "clusters:\n  - id: prod1\n    displayName: Prod\n    server: https://x:6443\n    token: t\n  - id: prod2\n    displayName: prod\n    server: https://y:6443\n    token: t\n",
			want: "displayName conflicts",
		},
		{
			name: "unknown field",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    token: t\n    extraThing: 1\n",
			want: "unknown field",
		},
		{
			name: "token and tokenFile",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    token: secret-val\n    tokenFile: " + emptyFile + "\n",
			want: "not both",
		},
		{
			name: "kubeconfig and server",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    kubeconfig: |\n      " + kc + "\n",
			want: "not both",
		},
		{
			name: "missing file",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    tokenFile: " + filepath.Join(dir, "missing") + "\n",
			want: "cannot open",
		},
		{
			name: "empty secret file",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    tokenFile: " + emptyFile + "\n",
			want: "empty",
		},
		{
			name: "oversized token file",
			yaml: "clusters:\n  - id: prod\n    server: https://x:6443\n    tokenFile: " + bigFile + "\n",
			want: "larger than",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseConfig([]byte(tc.yaml), kube.DefaultGroups, time.Now())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseConfig error = %v, want substring %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret-val") {
				t.Fatalf("error leaked secret: %v", err)
			}
		})
	}
}

func TestRegistryManagedClusters(t *testing.T) {
	ctx := context.Background()
	apiStatic := newFakeAPI(t, true)
	apiWeb := newFakeAPI(t, true)

	// Works even when store == nil.
	rNoStore := New(newPrimary(t), nil, Options{
		Net:     &NetPolicy{AllowLoopback: true},
		HomeTLS: func(context.Context) *HomeTLS { return otherCA(t) },
	})
	scYAML := `clusters:
  - id: prod
    displayName: Production Static
    label: PROD
    color: green
    server: ` + apiStatic.srv.URL + `
    token: static-tok
    caData: |
      ` + strings.ReplaceAll(strings.TrimSpace(apiStatic.ca()), "\n", "\n      ") + `
    access:
      - subject: user
        name: alice
        role: viewer
        namespaces: [app]
`
	staticList, err := ParseConfig([]byte(scYAML), kube.DefaultGroups, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	rNoStore.SetStatic(staticList)
	if err := rNoStore.Load(ctx); err != nil {
		t.Fatalf("Load without store: %v", err)
	}
	if a, err := rNoStore.AdminGet("prod"); err != nil || !a.Managed || a.Label != "PROD" || a.Color != "green" {
		t.Fatalf("AdminGet(prod) = %+v, err=%v", a, err)
	}

	// Store with a stored cluster sharing id "prod" AND another cluster "web".
	b := store.NewMemoryBackend()
	r, _ := newRegistry(t, b, Options{})
	if _, err := r.Add(ctx, Spec{
		ID: "prod", DisplayName: "Production Old Store", Server: apiWeb.srv.URL, CAData: apiWeb.ca(), Token: "stored-tok",
		Label: new("OLD"), Color: new("blue"),
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Add(ctx, Spec{
		ID: "web", DisplayName: "Web Cluster", Server: apiWeb.srv.URL, CAData: apiWeb.ca(), Token: "web-tok",
	}, false); err != nil {
		t.Fatal(err)
	}

	// Second registry sharing the same backend simulates restart with --clusters-config.
	r2, _ := newRegistry(t, b, Options{MaxStale: time.Minute})
	r2.SetStatic(staticList)
	if err := r2.Load(ctx); err != nil {
		t.Fatalf("Load with store: %v", err)
	}

	// Static wins over stored "prod", while stored "web" remains editable.
	prod, err := r2.AdminGet("prod")
	if err != nil || !prod.Managed || prod.DisplayName != "Production Static" || prod.Server != apiStatic.srv.URL || prod.Label != "PROD" || prod.Color != "green" {
		t.Fatalf("managed prod = %+v, err=%v", prod, err)
	}
	web, err := r2.AdminGet("web")
	if err != nil || web.Managed {
		t.Fatalf("web = %+v, err=%v", web, err)
	}

	// Stored look.<id> must not overwrite managed cluster look on Reload.
	if err := r2.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	prodAfter, _ := r2.AdminGet("prod")
	if prodAfter.Label != "PROD" || prodAfter.Color != "green" {
		t.Fatalf("look overwritten after Reload: %+v", prodAfter)
	}

	// Mutations on managed cluster fail with ErrManaged.
	if _, err := r2.Update(ctx, "prod", Spec{DisplayName: "X"}, false); !errors.Is(err, ErrManaged) {
		t.Fatalf("Update err = %v, want ErrManaged", err)
	}
	if err := r2.Remove(ctx, "prod"); !errors.Is(err, ErrManaged) {
		t.Fatalf("Remove err = %v, want ErrManaged", err)
	}
	if _, err := r2.SetLook(ctx, "prod", Spec{Label: new("X")}); !errors.Is(err, ErrManaged) {
		t.Fatalf("SetLook err = %v, want ErrManaged", err)
	}
	if _, err := r2.SetAccess(ctx, "prod", nil); !errors.Is(err, ErrManaged) {
		t.Fatalf("SetAccess err = %v, want ErrManaged", err)
	}
	if _, err := r2.AddRow(ctx, "prod", AccessEntry{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"default"}}, false); !errors.Is(err, ErrManaged) {
		t.Fatalf("AddRow err = %v, want ErrManaged", err)
	}
	if _, err := r2.MarkApplied(ctx, "prod"); !errors.Is(err, ErrManaged) {
		t.Fatalf("MarkApplied err = %v, want ErrManaged", err)
	}
	if _, err := r2.Add(ctx, Spec{ID: "prod", Server: apiWeb.srv.URL, CAData: apiWeb.ca(), Token: "x"}, true); !errors.Is(err, ErrExists) {
		t.Fatalf("Add colliding id err = %v, want ErrExists", err)
	}

	// DropUser and ForgetGroup must skip managed clusters without returning ErrManaged.
	if err := r2.DropUser(ctx, "alice"); err != nil {
		t.Fatalf("DropUser failed on managed cluster: %v", err)
	}
	if err := r2.ForgetGroup(ctx, "team-a"); err != nil {
		t.Fatalf("ForgetGroup failed on managed cluster: %v", err)
	}

	// Test and RBACManifest still work on managed clusters.
	res, err := r2.Test(ctx, "prod", Spec{})
	if err != nil || !res.OK {
		t.Fatalf("Test(prod) = %+v, err=%v", res, err)
	}
	manifest, err := r2.RBACManifest("prod")
	if err != nil || !strings.Contains(manifest, "k9w-remote") {
		t.Fatalf("RBACManifest(prod) err=%v", err)
	}
}
