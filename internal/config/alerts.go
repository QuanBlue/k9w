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
	// Enabled turns the feature on. Off by default.
	Enabled bool
	// TokenFile holds the bot token. There is no flag or variable that takes
	// the token itself.
	TokenFile string
	// PollTimeout is the long poll of getUpdates.
	PollTimeout time.Duration
	// PublicURL is the URL of k9w in the messages; default: the external URL.
	PublicURL string
	// QuestionsPerHour limits the group, QuestionsPerUserMinute one person.
	QuestionsPerHour, QuestionsPerUserMinute int
}

// Defaults of Alerts.
const (
	DefaultAlertsPollTimeout = 30 * time.Second
	DefaultAlertsPerHour     = 20
	DefaultAlertsPerMinute   = 5
)

func alertsFlags(fs *flag.FlagSet, getenv func(string) string) (*Alerts, error) {
	a := &Alerts{PollTimeout: DefaultAlertsPollTimeout, QuestionsPerHour: DefaultAlertsPerHour, QuestionsPerUserMinute: DefaultAlertsPerMinute}
	var err error
	if s := getenv("K9W_ALERTS"); s != "" {
		if a.Enabled, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_ALERTS: invalid boolean %q", s)
		}
	}
	if s := getenv("K9W_ALERTS_TELEGRAM_POLL_TIMEOUT"); s != "" {
		if a.PollTimeout, err = time.ParseDuration(s); err != nil {
			return nil, fmt.Errorf("K9W_ALERTS_TELEGRAM_POLL_TIMEOUT: invalid duration %q", s)
		}
	}
	for env, to := range map[string]*int{"K9W_ALERTS_QUESTIONS_PER_HOUR": &a.QuestionsPerHour, "K9W_ALERTS_QUESTIONS_PER_USER_MINUTE": &a.QuestionsPerUserMinute} {
		if s := getenv(env); s != "" {
			if *to, err = strconv.Atoi(s); err != nil {
				return nil, fmt.Errorf("%s: invalid number %q", env, s)
			}
		}
	}
	a.TokenFile = getenv("K9W_ALERTS_TELEGRAM_TOKEN_FILE")
	a.PublicURL = getenv("K9W_ALERTS_PUBLIC_URL")
	fs.BoolVar(&a.Enabled, "alerts", a.Enabled, "send alerts to a Telegram group and let it ask the assistant read-only questions; set up in the admin console, off by default (env K9W_ALERTS)")
	fs.StringVar(&a.TokenFile, "alerts-telegram-token-file", a.TokenFile, "file with the token of the Telegram bot (env K9W_ALERTS_TELEGRAM_TOKEN_FILE)")
	fs.DurationVar(&a.PollTimeout, "alerts-telegram-poll-timeout", a.PollTimeout, "long poll of Telegram's getUpdates, 1s to 50s (env K9W_ALERTS_TELEGRAM_POLL_TIMEOUT)")
	fs.StringVar(&a.PublicURL, "alerts-public-url", a.PublicURL, "URL of k9w in the Telegram messages; default: --external-url (env K9W_ALERTS_PUBLIC_URL)")
	fs.IntVar(&a.QuestionsPerHour, "alerts-questions-per-hour", a.QuestionsPerHour, "questions the Telegram group may ask in an hour (env K9W_ALERTS_QUESTIONS_PER_HOUR)")
	fs.IntVar(&a.QuestionsPerUserMinute, "alerts-questions-per-user-minute", a.QuestionsPerUserMinute, "questions one Telegram user may ask in a minute (env K9W_ALERTS_QUESTIONS_PER_USER_MINUTE)")
	return a, nil
}

// validate checks the settings. Nothing is checked while the feature is off.
func (a *Alerts) validate(mode Mode) error {
	if !a.Enabled {
		return nil
	}
	if mode == ModeDev {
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
	if a.PublicURL = strings.TrimSpace(a.PublicURL); a.PublicURL != "" {
		u, err := ParseExternalURL(a.PublicURL)
		if err != nil {
			return fmt.Errorf("--alerts-public-url: %w", err)
		}
		a.PublicURL = Origin(u) + u.Path + "/"
	}
	return nil
}
