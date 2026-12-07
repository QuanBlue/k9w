package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The server allows 16 sockets per user. Dev mode has one user, so more
// viewers than that sign in as several accounts (local mode).
var (
	maxPerUser      = 16
	viewersPerUser  = 10
	loadTimeout     = 3 * time.Minute
	warmup          = 5 * time.Second
	probeEvery      = 2 * time.Second
	idlePause       = 3 * time.Second
	postWindowPause = 2 * time.Second
	probeTailMargin = 5 * time.Second
	nodeBin         = "node"
	mkdirTemp       = os.MkdirTemp
)

// scenario is one measurement: n viewers of the pods of all namespaces.
type scenario struct {
	Viewers int    `json:"viewers"`
	Mode    string `json:"mode"`  // "dev", or "accounts" (local mode)
	Users   int    `json:"users"` // each user has a watch and a cached table of its own

	IdleRSSMiB   float64 `json:"idleRssMiB"`   // server started, nobody connected
	SteadyRSSMiB float64 `json:"steadyRssMiB"` // median in the steady window
	PeakRSSMiB   float64 `json:"peakRssMiB"`   // high-water mark from the first subscription on
	CPUPercent   float64 `json:"cpuPercent"`   // steady window; 100 is one core

	ColdFirstRowsMs dist `json:"coldFirstRowsMs"` // first viewer of a user: the watch has to list
	ColdFullMs      dist `json:"coldFullTableMs"`
	WarmFirstRowsMs dist `json:"warmFirstRowsMs"` // the others, subscribing at once to a cached table
	WarmFullMs      dist `json:"warmFullTableMs"`
	RowsPerViewer   int  `json:"rowsInFirstSnapshot"`
	NeverLoaded     int  `json:"viewersNeverLoaded,omitempty"`

	LatencyMs     dist    `json:"watchLatencyMs"` // pod create request sent to row received
	CreateMs      dist    `json:"probeCreateMs"`  // the create request itself, part of the latency
	ProbesMissed  int     `json:"probeEventsMissed"`
	BytesPerSec   float64 `json:"wsBytesPerSecPerViewer"`
	FramesPerSec  float64 `json:"wsFramesPerSecPerViewer"`
	DiffShare     float64 `json:"diffByteShare"` // the rest is snapshots sent again after a drop
	MaxFrameBytes int     `json:"maxFrameBytes"`

	ChurnPerSec     float64        `json:"churnCreatedPerSec"` // achieved
	Drops           map[string]int `json:"viewerDrops,omitempty"`
	DropsInWindow   int            `json:"viewerDropsInWindow"`
	SlowClientDrops int            `json:"serverSlowClientDrops"`

	APILoad   apiCounts `json:"apiRequestsWhileLoading"`
	APISteady apiCounts `json:"apiRequestsSteady"`
	LoadStart string    `json:"loadAvgAtStart"` // of the whole machine, the fake cluster included
	LoadEnd   string    `json:"loadAvgAtEnd"`
}

// quietLimit is how long a measurement waits for a quiet machine (-max-load).
var quietLimit = 10 * time.Minute

func median(v []float64) float64 { return summarize(v).P50 }

func runScenario(ctx context.Context, o options, cl *cluster, p preset, n int) (*scenario, error) {
	name := fmt.Sprintf("%s-%d", p.Name, n)
	sc := &scenario{Viewers: n, Mode: "dev", Users: 1}
	args := []string{"--dev-kubeconfig=" + o.kubeconfig}
	var users []string
	password := randomPassword()
	if n > maxPerUser {
		sc.Mode, sc.Users = "accounts", (n+viewersPerUser-1)/viewersPerUser
		dir, err := mkdirTemp("", "k9w-bench-users-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		file := filepath.Join(dir, "users.json")
		for i := range sc.Users {
			u := fmt.Sprintf("bench%d", i+1)
			cmd := exec.CommandContext(ctx, o.k9w, "user", "add", u, "--group", "k9w:viewer", "--password", "--users-file", file)
			cmd.Stdin = strings.NewReader(password + "\n")
			if out, err := cmd.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("user add: %v: %s", err, out)
			}
			users = append(users, u)
		}
		// A new install gives viewers no namespace until an administrator assigns
		// some: give the group all namespaces, as dev mode reads them.
		cmd := exec.CommandContext(ctx, o.k9w, "cluster", "access", "default", "--set", "-", "--users-file", file)
		cmd.Stdin = strings.NewReader(`[{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]}]`)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("cluster access: %v: %s", err, out)
		}
		args = []string{"--kubeconfig=" + o.kubeconfig, "--users-file=" + file}
	}
	log.Printf("-- %s: %d viewers, %s mode, %d user(s)", p.Name, n, sc.Mode, sc.Users)

	if err := waitQuiet(ctx, o.maxLoad, quietLimit); err != nil {
		return nil, err
	}
	sc.LoadStart = loadAvg()
	srv, err := startServer(ctx, o, name, args...)
	if err != nil {
		return nil, err
	}
	defer srv.stop()
	if err := pause(ctx, idlePause); err != nil {
		return nil, err
	}
	sc.IdleRSSMiB = round1(float64(srv.memKiB("VmRSS")) / 1024)

	wsURL := "ws" + strings.TrimPrefix(srv.base, "http") + "/ws"
	headers := []http.Header{{"Origin": {srv.base}}}
	if users != nil {
		headers = nil
		for _, u := range users {
			cookie, err := login(ctx, srv.base, u, password)
			if err != nil {
				return nil, err
			}
			headers = append(headers, http.Header{"Origin": {srv.base}, "Cookie": {cookie}})
		}
	}
	// The memory of the password hashes is not what is measured here.
	if err := srv.resetPeak(); err != nil {
		log.Printf("warning: cannot reset the peak RSS: %v", err)
	}

	viewers := make([]*viewer, n)
	for i := range viewers {
		viewers[i] = newViewer(wsURL, headers[i%len(headers)])
	}
	vctx, closeViewers := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { closeViewers(); wg.Wait() }()
	connect := func(vs []*viewer) {
		for _, v := range vs {
			wg.Go(func() { v.run(vctx) })
		}
		deadline := time.After(loadTimeout)
		for _, v := range vs {
			select {
			case <-v.loaded:
			case <-deadline:
				return
			case <-ctx.Done():
				return
			}
		}
	}

	offset := fileSize(o.audit)
	loadStart := time.Now()
	connect(viewers[:sc.Users]) // one per user: cold watches
	connect(viewers[sc.Users:]) // the rest: cached tables
	loadEnd := time.Now()
	var coldFirst, coldFull, warmFirst, warmFull []float64
	for i, v := range viewers {
		v.mu.Lock()
		select {
		case <-v.loaded:
			if i < sc.Users {
				coldFirst, coldFull = append(coldFirst, ms(v.firstRows)), append(coldFull, ms(v.fullTable))
				sc.RowsPerViewer = v.rows
			} else {
				warmFirst, warmFull = append(warmFirst, ms(v.firstRows)), append(warmFull, ms(v.fullTable))
			}
		default:
			sc.NeverLoaded++
		}
		v.mu.Unlock()
	}
	sc.ColdFirstRowsMs, sc.ColdFullMs = summarize(coldFirst), summarize(coldFull)
	sc.WarmFirstRowsMs, sc.WarmFullMs = summarize(warmFirst), summarize(warmFull)
	log.Printf("loaded: cold first rows %.0f ms, full table %.0f ms; %d viewers never loaded", sc.ColdFirstRowsMs.P50, sc.ColdFullMs.P50, sc.NeverLoaded)
	if sc.APILoad, err = auditSince(o.audit, offset, loadStart, loadEnd); err != nil {
		return sc, err
	}

	churnStart := time.Now()
	stopChurn := cl.churn(ctx, p)
	stopped := false
	defer func() {
		if !stopped {
			stopChurn()
		}
	}()
	if err := pause(ctx, warmup); err != nil {
		return sc, err
	}

	offset = fileSize(o.audit)
	dropsBefore := countDrops(viewers)
	for _, v := range viewers {
		v.setCounting(true)
	}
	window := srv.sample()
	cpu0, t0 := srv.cpuTime(), time.Now()
	probes := cl.probes(ctx, name, p, o.duration-probeTailMargin)
	err = pause(ctx, o.duration)
	cpu1, t1 := srv.cpuTime(), time.Now()
	for _, v := range viewers {
		v.setCounting(false)
	}
	rss := window.finish()
	sent := <-probes
	if err != nil {
		return sc, err
	}
	sc.SteadyRSSMiB = median(rss)
	sc.CPUPercent = round1(100 * (cpu1 - cpu0).Seconds() / t1.Sub(t0).Seconds())
	sc.DropsInWindow = countDrops(viewers) - dropsBefore
	if err := pause(ctx, postWindowPause); err != nil {
		return sc, err
	}
	sc.PeakRSSMiB = round1(float64(srv.memKiB("VmHWM")) / 1024)
	if sc.APISteady, err = auditSince(o.audit, offset, t0, t1); err != nil {
		return sc, err
	}
	created, _ := stopChurn()
	stopped = true
	sc.ChurnPerSec = round1(float64(created) / time.Since(churnStart).Seconds())
	cl.deleteKind(ctx, p, kindProbe)

	var latency, create []float64
	var total, diff int64
	var frames int64
	sc.Drops = map[string]int{}
	for _, v := range viewers {
		v.mu.Lock()
		total += v.bytes
		diff += v.byType["diff"]
		frames += v.frames
		sc.MaxFrameBytes = max(sc.MaxFrameBytes, v.maxFrame)
		for k, c := range v.drops {
			sc.Drops[k] += c
		}
		for _, pr := range sent {
			if at, ok := v.seen[pr.name]; ok {
				latency = append(latency, ms(at.Sub(pr.at)))
			} else {
				sc.ProbesMissed++
			}
		}
		v.mu.Unlock()
	}
	for _, pr := range sent {
		create = append(create, ms(pr.took))
	}
	sc.LatencyMs, sc.CreateMs = summarize(latency), summarize(create)
	sc.BytesPerSec = round1(float64(total) / t1.Sub(t0).Seconds() / float64(n))
	sc.FramesPerSec = round2(float64(frames) / t1.Sub(t0).Seconds() / float64(n))
	if total > 0 {
		sc.DiffShare = round2(float64(diff) / float64(total))
	}
	sc.SlowClientDrops = srv.logCount("dropping slow websocket client")
	sc.LoadEnd = loadAvg()
	log.Printf("steady: RSS %.0f MiB (peak %.0f), CPU %.0f%%, latency p50 %.0f ms p95 %.0f ms (%d missed), %.0f KiB/s per viewer, %d drops",
		sc.SteadyRSSMiB, sc.PeakRSSMiB, sc.CPUPercent, sc.LatencyMs.P50, sc.LatencyMs.P95, sc.ProbesMissed, sc.BytesPerSec/1024, sc.DropsInWindow)
	return sc, nil
}

func countDrops(vs []*viewer) int {
	n := 0
	for _, v := range vs {
		v.mu.Lock()
		for _, c := range v.drops {
			n += c
		}
		v.mu.Unlock()
	}
	return n
}

type probe struct {
	name string
	at   time.Time     // the create request was sent
	took time.Duration // until it was answered
}

// probes creates a pod every probeEvery for d and reports when each was sent.
func (c *cluster) probes(ctx context.Context, run string, p preset, d time.Duration) <-chan []probe {
	out := make(chan []probe, 1)
	go func() {
		var sent []probe
		defer func() { out <- sent }()
		end := time.Now().Add(d)
		for i := 0; time.Now().Before(end); i++ {
			if pause(ctx, probeEvery) != nil {
				return
			}
			pod := benchPod("bench-probe-"+run+"-"+strconv.Itoa(i), probeNS, nodeName(i%p.Nodes), kindProbe, i)
			at := time.Now()
			if err := c.create(ctx, pod); err != nil {
				log.Printf("probe: %v", err)
				continue
			}
			sent = append(sent, probe{pod.Name, at, time.Since(at)})
		}
	}()
	return out
}

// runBrowser measures the page itself with scroll.mjs, while pods churn.
func runBrowser(ctx context.Context, o options, cl *cluster, p preset) (json.RawMessage, error) {
	log.Printf("-- %s: browser run", p.Name)
	if err := waitQuiet(ctx, o.maxLoad, quietLimit); err != nil {
		return nil, err
	}
	loadStart := loadAvg()
	srv, err := startServer(ctx, o, p.Name+"-browser", "--dev-kubeconfig="+o.kubeconfig)
	if err != nil {
		return nil, err
	}
	defer srv.stop()
	stop := cl.churn(ctx, p)
	defer stop()
	bctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(bctx, nodeBin, o.browser)
	cmd.Env = append(os.Environ(), "BENCH_URL="+srv.base, "BENCH_PODS="+strconv.Itoa(p.Pods))
	var stdout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w", o.browser, err)
	}
	var res map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return nil, fmt.Errorf("%s did not print JSON: %w", o.browser, err)
	}
	res["serverPeakRssMiB"] = round1(float64(srv.memKiB("VmHWM")) / 1024)
	res["serverSlowClientDrops"] = srv.logCount("dropping slow websocket client")
	res["loadAvgAtStart"], res["loadAvgAtEnd"] = loadStart, loadAvg()
	return json.Marshal(res)
}

// randomPassword must not hold a user name: with a "bench-" prefix, a random
// part that began with the user's digit ("bench-2…" for bench2) was refused,
// since k9w ignores the dash when it looks for the name.
func randomPassword() string {
	return "pw-" + rand.Text()
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// pause is sleep; tests replace it to end the run at a given pause.
var pause = func(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
