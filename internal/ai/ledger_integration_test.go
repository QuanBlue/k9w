//go:build integration

// Two assistants share one daily token budget through the Secret k9w-ai-usage
// of a real API server, as two pods do (hack/replicas-it.sh sets up the Secret
// and the chart's Role):
//
//	K9W_IT_HOST=... K9W_IT_TOKEN=... K9W_IT_CA=... K9W_IT_NS=... \
//	go test -tags integration -run Integration ./internal/ai/

package ai

import (
	"os"
	"strconv"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestIntegrationSharedBudget(t *testing.T) {
	host, token, ca, ns := os.Getenv("K9W_IT_HOST"), os.Getenv("K9W_IT_TOKEN"), os.Getenv("K9W_IT_CA"), os.Getenv("K9W_IT_NS")
	if host == "" || token == "" || ns == "" {
		t.Skip("K9W_IT_* not set")
	}
	cfg := &rest.Config{Host: host, BearerToken: token, TLSClientConfig: rest.TLSClientConfig{CAFile: ca}}
	var clk func() time.Time
	replica := func() *env {
		b, err := store.NewSecretBackend(cfg, ns, store.AIUsageSecretName)
		if err != nil {
			t.Fatal(err)
		}
		e := newEnv(t, func(c *Config, o *Options) {
			o.Usage, o.UsageKind, o.Replicas = b, UsageSecret, 2
			c.Limits.TokensPerDay = 100
			if clk != nil {
				o.Now = clk
			}
		})
		e.prov.fallback = stepText("ok") // 15 tokens a call
		return e
	}
	a := replica()
	clk = a.clk.Now
	z := replica()
	z.clk = a.clk
	who := kube.Identity{Username: "it-" + strconv.FormatInt(time.Now().UnixNano(), 36), Groups: []string{"k9w:editor"}}

	// Alternate between the two: 7 turns of 15 tokens fit, the 8th does not.
	var refused int
	for i := range 10 {
		e := []*env{a, z}[i%2]
		d := last(e.ask(who, "", "q"))
		switch {
		case d.Code == "rate_limited":
			refused++
		case d.End != EndAnswer:
			t.Fatalf("turn %d: %+v", i, d)
		case i >= 7:
			t.Fatalf("turn %d passed the limit of the deployment", i)
		}
		e.svc.FlushUsage()
		a.clk.Advance(usageFresh)
	}
	if refused != 3 {
		t.Fatalf("refused %d turns", refused)
	}
	for _, e := range []*env{a, z} {
		if r := usageOf(e, who.Username); r.TokensToday != 7*15 {
			t.Fatalf("one total on every replica: %+v", r)
		}
	}
	// A replica that starts now holds the same limit.
	late := replica()
	late.clk = a.clk
	if d := last(late.ask(who, "", "q")); d.Code != "rate_limited" {
		t.Fatalf("after a restart: %+v", d)
	}
}
