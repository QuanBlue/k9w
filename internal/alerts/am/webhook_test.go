package am

import (
	"testing"

	"github.com/prometheus/alertmanager/notify/webhook"
	commoncfg "github.com/prometheus/common/config"
)

func TestNewWebhook(t *testing.T) {
	conf := func(h commoncfg.HTTPClientConfig) *webhook.WebhookConfig {
		return &webhook.WebhookConfig{URL: "https://hooks.example.com/x", HTTPConfig: &h}
	}
	w, err := NewWebhook(conf(commoncfg.HTTPClientConfig{}), nil, "", nil)
	if err != nil || w.log == nil {
		t.Fatalf("without a logger: %+v %v", w, err)
	}
	bad := commoncfg.HTTPClientConfig{TLSConfig: commoncfg.TLSConfig{CAFile: t.TempDir() + "/none"}}
	if w, err := NewWebhook(conf(bad), nil, "", nil); err == nil || w != nil {
		t.Fatalf("missing CA file: %v", err)
	}
}
