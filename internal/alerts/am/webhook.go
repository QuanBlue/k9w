package am

import (
	"context"
	"log/slog"
	"net"
	"net/url"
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
	n   *webhook.Notifier
	log *slog.Logger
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
	return &Webhook{n: n, log: logger}, nil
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
	return notify.RedactURL(w.n.Notify(ctx, alerts...).Err())
}
