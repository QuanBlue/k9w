package am

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/notify"
	"github.com/prometheus/alertmanager/notify/webhook"
	"github.com/prometheus/alertmanager/template"
	commoncfg "github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
)

// DialFunc connects as net.Dialer.DialContext does; k9w passes netguard's.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Webhook is one webhook_config of a receiver, sent with upstream's notifier
// through k9w's guarded dialer.
type Webhook struct {
	n       *webhook.Notifier
	payload any
	log     *slog.Logger
}

// NewWebhook builds the notifier of conf. externalURL is k9w's address for
// the payload's externalURL ("" none).
func NewWebhook(conf *webhook.WebhookConfig, dial DialFunc, externalURL string, logger *slog.Logger) (*Webhook, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	t, err := template.New()
	if err != nil {
		return nil, err
	}
	t.ExternalURL = &url.URL{}
	if u, err := url.Parse(externalURL); err == nil && externalURL != "" {
		t.ExternalURL = u
	}
	n, err := webhook.New(conf, t, logger, commoncfg.WithDialContextFunc(commoncfg.DialContextFunc(dial)))
	if err != nil {
		return nil, err
	}
	return &Webhook{n: n, payload: conf.Payload, log: logger}, nil
}

// Send posts the alerts of a group. A failure is returned with its URL
// removed.
func (w *Webhook) Send(ctx context.Context, receiver, groupKey string, groupLabels model.LabelSet, alerts []*alert.Alert, now time.Time, timeout time.Duration) error {
	ctx = notify.WithReceiverName(ctx, receiver)
	ctx = notify.WithGroupKey(ctx, groupKey)
	ctx = notify.WithGroupLabels(ctx, groupLabels)
	ctx = notify.WithNow(ctx, now)
	ctx = notify.WithNotificationReason(ctx, notify.ReasonUnknown)
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// Upstream runs the templates of a payload without bounds: they have to
	// pass k9w's first.
	if w.payload != nil {
		if err := runPayload(w.payload, Data(receiver, groupLabels, alerts, now, "")); err != nil {
			return fmt.Errorf("payload: %w", err)
		}
	}
	return webhookError(notify.RedactURL(w.n.Notify(ctx, alerts...).Err()))
}

// maxPayloadBytes bounds the texts of one rendered payload.
const maxPayloadBytes = 256 << 10

// payloadTexts calls f with each text of a payload, the keys included.
func payloadTexts(v any, f func(s string) error) error {
	var err error
	each := func(s string) (string, error) {
		if err == nil {
			err = f(s)
		}
		return "", err
	}
	_, cerr := template.DeepCopyWithTemplate(v, each)
	return errors.Join(err, cerr)
}

// checkPayload checks the templates of a payload on a sample.
func checkPayload(v any) error {
	if v == nil {
		return nil
	}
	return runPayload(v, sampleTemplateData())
}

func runPayload(v any, data *template.Data) error {
	left := maxPayloadBytes
	return payloadTexts(v, func(s string) error {
		out, err := Execute(s, data, left, TemplateTimeout)
		left -= len(out)
		return err
	})
}

// webhookStatus is the answer of a webhook in upstream's error, which goes on
// with the body. A webhook may be any service that k9w reaches: what it
// answered is not for the console.
var webhookStatus = regexp.MustCompile(`(?s)(unexpected status code \d+).*`)

func webhookError(err error) error {
	if err == nil {
		return nil
	}
	if s := err.Error(); webhookStatus.MatchString(s) {
		return errors.New(webhookStatus.ReplaceAllString(s, "$1"))
	}
	return err
}
