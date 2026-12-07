package main

import (
	"context"
	"log"
	"math"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// dist summarises measured values.
type dist struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	Max float64 `json:"max"`
}

// summarize uses the nearest-rank percentile.
func summarize(v []float64) dist {
	if len(v) == 0 {
		return dist{}
	}
	s := slices.Clone(v)
	slices.Sort(s)
	rank := func(p float64) float64 { return s[min(len(s)-1, max(0, int(math.Ceil(p*float64(len(s))))-1))] }
	return dist{N: len(s), P50: round1(rank(0.5)), P95: round1(rank(0.95)), Max: round1(s[len(s)-1])}
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

type machine struct {
	CPU      string  `json:"cpu"`
	Cores    int     `json:"cores"`
	MemGiB   float64 `json:"memGiB"`
	Kernel   string  `json:"kernel"`
	LoadAvg  string  `json:"loadAvgAtStart"`
	Platform string  `json:"platform"`
}

func readMachine() machine {
	m := machine{Cores: runtime.NumCPU(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "model name" {
				m.CPU = strings.TrimSpace(v)
				break
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		m.MemGiB = round1(float64(statusKiB(b, "MemTotal")) / 1024 / 1024)
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		m.Kernel = strings.TrimSpace(string(b))
	}
	m.LoadAvg = loadAvg()
	return m
}

// waitQuiet waits, at most limit, until the 1 minute load average is below max,
// so that other work on the machine disturbs a measurement less.
func waitQuiet(ctx context.Context, max float64, limit time.Duration) error {
	if max <= 0 {
		return nil
	}
	deadline := time.Now().Add(limit)
	for said := false; load1(loadAvg()) >= max; said = true {
		if time.Now().After(deadline) {
			log.Printf("warning: the machine stayed busy (load %s); measuring anyway", loadAvg())
			return nil
		}
		if !said {
			log.Printf("waiting for the load average to fall below %.1f (now %s)", max, loadAvg())
		}
		if err := pause(ctx, 5*time.Second); err != nil {
			return err
		}
	}
	return nil
}

func load1(avg string) float64 {
	first, _, _ := strings.Cut(avg, " ")
	v, _ := strconv.ParseFloat(first, 64)
	return v
}

var loadavgPath = "/proc/loadavg"

func loadAvg() string {
	b, err := os.ReadFile(loadavgPath)
	if err != nil {
		return ""
	}
	f := strings.Fields(string(b))
	return strings.Join(f[:min(3, len(f))], " ")
}

func versions(ctx context.Context, c *cluster, k9w string) map[string]string {
	v := map[string]string{"go": runtime.Version(), "podsPerListPage": strconv.Itoa(100)}
	if out, err := exec.CommandContext(ctx, k9w, "version").Output(); err == nil {
		v["k9w"] = strings.TrimSpace(string(out))
	}
	if out, err := exec.CommandContext(ctx, "kwokctl", "--version").Output(); err == nil {
		v["kwokctl"] = strings.TrimSpace(string(out))
	}
	if sv, err := c.cs.Discovery().ServerVersion(); err == nil {
		v["kubernetes"] = sv.GitVersion
	}
	return v
}
