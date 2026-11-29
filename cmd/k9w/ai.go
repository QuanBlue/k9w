package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
)

const aiUsage = `Usage:
  k9w ai check --ai-config PATH [--timeout 30s] [--model provider/model]

check sends one tiny request to every configured model (or the one named) and
prints one line each. Exit status: 0 all passed, 1 some failed, 2 usage or
configuration error.
`

// providerFactory builds the adapter of a provider; tests replace it.
type providerFactory func(*ai.ProviderConfig) (ai.Provider, error)

func realProvider(p *ai.ProviderConfig) (ai.Provider, error) { return p.NewProvider(nil) }

// aiCommand runs `k9w ai ...`.
func aiCommand(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runAI(ctx, args, stdout, stderr, getenv, realProvider)
}

// runAI is aiCommand with the context and the provider factory injected.
func runAI(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string, newProvider providerFactory) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, aiUsage)
		return 2
	}
	switch args[0] {
	case "check":
		return aiCheck(ctx, args[1:], stdout, stderr, getenv, newProvider)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, aiUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "k9w ai: unknown command %q\n\n%s", args[0], aiUsage)
		return 2
	}
}

// aiCheck implements `k9w ai check`.
func aiCheck(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string, newProvider providerFactory) int {
	fs := flag.NewFlagSet("ai check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("ai-config", getenv("K9W_AI_CONFIG"), "path to the AI assistant configuration (env K9W_AI_CONFIG)")
	timeout := fs.Duration("timeout", 30*time.Second, "time limit for each model")
	model := fs.String("model", "", "check only this model, as provider/model")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "k9w ai check: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *path == "" {
		fmt.Fprintln(stderr, "k9w ai check: --ai-config is required")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "k9w ai check: --timeout must be positive")
		return 2
	}
	cfg, err := ai.LoadConfig(*path, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "k9w ai check: %v\n", err)
		return 2
	}

	type target struct {
		ref string
		p   *ai.ProviderConfig
		m   *ai.ModelConfig
	}
	var targets []target
	if *model != "" {
		p, m, ok := cfg.Model(*model)
		if !ok {
			fmt.Fprintf(stderr, "k9w ai check: unknown model %q (use provider/model from the configuration)\n", *model)
			return 2
		}
		targets = append(targets, target{*model, p, m})
	} else {
		for i := range cfg.Providers {
			p := &cfg.Providers[i]
			for j := range p.Models {
				targets = append(targets, target{p.ID + "/" + p.Models[j].ID, p, &p.Models[j]})
			}
		}
	}
	width := 0
	for _, t := range targets {
		width = max(width, len(t.ref))
	}

	failed := false
	providers := map[string]ai.Provider{}
	for _, t := range targets {
		if ctx.Err() != nil {
			fmt.Fprintln(stderr, "k9w ai check: interrupted")
			return 1
		}
		prov, ok := providers[t.p.ID]
		if !ok {
			var err error
			if prov, err = newProvider(t.p); err != nil {
				fmt.Fprintf(stdout, "FAIL  %-*s  %v\n", width, t.ref, err)
				failed = true
				continue
			}
			providers[t.p.ID] = prov
		}
		if !checkModel(ctx, stdout, width, t.ref, t.m, prov, *timeout) {
			failed = true
		}
	}
	if failed {
		return 1
	}
	return 0
}

// checkModel sends the connectivity request and prints the result line.
func checkModel(ctx context.Context, stdout io.Writer, width int, ref string, m *ai.ModelConfig, prov ai.Provider, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	resp, err := prov.Complete(ctx, ai.Request{
		Model:     m.ID,
		Effort:    m.Effort,
		System:    "You are a connectivity check.",
		Messages:  []ai.Message{{Role: ai.RoleUser, Text: "Reply with the single word: ok"}},
		MaxTokens: 256,
	}, nil)
	took := time.Since(start).Round(time.Millisecond)
	if err != nil {
		var pe *ai.ProviderError
		switch {
		case errors.As(err, &pe):
			fmt.Fprintf(stdout, "FAIL  %-*s  %s: %s\n", width, ref, pe.Code, pe.Message)
		case errors.Is(err, context.DeadlineExceeded):
			fmt.Fprintf(stdout, "FAIL  %-*s  timeout: no answer within %s\n", width, ref, timeout)
		default:
			fmt.Fprintf(stdout, "FAIL  %-*s  %v\n", width, ref, err)
		}
		return false
	}
	fmt.Fprintf(stdout, "ok    %-*s  %6s  in=%d out=%d\n", width, ref, took, resp.Usage.InputTokens, resp.Usage.OutputTokens)
	return true
}
