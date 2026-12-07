package ai

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// A Prometheus whose client cannot be built (a CA that is no certificate, in a
// configuration that was never checked) switches the tool off instead of
// failing the turn.
func TestC4AIB_MetricsToolOffWhenTheClientCannotBeBuilt(t *testing.T) {
	prom := newFakeProm(t)
	e := newEnv(t, func(c *Config, o *Options) {
		pc := testPromConfig(prom.srv.URL)
		pc.CAPEM = "not a certificate"
		c.Metrics.Prometheus = pc
	})
	e.script(stepText("hi"))
	wantShape(t, e.ask(idAlice, "", "hello"), "conv text done:answer")
	if slices.ContainsFunc(e.prov.req(0).Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("the metrics tool is offered without a client")
	}
	if n := len(prom.requests()); n != 0 {
		t.Errorf("Prometheus was asked %d times", n)
	}
}

func TestC4AIB_CheckMetricsRefusesAnUnusableTypedSecret(t *testing.T) {
	e := newAdminEnv(t, nil)
	_, err := e.adm.CheckMetrics(context.Background(), MetricsCheck{URL: "http://prom:9090", AuthType: PromAuthBearer, Secret: "bad\x01secret"})
	var me *ModelsError
	if !errors.As(err, &me) || !me.Invalid || me.Message != ErrInvalidKey.Error() || strings.Contains(me.Message, "bad") {
		t.Errorf("%v", err)
	}
}
