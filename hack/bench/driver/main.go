// Command driver is the load driver of hack/bench: it fills a kwok cluster,
// runs k9w against it with simulated viewers and writes what it measured as
// JSON. Run it through hack/bench/bench.sh (or `make bench`).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// preset is a cluster size.
type preset struct {
	Name       string  `json:"name"`
	Nodes      int     `json:"nodes"`
	Pods       int     `json:"pods"`
	Namespaces int     `json:"namespaces"`
	ChurnRate  float64 `json:"churnPerSec"` // pods created per second, and as many deleted
}

var presets = []preset{
	{Name: "small", Nodes: 10, Pods: 1000, Namespaces: 5, ChurnRate: 2},
	{Name: "medium", Nodes: 50, Pods: 5000, Namespaces: 20, ChurnRate: 5},
	{Name: "large", Nodes: 200, Pods: 20000, Namespaces: 50, ChurnRate: 20},
}

type options struct {
	kubeconfig string
	k9w        string
	port       int
	audit      string
	out        string
	viewers    []int
	duration   time.Duration
	browser    string // path of scroll.mjs; "" skips the browser run
	logs       string
	maxLoad    float64
	goMemLimit string // GOMEMLIMIT of k9w alone; "" leaves it to k9w
}

// report is the result file.
type report struct {
	Date     string            `json:"date"`
	Commit   string            `json:"commit"`
	Machine  machine           `json:"machine"`
	Version  map[string]string `json:"versions"`
	Settings struct {
		SteadySeconds float64 `json:"steadySeconds"`
		Port          int     `json:"port"`
		GoMemLimit    string  `json:"goMemLimit,omitempty"`
	} `json:"settings"`
	Presets []*presetResult `json:"presets"`
}

type presetResult struct {
	preset
	SetupSeconds float64         `json:"setupSeconds"` // to create the objects added by this preset
	PodBytes     int             `json:"podObjectBytes"`
	Scenarios    []*scenario     `json:"scenarios"`
	Browser      json.RawMessage `json:"browser,omitempty"`
}

var (
	runFunc   = run
	fatalFunc = log.Fatal
	// metricsWait is how long a run waits for metrics-server to see the pods.
	metricsWait = 3 * time.Minute
)

func main() {
	log.SetFlags(log.Ltime)
	if err := runFunc(os.Args[1:]); err != nil {
		fatalFunc(err)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	var o options
	var names, viewers, commit, browserPresets string
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "admin kubeconfig of the benchmark cluster")
	fs.StringVar(&o.k9w, "k9w", "bin/k9w", "k9w binary")
	fs.IntVar(&o.port, "port", 9106, "port k9w listens on (127.0.0.1)")
	fs.StringVar(&o.audit, "audit", "", "audit log of the API server")
	fs.StringVar(&o.out, "out", "", "result file (JSON)")
	fs.StringVar(&o.logs, "logs", "", "directory for the server logs")
	fs.StringVar(&o.browser, "browser", "", "path of scroll.mjs; empty skips the browser run")
	fs.StringVar(&browserPresets, "browser-presets", "large", "presets that get a browser run (comma separated)")
	fs.StringVar(&names, "presets", "small,medium", "cluster sizes, smallest first: small, medium, large")
	fs.StringVar(&viewers, "viewers", "1,10,50", "numbers of viewers")
	fs.StringVar(&commit, "commit", "unknown", "commit of the binary, for the result file")
	fs.DurationVar(&o.duration, "duration", time.Minute, "steady measuring window per scenario")
	fs.Float64Var(&o.maxLoad, "max-load", 0, "wait before each measurement until the 1 minute load average is below this (0: do not wait)")
	fs.StringVar(&o.goMemLimit, "k9w-gomemlimit", "", "GOMEMLIMIT set for the k9w process")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if o.kubeconfig == "" || o.audit == "" || o.out == "" {
		return errors.New("-kubeconfig, -audit and -out are required")
	}
	if o.logs == "" {
		o.logs = os.TempDir()
	}
	counts, err := parseCounts(viewers)
	if err != nil {
		return err
	}
	o.viewers = counts
	chosen, err := choosePresets(names)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cl, err := newCluster(o.kubeconfig)
	if err != nil {
		return err
	}
	rep := &report{Date: time.Now().UTC().Format(time.RFC3339), Commit: commit, Machine: readMachine()}
	rep.Settings.SteadySeconds = o.duration.Seconds()
	rep.Settings.Port = o.port
	rep.Settings.GoMemLimit = o.goMemLimit
	rep.Version = versions(ctx, cl, o.k9w)
	save := func() error { return writeJSON(o.out, rep) }

	for _, p := range chosen {
		pr := &presetResult{preset: p}
		rep.Presets = append(rep.Presets, pr)
		log.Printf("== preset %s: %d nodes, %d pods, %d namespaces", p.Name, p.Nodes, p.Pods, p.Namespaces)
		start := time.Now()
		if err := cl.fill(ctx, p); err != nil {
			return fmt.Errorf("fill %s: %w", p.Name, err)
		}
		pr.SetupSeconds = round1(time.Since(start).Seconds())
		if pr.PodBytes, err = cl.podBytes(ctx); err != nil {
			return err
		}
		log.Printf("cluster ready in %.0f s (a pod object is %d bytes)", pr.SetupSeconds, pr.PodBytes)
		// metrics-server needs two scrapes of the new pods before it reports them.
		if err := cl.waitMetrics(ctx, p.Pods, metricsWait); err != nil {
			log.Printf("warning: %v", err)
		}
		for _, n := range o.viewers {
			sc, err := runScenario(ctx, o, cl, p, n)
			if sc != nil {
				pr.Scenarios = append(pr.Scenarios, sc)
			}
			if serr := save(); serr != nil {
				return serr
			}
			if err != nil {
				return fmt.Errorf("%s, %d viewers: %w", p.Name, n, err)
			}
		}
		if o.browser != "" && slices.Contains(strings.Split(browserPresets, ","), p.Name) {
			b, err := runBrowser(ctx, o, cl, p)
			if err != nil {
				log.Printf("warning: browser run failed: %v", err)
				b, _ = json.Marshal(map[string]string{"error": err.Error()})
			}
			pr.Browser = b
			if err := save(); err != nil {
				return err
			}
		}
	}
	log.Printf("results: %s", o.out)
	return save()
}

func choosePresets(names string) ([]preset, error) {
	var out []preset
	for _, n := range strings.Split(names, ",") {
		i := slices.IndexFunc(presets, func(p preset) bool { return p.Name == strings.TrimSpace(n) })
		if i < 0 {
			return nil, fmt.Errorf("unknown preset %q", n)
		}
		out = append(out, presets[i])
	}
	// The cluster grows from one preset to the next.
	if !slices.IsSortedFunc(out, func(a, b preset) int { return a.Pods - b.Pods }) {
		return nil, errors.New("-presets must be listed smallest first")
	}
	return out, nil
}

func parseCounts(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("-viewers: invalid number %q", f)
		}
		out = append(out, n)
	}
	return out, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
