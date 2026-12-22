package config

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Alerts configures the Telegram alerts and the read-only assistant chat of
// the group (--alerts-*). The rules and the linked group are set in the admin
// console; see docs/security.md.
type Alerts struct {
	// Enabled is the default of the on/off switch: off unless set. Admin >
	// Alerts overrides it at runtime.
	Enabled bool
	// SendResolved sends the chat channels of every cluster a message when an
	// alert resolves. Off, each cluster's switch in the console decides.
	SendResolved bool
	// TokenFile holds the bot token of the deployment for the primary cluster
	// ("default"), winning over TokensDir and the token set in Admin > Alerts.
	// There is no flag or variable that takes a token value directly.
	TokenFile string
	// TokensDir is a directory of per-cluster bot token files named after each
	// cluster id ("default", "prod", ...). Non-empty files win over tokens set
	// in Admin > Alerts for those clusters; TokenFile still wins for "default".
	TokensDir string
	// MMTokensDir is a directory of per-cluster Mattermost-compatible bot token
	// files named after each cluster id. Non-empty files win over console tokens.
	MMTokensDir string
	// ConfigFile is a JSON file with deployment alert targets (Telegram group
	// chat IDs and Mattermost-compatible URLs, optional channel IDs and default
	// delivery; never bot tokens).
	ConfigFile string
	// PollTimeout is the long poll of getUpdates.
	PollTimeout time.Duration
	// PublicURL is the URL of k9w in the messages; default: the external URL.
	PublicURL string
	// QuestionsPerHour limits the group, QuestionsPerUserMinute one person.
	QuestionsPerHour, QuestionsPerUserMinute int
	// Mattermost-compatible per-bot-token rate limits and suspension duration.
	MMRequestsPerMin  int
	MMBurst           int
	MMPostsPerMin     int
	MMEditInterval    time.Duration
	MMSuspendDuration time.Duration
}

// Defaults of Alerts.
const (
	DefaultAlertsPollTimeout       = 30 * time.Second
	DefaultAlertsPerHour           = 20
	DefaultAlertsPerMinute         = 5
	DefaultAlertsMMRequestsPerMin  = 60
	DefaultAlertsMMBurst           = 10
	DefaultAlertsMMPostsPerMin     = 20
	DefaultAlertsMMEditInterval    = 10 * time.Second
	DefaultAlertsMMSuspendDuration = 15 * time.Minute
)

func alertsFlags(fs *flag.FlagSet, getenv func(string) string) (*Alerts, error) {
	a := &Alerts{
		PollTimeout:            DefaultAlertsPollTimeout,
		QuestionsPerHour:       DefaultAlertsPerHour,
		QuestionsPerUserMinute: DefaultAlertsPerMinute,
		MMRequestsPerMin:       DefaultAlertsMMRequestsPerMin,
		MMBurst:                DefaultAlertsMMBurst,
		MMPostsPerMin:          DefaultAlertsMMPostsPerMin,
		MMEditInterval:         DefaultAlertsMMEditInterval,
		MMSuspendDuration:      DefaultAlertsMMSuspendDuration,
	}
	var err error
	if s := getenv("K9W_ALERTS"); s != "" {
		if a.Enabled, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_ALERTS: invalid boolean %q", s)
		}
	}
	if s := getenv("K9W_ALERTS_SEND_RESOLVED"); s != "" {
		if a.SendResolved, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_ALERTS_SEND_RESOLVED: invalid boolean %q", s)
		}
	}
	for env, to := range map[string]*time.Duration{
		"K9W_ALERTS_TELEGRAM_POLL_TIMEOUT":       &a.PollTimeout,
		"K9W_ALERTS_MATTERMOST_EDIT_INTERVAL":    &a.MMEditInterval,
		"K9W_ALERTS_MATTERMOST_SUSPEND_DURATION": &a.MMSuspendDuration,
	} {
		if s := getenv(env); s != "" {
			if *to, err = time.ParseDuration(s); err != nil {
				return nil, fmt.Errorf("%s: invalid duration %q", env, s)
			}
		}
	}
	for env, to := range map[string]*int{
		"K9W_ALERTS_QUESTIONS_PER_HOUR":             &a.QuestionsPerHour,
		"K9W_ALERTS_QUESTIONS_PER_USER_MINUTE":      &a.QuestionsPerUserMinute,
		"K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE": &a.MMRequestsPerMin,
		"K9W_ALERTS_MATTERMOST_BURST":               &a.MMBurst,
		"K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE":    &a.MMPostsPerMin,
	} {
		if s := getenv(env); s != "" {
			if *to, err = strconv.Atoi(s); err != nil {
				return nil, fmt.Errorf("%s: invalid number %q", env, s)
			}
		}
	}
	a.TokenFile = getenv("K9W_ALERTS_TELEGRAM_TOKEN_FILE")
	a.TokensDir = getenv("K9W_ALERTS_TELEGRAM_TOKENS_DIR")
	a.MMTokensDir = getenv("K9W_ALERTS_MATTERMOST_TOKENS_DIR")
	a.ConfigFile = getenv("K9W_ALERTS_CONFIG")
	a.PublicURL = getenv("K9W_ALERTS_PUBLIC_URL")
	fs.BoolVar(&a.Enabled, "alerts", a.Enabled, "default of the on/off switch of the Telegram alerts (a group that gets alerts and may ask the assistant read-only questions); the switch, the rules and the bot token can be set in Admin > Alerts (env K9W_ALERTS)")
	fs.BoolVar(&a.SendResolved, "alerts-send-resolved", a.SendResolved, "also send the chat channels of every cluster a message when an alert resolves; off, each cluster's switch in Admin > Clusters decides (env K9W_ALERTS_SEND_RESOLVED)")
	fs.StringVar(&a.TokenFile, "alerts-telegram-token-file", a.TokenFile, "file with the primary cluster's Telegram bot token; wins over --alerts-telegram-tokens-dir and Admin > Alerts (env K9W_ALERTS_TELEGRAM_TOKEN_FILE)")
	fs.StringVar(&a.TokensDir, "alerts-telegram-tokens-dir", a.TokensDir, "directory with per-cluster Telegram bot token files named by cluster id; wins over Admin > Alerts (env K9W_ALERTS_TELEGRAM_TOKENS_DIR)")
	fs.StringVar(&a.MMTokensDir, "alerts-mattermost-tokens-dir", a.MMTokensDir, "directory with per-cluster Mattermost-compatible bot token files named by cluster id; wins over Admin > Alerts (env K9W_ALERTS_MATTERMOST_TOKENS_DIR)")
	fs.StringVar(&a.ConfigFile, "alerts-config", a.ConfigFile, "JSON file with deployment alert targets (Telegram chatIds and Mattermost-compatible URLs, optional channel IDs and default delivery); wins over Admin > Alerts for listed clusters (env K9W_ALERTS_CONFIG)")
	fs.DurationVar(&a.PollTimeout, "alerts-telegram-poll-timeout", a.PollTimeout, "long poll of Telegram's getUpdates, 1s to 50s (env K9W_ALERTS_TELEGRAM_POLL_TIMEOUT)")
	fs.StringVar(&a.PublicURL, "alerts-public-url", a.PublicURL, "URL of k9w in the Telegram messages; default: --external-url (env K9W_ALERTS_PUBLIC_URL)")
	fs.IntVar(&a.QuestionsPerHour, "alerts-questions-per-hour", a.QuestionsPerHour, "questions the Telegram group may ask in an hour (env K9W_ALERTS_QUESTIONS_PER_HOUR)")
	fs.IntVar(&a.QuestionsPerUserMinute, "alerts-questions-per-user-minute", a.QuestionsPerUserMinute, "questions one Telegram user may ask in a minute (env K9W_ALERTS_QUESTIONS_PER_USER_MINUTE)")
	fs.IntVar(&a.MMRequestsPerMin, "alerts-mattermost-requests-per-minute", a.MMRequestsPerMin, "Mattermost-compatible REST requests per minute per bot token (env K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE)")
	fs.IntVar(&a.MMBurst, "alerts-mattermost-burst", a.MMBurst, "Mattermost-compatible REST burst size per bot token (env K9W_ALERTS_MATTERMOST_BURST)")
	fs.IntVar(&a.MMPostsPerMin, "alerts-mattermost-posts-per-minute", a.MMPostsPerMin, "Mattermost-compatible new posts per minute per bot token (env K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE)")
	fs.DurationVar(&a.MMEditInterval, "alerts-mattermost-edit-interval", a.MMEditInterval, "minimum interval between Mattermost-compatible progress edits per message, 1s to 5m (env K9W_ALERTS_MATTERMOST_EDIT_INTERVAL)")
	fs.DurationVar(&a.MMSuspendDuration, "alerts-mattermost-suspend-duration", a.MMSuspendDuration, "how long to pause calls with a Mattermost-compatible bot token after repeated 429s or suspension, 1m to 24h (env K9W_ALERTS_MATTERMOST_SUSPEND_DURATION)")
	return a, nil
}

// validate checks the settings. They are checked while the feature is off too:
// Admin > Alerts can turn it on without a restart.
func (a *Alerts) validate(mode Mode) error {
	if a.Enabled && mode == ModeDev {
		return errors.New("--alerts needs accounts: it is set up in the admin console, which dev mode does not have")
	}
	if a.PollTimeout < time.Second || a.PollTimeout > 50*time.Second {
		return errors.New("--alerts-telegram-poll-timeout must be between 1s and 50s")
	}
	if a.QuestionsPerHour < 1 || a.QuestionsPerHour > 1000 {
		return errors.New("--alerts-questions-per-hour must be between 1 and 1000")
	}
	if a.QuestionsPerUserMinute < 1 || a.QuestionsPerUserMinute > 100 {
		return errors.New("--alerts-questions-per-user-minute must be between 1 and 100")
	}
	if a.MMRequestsPerMin < 1 || a.MMRequestsPerMin > 600 {
		return errors.New("--alerts-mattermost-requests-per-minute must be between 1 and 600")
	}
	if a.MMBurst < 1 || a.MMBurst > 100 {
		return errors.New("--alerts-mattermost-burst must be between 1 and 100")
	}
	if a.MMPostsPerMin < 1 || a.MMPostsPerMin > 300 {
		return errors.New("--alerts-mattermost-posts-per-minute must be between 1 and 300")
	}
	if a.MMEditInterval < time.Second || a.MMEditInterval > 5*time.Minute {
		return errors.New("--alerts-mattermost-edit-interval must be between 1s and 5m")
	}
	if a.MMSuspendDuration < time.Minute || a.MMSuspendDuration > 24*time.Hour {
		return errors.New("--alerts-mattermost-suspend-duration must be between 1m and 24h")
	}
	if a.PublicURL = strings.TrimSpace(a.PublicURL); a.PublicURL != "" {
		u, err := ParseExternalURL(a.PublicURL)
		if err != nil {
			return fmt.Errorf("--alerts-public-url: %w", err)
		}
		a.PublicURL = Origin(u) + u.Path + "/"
	}
	return nil
}
