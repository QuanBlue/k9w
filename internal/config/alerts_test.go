package config

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// local is a configuration with accounts that loads without a cluster.
var local = []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}

func TestAlertsFlags(t *testing.T) {
	c, err := Load(local, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.Alerts != (Alerts{
		PollTimeout: DefaultAlertsPollTimeout, QuestionsPerHour: DefaultAlertsPerHour, QuestionsPerUserMinute: DefaultAlertsPerMinute,
		MMRequestsPerMin: DefaultAlertsMMRequestsPerMin, MMBurst: DefaultAlertsMMBurst, MMPostsPerMin: DefaultAlertsMMPostsPerMin,
		MMEditInterval: DefaultAlertsMMEditInterval, MMSuspendDuration: DefaultAlertsMMSuspendDuration,
	}) {
		t.Fatalf("defaults: %+v", c.Alerts)
	}

	c, err = Load(local, env(map[string]string{
		"K9W_ALERTS": "true", "K9W_ALERTS_SEND_RESOLVED": "true", "K9W_ALERTS_TELEGRAM_POLL_TIMEOUT": "10s",
		"K9W_ALERTS_QUESTIONS_PER_HOUR": "7", "K9W_ALERTS_QUESTIONS_PER_USER_MINUTE": "2",
		"K9W_ALERTS_TELEGRAM_TOKEN_FILE": " /run/token ", "K9W_ALERTS_TELEGRAM_TOKENS_DIR": " /etc/k9w/alerts/tokens ",
		"K9W_ALERTS_MATTERMOST_TOKENS_DIR":          " /etc/k9w/alerts/mm-tokens ",
		"K9W_ALERTS_CONFIG":                         " /etc/k9w/alerts/config/config.json ",
		"K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE": "45", "K9W_ALERTS_MATTERMOST_BURST": "8",
		"K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE": "15", "K9W_ALERTS_MATTERMOST_EDIT_INTERVAL": "12s",
		"K9W_ALERTS_MATTERMOST_SUSPEND_DURATION": "20m",
		"K9W_ALERTS_PUBLIC_URL":                  " https://K9W.example.com/a/k9w ",
	}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := Alerts{
		Enabled: true, SendResolved: true, TokenFile: "/run/token", TokensDir: "/etc/k9w/alerts/tokens", MMTokensDir: "/etc/k9w/alerts/mm-tokens", ConfigFile: "/etc/k9w/alerts/config/config.json",
		PollTimeout: 10 * time.Second, PublicURL: "https://k9w.example.com/a/k9w/", QuestionsPerHour: 7, QuestionsPerUserMinute: 2,
		MMRequestsPerMin: 45, MMBurst: 8, MMPostsPerMin: 15, MMEditInterval: 12 * time.Second, MMSuspendDuration: 20 * time.Minute,
	}
	if c.Alerts != want {
		t.Fatalf("from the environment: %+v\nwant %+v", c.Alerts, want)
	}

	c, err = Load(append([]string{"--alerts-telegram-tokens-dir= /run/tokens ", "--alerts-config= /run/alerts.json "}, local...), env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if c.Alerts.TokensDir != "/run/tokens" || c.Alerts.ConfigFile != "/run/alerts.json" {
		t.Fatalf("flag paths: tokens=%q alertsConfig=%q", c.Alerts.TokensDir, c.Alerts.ConfigFile)
	}

	for _, bad := range []map[string]string{
		{"K9W_ALERTS": "maybe"},
		{"K9W_ALERTS_SEND_RESOLVED": "maybe"},
		{"K9W_ALERTS_TELEGRAM_POLL_TIMEOUT": "soon"},
		{"K9W_ALERTS_QUESTIONS_PER_HOUR": "many"},
		{"K9W_ALERTS_QUESTIONS_PER_USER_MINUTE": "1.5"},
		{"K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE": "many"},
		{"K9W_ALERTS_MATTERMOST_EDIT_INTERVAL": "soon"},
	} {
		if _, err := Load(local, env(bad), io.Discard); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAlertsValidate(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string // "" accepts
	}{
		{"off: bounds are still checked", append([]string{"--alerts-telegram-poll-timeout=0s", "--alerts-questions-per-hour=0"}, local...), "poll-timeout"},
		{"dev mode has no admin console", []string{"--dev-kubeconfig", "--alerts"}, "--alerts needs accounts"},
		{"poll timeout too short", append([]string{"--alerts", "--alerts-telegram-poll-timeout=500ms"}, local...), "poll-timeout"},
		{"poll timeout too long", append([]string{"--alerts", "--alerts-telegram-poll-timeout=51s"}, local...), "poll-timeout"},
		{"no questions an hour", append([]string{"--alerts", "--alerts-questions-per-hour=0"}, local...), "questions-per-hour"},
		{"too many questions an hour", append([]string{"--alerts", "--alerts-questions-per-hour=1001"}, local...), "questions-per-hour"},
		{"no questions a minute", append([]string{"--alerts", "--alerts-questions-per-user-minute=0"}, local...), "questions-per-user-minute"},
		{"too many questions a minute", append([]string{"--alerts", "--alerts-questions-per-user-minute=101"}, local...), "questions-per-user-minute"},
		{"a public URL with a query", append([]string{"--alerts", "--alerts-public-url=https://k9w.example.com/?a=1"}, local...), "--alerts-public-url"},
		{"a public URL without a scheme", append([]string{"--alerts", "--alerts-public-url=k9w.example.com"}, local...), "--alerts-public-url"},
		{"mm reqs out of range", append([]string{"--alerts-mattermost-requests-per-minute=0"}, local...), "mattermost-requests-per-minute"},
		{"mm burst out of range", append([]string{"--alerts-mattermost-burst=0"}, local...), "mattermost-burst"},
		{"mm posts out of range", append([]string{"--alerts-mattermost-posts-per-minute=0"}, local...), "mattermost-posts-per-minute"},
		{"mm edit interval out of range", append([]string{"--alerts-mattermost-edit-interval=500ms"}, local...), "mattermost-edit-interval"},
		{"mm suspend duration out of range", append([]string{"--alerts-mattermost-suspend-duration=10s"}, local...), "mattermost-suspend-duration"},
		{"all good", append([]string{"--alerts", "--alerts-public-url=https://k9w.example.com"}, local...), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Load(tt.args, env(nil), io.Discard)
			switch {
			case tt.want == "" && err != nil:
				t.Fatal(err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("error %v, want one about %q", err, tt.want)
			case tt.want == "" && c.Alerts.Enabled && c.Alerts.PublicURL != "https://k9w.example.com/":
				t.Fatalf("public URL %q", c.Alerts.PublicURL)
			}
		})
	}
}

func TestHistoryAndRightSizingLoadErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{"history switch", local, map[string]string{"K9W_HISTORY": "maybe"}, "K9W_HISTORY"},
		{"history retention", local, map[string]string{"K9W_HISTORY_RETENTION_DAYS": "a month"}, "K9W_HISTORY_RETENTION_DAYS"},
		{"history versions", local, map[string]string{"K9W_HISTORY_MAX_VERSIONS": "x"}, "K9W_HISTORY_MAX_VERSIONS"},
		{"no retention", append([]string{"--history-retention-days=0"}, local...), nil, "--history-retention-days"},
		{"retention over a year", append([]string{"--history-retention-days=366"}, local...), nil, "--history-retention-days"},
		{"one version", append([]string{"--history-max-versions=1"}, local...), nil, "--history-max-versions"},
		{"too many versions", append([]string{"--history-max-versions=501"}, local...), nil, "--history-max-versions"},
		{"right-sizing retention", append([]string{"--rightsizing", "--rightsizing-retention-days=0"}, local...), nil, "--rightsizing-retention-days"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(tt.args, env(tt.env), io.Discard); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want one about %q", err, tt.want)
			}
		})
	}
}

// An IPv6 zone passes ParseExternalURL ("%25" is the one escape a host may
// have), but the origin made of it ("[fe80::1%en0]") is no URL: it is refused,
// whether it comes through Load or is set on a Config that is validated.
func TestPortForwardOriginWithZone(t *testing.T) {
	args := append([]string{"--port-forward-origin", "https://[fe80::1%25en0]"}, local...)
	if _, err := Load(args, env(nil), io.Discard); err == nil || !strings.Contains(err.Error(), "--port-forward-origin") {
		t.Fatalf("Load: %v", err)
	}
	c := validDevConfig()
	c.PortForwardOrigin = "https://[fe80::1%25en0]"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "--port-forward-origin") || !strings.Contains(err.Error(), "invalid URL escape") {
		t.Fatalf("Validate: %v", err)
	}
}

func TestProtectedNamespacesExported(t *testing.T) {
	old := serviceAccountNamespaceFile
	serviceAccountNamespaceFile = "/nonexistent/namespace"
	t.Cleanup(func() { serviceAccountNamespaceFile = old })
	getenv := env(map[string]string{"POD_NAMESPACE": "k9w"})
	got, err := ProtectedNamespaces("kube-system, vault", ModeInCluster, getenv)
	if err != nil || !slices.Equal(got, []string{"k9w", "kube-system", "vault"}) {
		t.Fatalf("in cluster: %v %v", got, err)
	}
	if got, err := ProtectedNamespaces("-", ModeInCluster, getenv); err != nil || got != nil {
		t.Fatalf("dash: %v %v", got, err)
	}
	if got, err := ProtectedNamespaces("x", ModeLocal, getenv); err != nil || !slices.Equal(got, []string{"x"}) {
		t.Fatalf("local: %v %v", got, err)
	}
	if _, err := ProtectedNamespaces("Not_A_Name", ModeLocal, getenv); err == nil {
		t.Fatal("invalid name accepted")
	}
}
