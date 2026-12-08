package history

// The watches: one per kind, cluster-wide, with k9w's own credentials. The
// watches of the tables (internal/ws) belong to a user and carry rows, not
// objects, so they cannot serve this.

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Watch states of a kind (Status).
const (
	WatchStarting    = "starting"
	WatchOK          = "ok"
	WatchForbidden   = "forbidden"   // k9w may not list or watch it
	WatchUnavailable = "unavailable" // the cluster does not serve it, or does not answer
)

const pageSize = 100

// The waits of the watches; variables so that tests can shorten them.
var (
	retryRefused = 10 * time.Minute
	retryMax     = time.Minute
	// retryFirst is the first wait after a failure.
	retryFirst = time.Second
	// minWatch: a watch that ended sooner is not started again before it.
	minWatch = time.Second
	// watchAfter waits between retries and fast-ending watches; injectable for tests.
	watchAfter = time.After
)

// Status is the state of the watch of gvr; "" for a kind that is not recorded.
func (r *Recorder) Status(gvr kube.GVR) string {
	k, ok := Tracked(gvr)
	if !ok {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.status[k.GVR]; s != "" {
		return s
	}
	return WatchStarting
}

func (r *Recorder) setStatus(k Kind, s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status[k.GVR] = s
	if k.IsSecret() {
		switch s {
		case WatchOK:
			r.secretsAllowed = true
		case WatchForbidden:
			r.secretsAllowed = false
		}
	}
}

// Start watches every kind until ctx ends or Close; the Secrets only while
// their switch is on.
func (r *Recorder) Start(ctx context.Context) {
	if r == nil || r.client == nil {
		return
	}
	c, err := r.client()
	if err != nil {
		r.log.Warn("history: no client to watch with; changes outside k9w are not recorded", "err", err)
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()
	// Two lists at a time keep the memory of the start low.
	lists := make(chan struct{}, 2)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		lctx, done := context.WithTimeout(ctx, writeTimeout)
		latest, err := r.docs.latest(lctx)
		done()
		if err != nil {
			r.log.Warn("history: cannot read the stored history; changes made while k9w was down may be missed", "err", err)
		}
		r.mu.Lock()
		maps.Copy(r.stored, latest)
		r.mu.Unlock()
		for _, k := range Kinds {
			if !k.IsSecret() {
				r.wg.Go(func() { r.watch(ctx, c, k, lists) })
			}
		}
		r.followSetting(ctx, c, lists)
	}()
}

// watch lists and watches one kind for ever.
func (r *Recorder) watch(ctx context.Context, c *kube.Client, k Kind, lists chan struct{}) {
	delay := retryFirst
	for ctx.Err() == nil {
		started := time.Now()
		err := r.listAndWatch(ctx, c, k, lists)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > retryMax {
			delay = retryFirst
		}
		wait := delay
		se, ok := kube.AsStatus(err)
		switch {
		case ok && (se.Code == http.StatusForbidden || se.Code == http.StatusUnauthorized):
			r.setStatus(k, WatchForbidden)
			wait = retryRefused
			if k.IsSecret() {
				// An administrator turned this on and may be granting the
				// right now.
				wait = retryMax
			}
		case ok && se.Code == http.StatusNotFound:
			r.setStatus(k, WatchUnavailable)
			wait = retryRefused
		case ok && se.Code == http.StatusGone:
			// Too old a resourceVersion: list again.
		default:
			r.setStatus(k, WatchUnavailable)
			r.log.Debug("history: watch failed", "resource", k.GVR.String(), "err", err)
		}
		delay = min(2*delay, retryMax)
		select {
		case <-ctx.Done():
			return
		case <-watchAfter(wait):
		}
	}
}

func (r *Recorder) listAndWatch(ctx context.Context, c *kube.Client, k Kind, lists chan struct{}) error {
	rv, err := r.list(ctx, c, k, lists)
	if err != nil {
		return err
	}
	r.setStatus(k, WatchOK)
	for ctx.Err() == nil {
		w, err := c.WatchObjects(ctx, k.GVR, rv)
		if err != nil {
			return err
		}
		start := time.Now()
		for {
			typ, obj, err := w.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = w.Close()
				return err
			}
			if meta, _ := obj["metadata"].(map[string]any); meta != nil {
				if v, _ := meta["resourceVersion"].(string); v != "" {
					rv = v
				}
			}
			switch typ {
			case kube.Added, kube.Modified:
				r.Observe(k, obj)
			case kube.Deleted:
				r.Forget(k, obj)
			}
		}
		_ = w.Close()
		// A server that ends every watch at once is not asked in a loop.
		if time.Since(start) < minWatch {
			select {
			case <-ctx.Done():
			case <-watchAfter(minWatch):
			}
		}
	}
	return ctx.Err()
}

// list observes every object of k and forgets those that are gone.
func (r *Recorder) list(ctx context.Context, c *kube.Client, k Kind, lists chan struct{}) (rv string, err error) {
	select {
	case lists <- struct{}{}:
		defer func() { <-lists }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	seen := map[string]bool{}
	cont := ""
	for {
		pctx, cancel := context.WithTimeout(ctx, time.Minute)
		v, next, err := c.ObjectPage(pctx, k.GVR, pageSize, cont, func(o kube.Object) {
			key, _, _ := keyOf(k, o)
			seen[key] = true
			r.Observe(k, o)
		})
		cancel()
		if err != nil {
			return "", err
		}
		rv, cont = v, next
		if cont == "" {
			break
		}
	}
	prefix := k.GVR.Group + "/" + k.GVR.Resource + "/"
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.cache {
		if strings.HasPrefix(key, prefix) && !seen[key] {
			r.forget(key)
		}
	}
	return rv, nil
}
