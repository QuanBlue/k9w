package config

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestObjectBackupConfig(t *testing.T) {
	base := map[string]string{
		"KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBERNETES_SERVICE_PORT": "443",
		"K9W_EXTERNAL_URL":              "https://k9w.example.com",
		"K9W_BACKUP_S3_ENDPOINT":        "https://s3.eu-west-1.amazonaws.com",
		"K9W_BACKUP_S3_BUCKET":          "k9w-backups",
		"K9W_BACKUP_RECIPIENTS":         "age1xxxx",
		"K9W_BACKUP_S3_CREDENTIALS_DIR": "/etc/k9w/backup/s3",
	}
	load := func(over map[string]string, args ...string) (*Config, error) {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range over {
			env[k] = v
		}
		return Load(args, func(k string) string { return env[k] }, io.Discard)
	}
	c, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	o := c.ObjectBackup
	if !o.Enabled() || o.Prefix != "k9w/" || o.Region != "us-east-1" || o.Schedule != "0 2 * * *" || o.Keep != 14 || o.Catchup != 6*time.Hour || o.WebIdentity() {
		t.Fatalf("%+v", o)
	}
	if c.Sources["backup-s3-bucket"] != "env" {
		t.Errorf("source %q", c.Sources["backup-s3-bucket"])
	}
	// "/" is how the chart says "no prefix".
	if c, err := load(map[string]string{"K9W_BACKUP_S3_PREFIX": "/"}); err != nil || c.ObjectBackup.Prefix != "" {
		t.Fatalf("slash prefix: %v", err)
	}
	// Off without a bucket, whatever else is set.
	if c, err := load(map[string]string{"K9W_BACKUP_S3_BUCKET": "", "K9W_BACKUP_RECIPIENTS": ""}); err != nil || c.ObjectBackup.Enabled() {
		t.Fatalf("off: %v", err)
	}
	// IRSA: the variables of the EKS webhook.
	c, err = load(map[string]string{"K9W_BACKUP_S3_CREDENTIALS_DIR": "", "AWS_ROLE_ARN": "arn:aws:iam::1:role/r", "AWS_WEB_IDENTITY_TOKEN_FILE": "/var/run/secrets/eks.amazonaws.com/serviceaccount/token"})
	if err != nil || !c.ObjectBackup.WebIdentity() || c.ObjectBackup.WebIdentityTokenFile == "" {
		t.Fatalf("irsa: %v %+v", err, c.ObjectBackup)
	}
	// The webhook injects the role, the chart also mounts a Secret: the
	// Secret wins and the role is reported as ignored.
	c, err = load(map[string]string{"AWS_ROLE_ARN": "arn:aws:iam::1:role/r", "AWS_WEB_IDENTITY_TOKEN_FILE": "/var/run/secrets/eks.amazonaws.com/serviceaccount/token"})
	if err != nil || c.ObjectBackup.WebIdentity() || !c.ObjectBackup.IgnoredAWSRole || c.ObjectBackup.CredentialsDir == "" {
		t.Fatalf("secret and irsa: %v %+v", err, c.ObjectBackup)
	}
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"no endpoint":    {map[string]string{"K9W_BACKUP_S3_ENDPOINT": ""}, "endpoint"},
		"http":           {map[string]string{"K9W_BACKUP_S3_ENDPOINT": "http://minio:9000"}, "allow-http"},
		"prefix":         {map[string]string{"K9W_BACKUP_S3_PREFIX": "k9w"}, "end with"},
		"no credentials": {map[string]string{"K9W_BACKUP_S3_CREDENTIALS_DIR": ""}, "credentials"},
		"both":           {map[string]string{"K9W_BACKUP_S3_ROLE_ARN": "arn:aws:iam::1:role/r"}, "exclude"},
		"role, no token": {map[string]string{"K9W_BACKUP_S3_CREDENTIALS_DIR": "", "K9W_BACKUP_S3_ROLE_ARN": "arn:aws:iam::1:role/r"}, "token"},
		"no recipients":  {map[string]string{"K9W_BACKUP_RECIPIENTS": " "}, "recipients"},
		"http sts": {map[string]string{"K9W_BACKUP_S3_CREDENTIALS_DIR": "", "K9W_BACKUP_S3_ROLE_ARN": "arn:aws:iam::1:role/r",
			"K9W_BACKUP_S3_WEB_IDENTITY_TOKEN_FILE": "/t", "K9W_BACKUP_S3_STS_ENDPOINT": "http://sts.example"}, "https"},
		"region with a dot":   {map[string]string{"K9W_BACKUP_S3_REGION": "x.evil.example"}, "region"},
		"region with a slash": {map[string]string{"K9W_BACKUP_S3_REGION": "us/east"}, "region"},
		"region in capitals":  {map[string]string{"K9W_BACKUP_S3_REGION": "US-EAST-1"}, "region"},
		"sts ca without role": {map[string]string{"K9W_BACKUP_S3_STS_CA_FILE": "/ca.crt"}, "sts-ca-file"},
		"keep":                {map[string]string{"K9W_BACKUP_KEEP": "0"}, "keep"},
		"keep not number":     {map[string]string{"K9W_BACKUP_KEEP": "x"}, "K9W_BACKUP_KEEP"},
		"catchup":             {map[string]string{"K9W_BACKUP_CATCHUP": "0s"}, "catchup"},
	} {
		if _, err := load(c.env); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if c, err := load(map[string]string{"K9W_BACKUP_S3_ENDPOINT": "http://minio:9000", "K9W_BACKUP_S3_ALLOW_HTTP": "true", "K9W_BACKUP_S3_PATH_STYLE": "true"}, "--backup-keep", "3"); err != nil || c.ObjectBackup.Keep != 3 || !c.ObjectBackup.PathStyle {
		t.Fatalf("flags: %v", err)
	}
	// "auto" (R2) is a region; a CA file for STS goes with a web identity.
	if c, err := load(map[string]string{"K9W_BACKUP_S3_REGION": "auto"}); err != nil || c.ObjectBackup.Region != "auto" {
		t.Fatalf("auto: %v", err)
	}
	if c, err := load(map[string]string{"K9W_BACKUP_S3_CREDENTIALS_DIR": "", "K9W_BACKUP_S3_ROLE_ARN": "arn:aws:iam::1:role/r",
		"K9W_BACKUP_S3_WEB_IDENTITY_TOKEN_FILE": "/t", "K9W_BACKUP_S3_STS_ENDPOINT": "https://sts.internal", "K9W_BACKUP_S3_STS_CA_FILE": "/sts/ca.crt"}); err != nil || c.ObjectBackup.STSCAFile != "/sts/ca.crt" {
		t.Fatalf("sts ca: %v", err)
	}
	// The conversations are left out of scheduled backups unless included.
	if o.IncludeConversations {
		t.Fatal("conversations included by default")
	}
	if c, err := load(map[string]string{"K9W_BACKUP_INCLUDE_CONVERSATIONS": "true"}); err != nil || !c.ObjectBackup.IncludeConversations {
		t.Fatalf("env: %v", err)
	}
	if c, err := load(nil, "--backup-include-conversations"); err != nil || !c.ObjectBackup.IncludeConversations {
		t.Fatalf("flag: %v", err)
	}
	if _, err := load(map[string]string{"K9W_BACKUP_INCLUDE_CONVERSATIONS": "maybe"}); err == nil || !strings.Contains(err.Error(), "K9W_BACKUP_INCLUDE_CONVERSATIONS") {
		t.Fatalf("bad env: %v", err)
	}
}

// --backup-enabled=false (or K9W_BACKUP_ENABLED=false) pauses the scheduled
// backups and keeps the rest; a later flag (the web overlay) turns them on.
// In local mode the access key may come from the admin console, so the flags
// need none.
func TestObjectBackupEnabledFlag(t *testing.T) {
	env := map[string]string{
		"K9W_EXTERNAL_URL": "https://k9w.example.com", "K9W_BACKUP_S3_ENDPOINT": "https://s3.example.com",
		"K9W_BACKUP_S3_BUCKET": "b-1", "K9W_BACKUP_RECIPIENTS": "age1xxxx", "K9W_BACKUP_ENABLED": "false",
	}
	load := func(args ...string) (*Config, error) {
		return Load(append([]string{"--kubeconfig=/unused", "--users-file=/tmp/u.json"}, args...), func(k string) string { return env[k] }, io.Discard)
	}
	c, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if c.ObjectBackup.Enabled() || !c.ObjectBackup.Disabled || c.ObjectBackup.Bucket != "b-1" || c.Sources["backup-enabled"] != "env" {
		t.Fatalf("%+v %v", c.ObjectBackup, c.Sources["backup-enabled"])
	}
	if c, err = load("--backup-enabled=false", "--backup-enabled"); err != nil || !c.ObjectBackup.Enabled() {
		t.Fatalf("later flag: %v %+v", err, c)
	}
	env["K9W_BACKUP_ENABLED"] = "maybe"
	if _, err := load(); err == nil || !strings.Contains(err.Error(), "K9W_BACKUP_ENABLED") {
		t.Fatalf("bad env: %v", err)
	}
}
