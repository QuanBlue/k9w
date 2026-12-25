// Package amingest receives alerts from Prometheus and vmalert the way
// Alertmanager does (docs/decisions/0029-alertmanager.md, item 4): its own
// listener, a token per cluster, hard limits, and a store every replica
// shares. It supplies the alerts to the engine through am.Source.
package amingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// The limits of what one request, one alert and one cluster may hold.
const (
	// MaxBodyBytes bounds the body of a request.
	MaxBodyBytes = 1 << 20
	// MaxAlertsPerRequest bounds the alerts in one request.
	MaxAlertsPerRequest = 1000
	// MaxLabels bounds the labels of one alert; MaxAnnotations its annotations.
	MaxLabels      = 40
	MaxAnnotations = 40
	// MaxLabelName bounds the length of a label or annotation name.
	MaxLabelName = 128
	// MaxLabelValue and MaxAnnotationValue clip values, in bytes.
	MaxLabelValue      = 1 << 10
	MaxAnnotationValue = 4 << 10
	// MaxGeneratorURL clips the generator URL.
	MaxGeneratorURL = 2 << 10
	// MaxAlertBytes bounds one alert after clipping (its stored form).
	MaxAlertBytes = 16 << 10
	// MaxActive bounds the active external alerts of one cluster.
	MaxActive = 2000
	// MaxClusterBytes bounds the stored form of the external alerts of one
	// cluster, before compression: the state Secret is shared (1 MiB).
	MaxClusterBytes = 1 << 20
)

// DefaultResolveTimeout is how long an alert without an end lives (Alertmanager's resolve_timeout).
const DefaultResolveTimeout = 5 * time.Minute

// Drop reasons, as counted and shown.
const (
	ReasonInvalid     = "invalid"
	ReasonTooMany     = "too_many_alerts"
	ReasonBodyTooBig  = "body_too_large"
	ReasonRateLimited = "rate_limited"
	ReasonCap         = "cap"
	ReasonSize        = "size"
	ReasonStale       = "stale"
	ReasonBadJSON     = "bad_json"
)

// raw is one alert as sent, before validation.
type raw struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
	Generator   string            `json:"generatorURL"`
	// Status is only in the webhook body: "firing" or "resolved".
	Status string `json:"status"`
}

// errBody is a request that cannot be used as a whole.
var errBody = errors.New("bad body")

func decodeOne(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", errBody, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected data after the JSON value", errBody)
	}
	return nil
}

// parseV2 reads the body of POST /api/v2/alerts (models.PostableAlerts).
func parseV2(body []byte) ([]raw, error) {
	var out []raw
	if err := decodeOne(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// parseWebhook reads an Alertmanager webhook_config body (version "4").
func parseWebhook(body []byte) ([]raw, error) {
	var m struct {
		Version string `json:"version"`
		Alerts  []raw  `json:"alerts"`
	}
	if err := decodeOne(body, &m); err != nil {
		return nil, err
	}
	if m.Version != "4" {
		return nil, fmt.Errorf("%w: unsupported webhook version %q (want \"4\")", errBody, m.Version)
	}
	return m.Alerts, nil
}

// clip cuts s to n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[:len(s)-1]
	}
	return s
}

func validName(n string) bool {
	return n != "" && len(n) <= MaxLabelName && model.LegacyValidation.IsValidLabelName(n)
}

// normalize validates one alert and turns it into an entry: names checked,
// values clipped, times defaulted. The error says why it is dropped.
func normalize(r raw, now time.Time, resolveTimeout time.Duration) (*entry, error) {
	if len(r.Labels) == 0 {
		return nil, errors.New("at least one label pair required")
	}
	if len(r.Labels) > MaxLabels {
		return nil, fmt.Errorf("more than %d labels", MaxLabels)
	}
	if len(r.Annotations) > MaxAnnotations {
		return nil, fmt.Errorf("more than %d annotations", MaxAnnotations)
	}
	e := &entry{
		Labels:      make(map[string]string, len(r.Labels)),
		Annotations: make(map[string]string, len(r.Annotations)),
		Generator:   clip(r.Generator, MaxGeneratorURL),
		UpdatedAt:   now,
	}
	ls := make(model.LabelSet, len(r.Labels))
	for k, v := range r.Labels {
		if !validName(k) {
			return nil, fmt.Errorf("invalid label name %q", clip(k, 40))
		}
		if am.ReservedLabel(k) {
			continue
		}
		v = clip(v, MaxLabelValue)
		if v == "" {
			// Alertmanager drops empty-valued labels, which equal absent ones.
			continue
		}
		e.Labels[k] = v
		ls[model.LabelName(k)] = model.LabelValue(v)
	}
	if e.Labels["alertname"] == "" {
		return nil, errors.New("label alertname is required")
	}
	for k, v := range r.Annotations {
		if !validName(k) {
			return nil, fmt.Errorf("invalid annotation name %q", clip(k, 40))
		}
		if v = clip(v, MaxAnnotationValue); v != "" {
			e.Annotations[k] = v
		}
	}
	e.fp = ls.Fingerprint()
	e.StartsAt, e.EndsAt = r.StartsAt, r.EndsAt
	if strings.EqualFold(r.Status, "resolved") && (e.EndsAt.IsZero() || e.EndsAt.After(now)) {
		e.EndsAt = now
	}
	if e.StartsAt.IsZero() {
		// As Alertmanager does: an alert that only has an end starts there.
		e.StartsAt = now
		if !e.EndsAt.IsZero() {
			e.StartsAt = e.EndsAt
		}
	}
	if e.EndsAt.IsZero() {
		e.EndsAt, e.Timeout = now.Add(resolveTimeout), true
	}
	if e.EndsAt.Before(e.StartsAt) {
		return nil, errors.New("start time must be before end time")
	}
	if n := e.rawSize(); n > MaxAlertBytes {
		return nil, &dropError{Reason: ReasonSize, Msg: fmt.Sprintf("alert is %d bytes, more than %d", n, MaxAlertBytes)}
	}
	return e, nil
}

// dropError is an alert that is dropped for a reason other than being invalid.
type dropError struct{ Reason, Msg string }

func (e *dropError) Error() string { return e.Msg }

// reasonOf is the drop reason of an error from normalize.
func reasonOf(err error) string {
	var d *dropError
	if errors.As(err, &d) {
		return d.Reason
	}
	return ReasonInvalid
}
