package kube

// Reads for the cluster diagnostic (internal/diag): the latency and failures
// of the requests this client made, raw lists with a page limit, and the
// text of the API server's health endpoints. Every read goes through the
// identity's own client, so the answers are what that user may read.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	reqWindow = 5 * time.Minute
	reqRing   = 256
)

// ReqStats summarises the requests of one client in the last few minutes.
type ReqStats struct {
	N      int           // requests in the window
	Errors int           // transport failures and 5xx answers
	P50    time.Duration // time until the response headers came
	P95    time.Duration
}

type reqSample struct {
	at  time.Time
	d   time.Duration
	bad bool
}

// reqLog is a ring of the latest request outcomes.
type reqLog struct {
	mu   sync.Mutex
	buf  [reqRing]reqSample
	next int
	n    int
}

// record notes one request. A request the caller gave up on is not the API
// server's failure and is left out.
func (l *reqLog) record(start time.Time, resp *http.Response, err error, ctx context.Context) {
	s := reqSample{at: start, d: time.Since(start)}
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return
		}
		s.bad = true
	case resp.StatusCode >= 500 && resp.StatusCode != http.StatusNotImplemented:
		s.bad = true
	}
	l.mu.Lock()
	l.buf[l.next] = s
	l.next = (l.next + 1) % reqRing
	l.n = min(l.n+1, reqRing)
	l.mu.Unlock()
}

func (l *reqLog) stats(now time.Time) ReqStats {
	l.mu.Lock()
	var ds []time.Duration
	var out ReqStats
	for i := 0; i < l.n; i++ {
		s := l.buf[i]
		if now.Sub(s.at) > reqWindow {
			continue
		}
		out.N++
		if s.bad {
			out.Errors++
		}
		ds = append(ds, s.d)
	}
	l.mu.Unlock()
	if len(ds) > 0 {
		slices.Sort(ds)
		out.P50 = ds[(len(ds)-1)/2]
		out.P95 = ds[min(len(ds)-1, (len(ds)*95+99)/100-1)]
	}
	return out
}

// RequestStats reports the latency and failures of this client's requests of
// the last five minutes (watches excluded).
func (c *Client) RequestStats() ReqStats { return c.reqs.stats(time.Now()) }

// RawList is one page of a list, its items undecoded.
type RawList struct {
	Continue string
	Items    []json.RawMessage
}

// ListPage reads one page of gvr in ns ("" = all namespaces) as plain JSON
// objects, at most limit items. cont is the token of the previous page.
func (c *Client) ListPage(ctx context.Context, gvr GVR, ns string, sel Selectors, limit int, cont string) (*RawList, error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	sel.apply(q)
	if cont != "" {
		q.Set("continue", cont)
	}
	var l struct {
		Metadata struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []json.RawMessage `json:"items"`
	}
	if err := getJSON(ctx, c, gvr.path(ns), q, "application/json", &l); err != nil {
		return nil, err
	}
	return &RawList{Continue: l.Metadata.Continue, Items: l.Items}, nil
}

const maxHealthBody = 16 << 10

// HealthText reads a health endpoint of the API server (/readyz?verbose,
// /livez?verbose) and returns its status code and text. A failing check
// answers 500 with the list of checks, so a non-2xx status is not an error;
// only a transport failure is.
func (c *Client) HealthText(ctx context.Context, path string) (int, string, error) {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	u := c.base.JoinPath(path)
	u.RawQuery = "verbose"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Accept", "text/plain")
	start := time.Now()
	resp, err := c.hc.Do(req)
	c.reqs.record(start, resp, err, ctx)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxHealthBody))
	return resp.StatusCode, string(b), nil
}
