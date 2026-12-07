package diag

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

var sel0 = kube.Selectors{}

type eventJSON struct {
	Metadata struct {
		Name              string    `json:"name"`
		Namespace         string    `json:"namespace"`
		CreationTimestamp time.Time `json:"creationTimestamp"`
	} `json:"metadata"`
	Type          string    `json:"type"`
	Reason        string    `json:"reason"`
	Message       string    `json:"message"`
	Count         int       `json:"count"`
	LastTimestamp time.Time `json:"lastTimestamp"`
	EventTime     time.Time `json:"eventTime"`
	Series        *struct {
		Count            int       `json:"count"`
		LastObservedTime time.Time `json:"lastObservedTime"`
	} `json:"series"`
	InvolvedObject struct {
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"involvedObject"`
}

// at is the last time the event happened.
func (e eventJSON) at() time.Time {
	t := e.LastTimestamp
	for _, c := range []time.Time{e.EventTime, e.Metadata.CreationTimestamp} {
		if t.IsZero() {
			t = c
		}
	}
	if e.Series != nil && e.Series.LastObservedTime.After(t) {
		t = e.Series.LastObservedTime
	}
	return t
}

func (e eventJSON) occurrences() int {
	n := e.Count
	if e.Series != nil && e.Series.Count > n {
		n = e.Series.Count
	}
	return max(n, 1)
}

type reasonGroup struct {
	reason string
	events int
	newest time.Time
	sample eventJSON
}

// summariseEvents groups the Warning events of the last EventWindow by
// reason. Events outside the window and of other types are ignored.
func summariseEvents(evs []eventJSON, now time.Time, trunc bool) Section {
	s := Section{Status: StatusOK, Severity: SevOK, Truncated: trunc, Counts: map[string]int{"total": 0, "occurrences": 0, "reasons": 0}}
	groups := map[string]*reasonGroup{}
	for _, e := range evs {
		if e.Type != "" && e.Type != "Warning" {
			continue
		}
		t := e.at()
		if t.IsZero() || now.Sub(t) > EventWindow {
			continue
		}
		g := groups[e.Reason]
		if g == nil {
			g = &reasonGroup{reason: e.Reason}
			groups[e.Reason] = g
		}
		g.events++
		if t.After(g.newest) {
			g.newest, g.sample = t, e
		}
		s.Counts["total"]++
		s.Counts["occurrences"] += e.occurrences()
	}
	s.Counts["reasons"] = len(groups)
	list := make([]*reasonGroup, 0, len(groups))
	for _, g := range groups {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].events != list[j].events {
			return list[i].events > list[j].events
		}
		return list[i].reason < list[j].reason
	})
	sev := SevInfo
	if s.Counts["total"] >= EventsWarnMin {
		sev = SevWarn
	}
	var fs []Finding
	for _, g := range list {
		io := g.sample.InvolvedObject
		f := Finding{Severity: sev, Kind: g.reason, Count: g.events,
			Message: fmt.Sprintf("%s/%s: %s", io.Kind, io.Name, capText(g.sample.Message))}
		if io.Name != "" {
			f.Object = &Object{Kind: io.Kind, Namespace: io.Namespace, Name: io.Name}
		}
		fs = append(fs, f)
	}
	if s.Counts["total"] > 0 {
		s.Severity = sev
	}
	s.Findings = sortFindings(fs)
	return s
}

func checkEvents(ctx context.Context, r Reader, o Options, now time.Time) (Section, error) {
	var evs []eventJSON
	trunc, err := listAll(ctx, r, eventsGVR, o.Namespace, kube.Selectors{Field: "type=Warning"}, EventPage, EventPages, func(raw json.RawMessage) {
		var e eventJSON
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		if o.Hide != nil && (o.Hide(e.Metadata.Namespace, e.Metadata.Name) || o.Hide(cmp.Or(e.InvolvedObject.Namespace, e.Metadata.Namespace), e.InvolvedObject.Name)) {
			return
		}
		evs = append(evs, e)
	})
	if err != nil {
		return Section{}, err
	}
	return summariseEvents(evs, now, trunc), nil
}
