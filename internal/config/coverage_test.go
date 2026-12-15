package config

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/roles"
)

func TestDevKubeconfigFlagMethods(t *testing.T) {
	var d devKubeconfig
	if err := d.Set("/tmp/kube"); err != nil {
		t.Fatalf("Set path: %v", err)
	}
	if got := d.String(); got != "/tmp/kube" {
		t.Fatalf("String() = %q, want /tmp/kube", got)
	}
	if err := d.Set("false"); err != nil {
		t.Fatalf("Set false: %v", err)
	}
	if d.set || d.path != "" {
		t.Fatalf("expected reset after false, got set=%v path=%q", d.set, d.path)
	}
	if err := d.Set(""); err == nil {
		t.Fatal("expected error for empty path")
	}
}

func TestLoadEnvParseAndFlagErrors(t *testing.T) {
	badEnvs := []struct {
		key string
		val string
	}{
		{"K9W_FEATURE_EXEC", "nope"},
		{"K9W_FEATURE_SECRET_REVEAL", "nope"},
		{"K9W_FEATURE_PORT_FORWARD", "nope"},
		{"K9W_FEATURE_AI", "nope"},
		{"K9W_REQUIRE_2FA", "nope"},
		{"K9W_SESSION_IDLE_TIMEOUT", "bad"},
		{"K9W_SESSION_ABSOLUTE_TIMEOUT", "bad"},
		{"K9W_EXEC_MAX_LIFETIME", "bad"},
		{"K9W_STREAM_RECHECK_INTERVAL", "bad"},
		{"K9W_BACKUP_CATCHUP", "bad"},
		{"K9W_VOLUME_STATS_INSECURE_SKIP_TLS_VERIFY", "nope"},
		{"K9W_VOLUME_STATS_PORT", "notaport"},
		{"K9W_VOLUME_STATS_INTERVAL", "bad"},
	}
	for _, tc := range badEnvs {
		t.Run(tc.key, func(t *testing.T) {
			_, err := Load([]string{"--dev-kubeconfig"}, func(k string) string {
				if k == tc.key {
					return tc.val
				}
				return ""
			}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("Load with %s=%q: got %v", tc.key, tc.val, err)
			}
		})
	}

	t.Run("unknown flag", func(t *testing.T) {
		if _, err := Load([]string{"--no-such-flag"}, func(string) string { return "" }, io.Discard); err == nil {
			t.Fatal("expected flag parse error")
		}
	})

	t.Run("invalid install-name", func(t *testing.T) {
		if _, err := Load([]string{"--dev-kubeconfig", "--install-name=BAD_NAME"}, func(string) string { return "" }, io.Discard); err == nil || !strings.Contains(err.Error(), "--install-name") {
			t.Fatalf("expected --install-name error, got %v", err)
		}
	})
}

func validDevConfig() *Config {
	u, _ := url.Parse("http://127.0.0.1:8080")
	return &Config{
		Mode:                  ModeDev,
		Dev:                   true,
		Listen:                "127.0.0.1:8080",
		ExternalURL:           u,
		BasePath:              "",
		SessionIdle:           DefaultSessionIdle,
		SessionMax:            DefaultSessionAbsolute,
		ExecIdleTimeout:       DefaultExecIdle,
		ExecMaxLifetime:       DefaultExecMaxLifetime,
		MaxShellsPerUser:      DefaultMaxShellsPerUser,
		StreamRecheckInterval: DefaultStreamRecheck,
		StateReadTimeout:      DefaultStateReadTimeout,
		StateUnreadableAfter:  DefaultStateUnreadableAfter,
		Groups:                []string{"devs"},
		MaxSubscriptions:      8,
		MaxExecSessions:       4,
		Alerts: Alerts{
			PollTimeout:            DefaultAlertsPollTimeout,
			QuestionsPerHour:       DefaultAlertsPerHour,
			QuestionsPerUserMinute: DefaultAlertsPerMinute,
			MMRequestsPerMin:       DefaultAlertsMMRequestsPerMin,
			MMBurst:                DefaultAlertsMMBurst,
			MMPostsPerMin:          DefaultAlertsMMPostsPerMin,
			MMEditInterval:         DefaultAlertsMMEditInterval,
			MMSuspendDuration:      DefaultAlertsMMSuspendDuration,
		},
	}
}

func TestValidateDirectStructBranches(t *testing.T) {
	t.Run("base path disagrees with external URL", func(t *testing.T) {
		c := validDevConfig()
		c.BasePath = "/other"
		if err := c.Validate(); err == nil {
			t.Fatal("expected base path mismatch error")
		}
	})

	t.Run("dev invalid listen", func(t *testing.T) {
		c := validDevConfig()
		c.Listen = "0.0.0.0:8080"
		if err := c.Validate(); err == nil {
			t.Fatal("expected dev listen error")
		}
	})

	t.Run("non-dev invalid listen", func(t *testing.T) {
		c := validDevConfig()
		c.Mode = ModeLocal
		c.Dev = false
		c.UsersFile = "/tmp/users.json"
		c.Listen = "missing-port"
		if err := c.Validate(); err == nil {
			t.Fatal("expected split host port error")
		}
	})

	t.Run("empty groups", func(t *testing.T) {
		c := validDevConfig()
		c.Groups = nil
		if err := c.Validate(); err == nil {
			t.Fatal("expected empty groups error")
		}
	})

	t.Run("zero connection limits", func(t *testing.T) {
		c := validDevConfig()
		c.MaxSubscriptions = 0
		if err := c.Validate(); err == nil {
			t.Fatal("expected connection limits error")
		}
	})

	t.Run("invalid port-forward-origin on struct", func(t *testing.T) {
		c := validDevConfig()
		c.PortForwardOrigin = "not-a-url"
		if err := c.Validate(); err == nil {
			t.Fatal("expected port-forward-origin error")
		}
	})

	t.Run("replicas > 1 without ReplicaName", func(t *testing.T) {
		c := validDevConfig()
		c.Mode = ModeInCluster
		c.Dev = false
		u, _ := url.Parse("https://k9w.example.com")
		c.ExternalURL = u
		c.Replicas = 2
		c.ReplicaName = ""
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "POD_NAME") {
			t.Fatalf("expected POD_NAME error, got %v", err)
		}
	})
}

func TestHelperEdgeCases(t *testing.T) {
	if _, err := ParseWebhookURL("https://[::1"); err == nil {
		t.Fatal("expected ParseWebhookURL url.Parse error")
	}
	if _, err := ParsePortForwardOrigin("not-a-url"); err == nil {
		t.Fatal("expected ParsePortForwardOrigin error")
	}
	if got := (Features{ReadOnly: true, Exec: true}).Risky(); len(got) != 1 || !strings.Contains(got[0], "--feature-exec") {
		t.Fatalf("Risky() = %v", got)
	}
	if _, err := ParseGroups(roles.ClusterAdmin); err == nil {
		t.Fatal("expected reserved ClusterAdmin error")
	}
	if _, err := ParseGroups("bad group"); err == nil {
		t.Fatal("expected space in group error")
	}
	if _, err := ParseExternalURL("http://[::1"); err == nil {
		t.Fatal("expected ParseExternalURL url.Parse error")
	}
	if err := ValidBasePath("no-slash"); err == nil {
		t.Fatal("expected missing leading slash error")
	}
	// ExpandHome fallback to os.UserHomeDir when HOME is empty in getenv.
	if got := ExpandHome("~/sub", func(string) string { return "" }); !strings.HasSuffix(got, "sub") {
		t.Fatalf("ExpandHome = %q", got)
	}
}

func TestObjectBackupAndVolumeStatsEdgeCases(t *testing.T) {
	var nilBool invertedBool
	if got := nilBool.String(); got != "true" {
		t.Fatalf("nil invertedBool.String() = %q, want true", got)
	}
	var b bool
	if err := (invertedBool{&b}).Set("notabool"); err == nil {
		t.Fatal("expected invertedBool.Set error")
	}
	if got := SplitAudiences("aud1, , aud2"); len(got) != 2 || got[0] != "aud1" || got[1] != "aud2" {
		t.Fatalf("SplitAudiences = %v", got)
	}

	ob := ObjectBackup{
		Bucket:   "b",
		Endpoint: "https://s3.example.com",
	}
	if err := ob.validate(ModeDev); err == nil {
		t.Fatal("expected dev mode backup error")
	}

	// Token file with a Kubernetes API server audience should be rejected.
	tokPath := filepath.Join(t.TempDir(), "token")
	// Header {"alg":"none"} + payload {"aud":["https://kubernetes.default.svc"]}
	if err := os.WriteFile(tokPath, []byte("eyJhbGciOiJub25lIn0.eyJhdWQiOlsiaHR0cHM6Ly9rdWJlcm5ldGVzLmRlZmF1bHQuc3ZjIl19.sig"), 0o600); err != nil {
		t.Fatal(err)
	}
	ob2 := ObjectBackup{
		Bucket:               "b",
		Endpoint:             "https://s3.example.com",
		Region:               "us-east-1",
		Prefix:               "k9w/",
		RoleARN:              "arn:aws:iam::123456789012:role/test",
		WebIdentityTokenFile: tokPath,
		Recipients:           "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p",
		Keep:                 1,
		Catchup:              time.Hour,
	}
	if err := ob2.validate(ModeInCluster); err == nil || !strings.Contains(err.Error(), "--backup-s3-web-identity-token-file") {
		t.Fatalf("expected token audience error, got %v", err)
	}

	vs := VolumeStats{
		Enabled:        true,
		Port:           DefaultVolumeStatsPort,
		Interval:       DefaultVolumeStatsInterval,
		ServiceAccount: "BAD_SA",
	}
	if err := vs.validate(ModeInCluster); err == nil || !strings.Contains(err.Error(), "not a valid ServiceAccount name") {
		t.Fatalf("expected invalid ServiceAccount name error, got %v", err)
	}
}
