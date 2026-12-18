package amingest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"
)

// entry is one external alert, in memory and (compressed) in the store.
type entry struct {
	Labels      map[string]string `json:"l"`
	Annotations map[string]string `json:"a,omitempty"`
	StartsAt    time.Time         `json:"s"`
	EndsAt      time.Time         `json:"e"`
	UpdatedAt   time.Time         `json:"u"`
	Generator   string            `json:"g,omitempty"`
	// Timeout says EndsAt was made up from resolve_timeout, not sent.
	Timeout bool `json:"t,omitempty"`

	fp model.Fingerprint
	// persistedEnd is the EndsAt the store holds; zero: not stored yet.
	persistedEnd time.Time
}

func (e *entry) rawSize() int {
	n := 64
	for k, v := range e.Labels {
		n += len(k) + len(v) + 6
	}
	for k, v := range e.Annotations {
		n += len(k) + len(v) + 6
	}
	return n + len(e.Generator)
}

func (e *entry) resolved(now time.Time) bool { return !e.EndsAt.After(now) }

// sameContent says whether a resend changes nothing the engine shows.
func (e *entry) sameContent(o *entry) bool {
	return e.Generator == o.Generator && maps.Equal(e.Annotations, o.Annotations)
}

// toAlert is the alert the engine reads.
func (e *entry) toAlert() *alert.Alert {
	ls := make(model.LabelSet, len(e.Labels))
	for k, v := range e.Labels {
		ls[model.LabelName(k)] = model.LabelValue(v)
	}
	as := make(model.LabelSet, len(e.Annotations))
	for k, v := range e.Annotations {
		as[model.LabelName(k)] = model.LabelValue(v)
	}
	return alert.New(model.Alert{
		Labels: ls, Annotations: as, StartsAt: e.StartsAt, EndsAt: e.EndsAt, GeneratorURL: e.Generator,
	}, e.UpdatedAt, e.Timeout)
}

// fingerprint returns the label fingerprint, computing it for an entry read from the store.
func (e *entry) fingerprint() model.Fingerprint {
	if e.fp == 0 {
		ls := make(model.LabelSet, len(e.Labels))
		for k, v := range e.Labels {
			ls[model.LabelName(k)] = model.LabelValue(v)
		}
		e.fp = ls.Fingerprint()
	}
	return e.fp
}

// storedAlerts is the stored form of a cluster's external alerts.
type storedAlerts struct {
	V      int      `json:"v"`
	Alerts []*entry `json:"alerts"`
}

// encodeAlerts writes the entries gzip-compressed, in a stable order is not needed.
func encodeAlerts(m map[model.Fingerprint]*entry) ([]byte, error) {
	s := storedAlerts{V: 1, Alerts: make([]*entry, 0, len(m))}
	for _, e := range m {
		s.Alerts = append(s.Alerts, e)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(s); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decodeAlerts reads what encodeAlerts wrote. An empty value is no alerts.
func decodeAlerts(b []byte) (map[model.Fingerprint]*entry, error) {
	out := map[model.Fingerprint]*entry{}
	if len(b) == 0 {
		return out, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("external alerts: %w", err)
	}
	defer zr.Close()
	var s storedAlerts
	if err := json.NewDecoder(io.LimitReader(zr, 64<<20)).Decode(&s); err != nil {
		return nil, fmt.Errorf("external alerts: %w", err)
	}
	for _, e := range s.Alerts {
		if e == nil || len(e.Labels) == 0 {
			continue
		}
		e.persistedEnd = e.EndsAt
		out[e.fingerprint()] = e
	}
	return out, nil
}
