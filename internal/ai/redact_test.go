package ai

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRedact(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r"
	cases := []struct {
		name, in, want string
	}{
		{"pem", "a\n-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJB\nabc=\n-----END RSA PRIVATE KEY-----\nb", "a\n[REDACTED]\nb"},
		{"pem generic", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----", "[REDACTED]"},
		{"pem cut short", "x -----BEGIN EC PRIVATE KEY-----\nMHcCAQEE\nabc", "x [REDACTED]"},
		{"jwt", "token is " + jwt + " ok", "token is [REDACTED] ok"},
		{"bearer header", "Authorization: Bearer abcdef0123456789xyz", "Authorization: Bearer [REDACTED]"},
		{"basic header", "authorization: Basic dXNlcjpwYXNz", "authorization: Basic [REDACTED]"},
		{"bearer alone", "sent Bearer abcdef0123456789abcdef", "sent Bearer [REDACTED]"},
		{"aws key id", "key " + fakeKey("AKIA", "IOSFODNN7EXAMPLE") + " here", "key [REDACTED] here"},
		{"aws temp key id", fakeKey("ASIA", "IOSFODNN7EXAMPLE"), "[REDACTED]"},
		{"aws secret", "aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCY", "aws_secret_access_key = [REDACTED]"},
		{"github pat", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", "[REDACTED]"},
		{"github fine grained", "github_pat_11ABCDEFG0abcdefghijkl_mnopqrstuvwxyz", "[REDACTED]"},
		{"gitlab", "glpat-abcdefghij0123456789", "[REDACTED]"},
		{"slack", "xoxb-1234567890-abcdefghij", "[REDACTED]"},
		{"google", fakeKey("AIza", "SyA-1234567890abcdefghijklmnopqrstu"), "[REDACTED]"},
		{"sk", "sk-ant-api03-abcdefghijklmnopqrstuv", "[REDACTED]"},
		{"url userinfo", "postgres://admin:s3cr3t!@db.example:5432/app", "postgres://admin:[REDACTED]@db.example:5432/app"},
		{"url without password", "https://user@example.com/x", "https://user@example.com/x"},
		{"kv equals", "DB_PASSWORD=hunter2 next", "DB_PASSWORD=[REDACTED] next"},
		{"kv yaml", "password: hunter2", "password: [REDACTED]"},
		{"kv json", `{"apiKey": "abc123", "n": 1}`, `{"apiKey": "[REDACTED]", "n": 1}`},
		{"kv api_key", "api_key=abc123&x=1", "api_key=[REDACTED]&x=1"},
		{"kv single quote", "token: 'abc def'", "token: '[REDACTED]'"},
		{"kv flag", "--password=abc123", "--password=[REDACTED]"},
		{"kv credential", "credential: xyz", "credential: [REDACTED]"},
		{"kv private_key", "private_key: abc", "private_key: [REDACTED]"},
		{"kv access_key", "access-key-id: abc", "access-key-id: abc"}, // "access-key" is not in the list
		{"kv passwd", "passwd=abc", "passwd=[REDACTED]"},
		{"empty value", "password:", "password:"},
		{"empty quoted", `password: ""`, `password: ""`},
		{"null", "password: null", "password: null"},
		{"bool", "secret: true", "secret: true"},
		{"none", "token: <none>", "token: <none>"},
		{"masked", "password: ********", "password: ********"},
		{"already redacted", "password: [REDACTED]", "password: [REDACTED]"},
		{"secretKeyRef", "secretKeyRef: {name: x}", "secretKeyRef: {name: x}"},
		{"valueFrom", "token: valueFrom", "token: valueFrom"},
		{"secretName", "secretName: db-credentials", "secretName: db-credentials"},
		{"secretRef", "secretRef: foo", "secretRef: foo"},
		{"keyRef", "keyRef: foo", "keyRef: foo"},
		{"tokenReviews", "resources: [tokenReviews]\ntokenReviews: x", "resources: [tokenReviews]\ntokenReviews: x"},
		{"tokenExpirationSeconds", "tokenExpirationSeconds: 3600", "tokenExpirationSeconds: 3600"},
		{"authorization.k8s.io", "apiGroups:\n- authorization.k8s.io\napiVersion: authorization.k8s.io/v1", "apiGroups:\n- authorization.k8s.io\napiVersion: authorization.k8s.io/v1"},
		{"describe env", "    DB_PASSWORD:  <set to the key 'pw' in secret 'db'>  Optional: false", "    DB_PASSWORD:  <set to the key 'pw' in secret 'db'>  Optional: false"},
		{"auth header scheme only", "authorization: Bearer", "authorization: Bearer"},
		{"key then newline", "secret:\n  name: x", "secret:\n  name: x"},
		{"author is not auth", "author: Jane", "author: Jane"},
		{"plain text", "the pod restarted 3 times", "the pod restarted 3 times"},
		{"basic word", "a basic configuration of the cluster", "a basic configuration of the cluster"},
		{"empty", "", ""},
		{"imagePullSecrets secret command", "• imagePullSecrets: `/secret dms4/dms-registry`", "• imagePullSecrets: `/secret dms4/dms-registry`"},
		{"secret command after Secret label", "• Secret: `/secret dms4/dms-secret`", "• Secret: `/secret dms4/dms-secret`"},
		{"password in backtick span", "password: `hunter2`", "password: `[REDACTED]`"},
		{"a backtick inside an unquoted password is hidden too", "DB_PASSWORD=ab`cd and more", "DB_PASSWORD=[REDACTED] and more"},
		{"kv equals inside backtick span", "`DB_PASSWORD=hunter2`", "`DB_PASSWORD=[REDACTED]`"},
		{"auth header inside backtick span", "`Authorization: Bearer abcdef0123456789xyz`", "`Authorization: Bearer [REDACTED]`"},
		{"already redacted in backticks", "password: `[REDACTED]`", "password: `[REDACTED]`"},
		{"unclosed backtick value", "password: `hunter2 next", "password: [REDACTED] next"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Redact(c.in); got != c.want {
				t.Errorf("Redact(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
		})
	}
}

func TestRedactBigInputIsFast(t *testing.T) {
	inputs := []string{
		strings.Repeat("a", 64<<10),
		strings.Repeat("password=", 8<<10),
		strings.Repeat("-----BEGIN PRIVATE KEY-----\n", 2<<10),
		strings.Repeat("eyJabcdef.", 6<<10),
		strings.Repeat("https://u:", 6<<10),
		strings.Repeat("token: x\n", 7<<10),
		strings.Repeat("a-token-", 8<<10),
	}
	for i, in := range inputs {
		start := time.Now()
		_ = Redact(in)
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("input %d took %v", i, d)
		}
	}
}

func TestRedactObjectPodEnv(t *testing.T) {
	const doc = `{
	  "spec": {"containers": [{
	    "name": "app",
	    "env": [
	      {"name": "DB_PASSWORD", "value": "hunter2"},
	      {"name": "LOG_LEVEL", "value": "debug"},
	      {"name": "API_TOKEN", "valueFrom": {"secretKeyRef": {"name": "t", "key": "k"}}},
	      {"name": "AUTH_SECRET", "value": ""}
	    ],
	    "envFrom": [{"secretRef": {"name": "creds"}}]
	  }],
	  "serviceAccountName": "sa",
	  "volumes": [{"name": "tok", "projected": {"sources": [{"serviceAccountToken": {"expirationSeconds": 3600, "path": "token"}}]}}]}
	}`
	var obj any
	if err := json.Unmarshal([]byte(doc), &obj); err != nil {
		t.Fatal(err)
	}
	if !RedactObject(obj) {
		t.Fatal("expected a change")
	}
	b, _ := json.Marshal(obj)
	s := string(b)
	for _, bad := range []string{"hunter2"} {
		if strings.Contains(s, bad) {
			t.Errorf("%q still present: %s", bad, s)
		}
	}
	for _, keep := range []string{`"value":"debug"`, `"secretKeyRef":{"key":"k","name":"t"}`, `"secretRef":{"name":"creds"}`, `"path":"token"`, `"value":"[REDACTED]"`, `"serviceAccountName":"sa"`} {
		if !strings.Contains(s, keep) {
			t.Errorf("%q missing: %s", keep, s)
		}
	}
	if RedactObject(obj) {
		t.Error("second pass should change nothing")
	}
}

func TestRedactObjectHelmValues(t *testing.T) {
	var obj any
	doc := `{"image":{"tag":"1.2"},"auth":{"password":"p4ss","username":"bob","existingSecret":"sec"},
	  "database":{"url":"x","apiKey":"k","secretName":"s"},"extraEnv":[{"name":"TOKEN","value":"abc"}],"replicas":2,
	  "masked":{"password":"********"}}`
	if err := json.Unmarshal([]byte(doc), &obj); err != nil {
		t.Fatal(err)
	}
	RedactObject(obj)
	want := `{"auth":{"existingSecret":"[REDACTED]","password":"[REDACTED]","username":"bob"},"database":{"apiKey":"[REDACTED]","secretName":"s","url":"x"},"extraEnv":[{"name":"TOKEN","value":"[REDACTED]"}],"image":{"tag":"1.2"},"masked":{"password":"********"},"replicas":2}`
	got, _ := json.Marshal(obj)
	var a, b any
	_ = json.Unmarshal(got, &a)
	_ = json.Unmarshal([]byte(want), &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if RedactObject("string") || RedactObject(nil) || RedactObject(float64(1)) {
		t.Error("scalars never change")
	}
}

// fakeKey joins the prefix of a key format with a made-up body. The test keys are written in two
// parts so that secret scanners do not report the test data as a leaked credential.
func fakeKey(prefix, body string) string { return prefix + body }
