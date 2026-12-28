// Command safeguard-minimal runs the standalone minimal / autonomous-minimal
// agent harness from the command line.
//
// Local mode (runs in an isolated local working directory):
//
//	safeguard-minimal -prompt "你好" -format openai -base-url ... -key ... -model ...
//
// Sandbox mode (every bash and editor operation executes inside safeguard-runner):
//
//	safeguard-minimal -prompt "测试 example.com" -runner http://127.0.0.1:8789 -runner-token ... -task-id 123 \
//	  -allow-public-egress -preset autonomous-minimal
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/preset"
	"github.com/telagod/safeguard/kernel/runner"
	"github.com/telagod/safeguard/kernel/sandbox"
)

func main() {
	var (
		promptText  = flag.String("prompt", "", "user task prompt (or read from stdin)")
		presetName  = flag.String("preset", "minimal", "preset: minimal | autonomous-minimal | path/to/preset.yml")
		format      = flag.String("format", "openai", "llm wire format: openai | anthropic")
		baseURL     = flag.String("base-url", os.Getenv("OPENAI_BASE_URL"), "LLM base URL")
		apiKey      = flag.String("key", firstEnv("OPENAI_API_KEY", "DEEPSEEK_API_KEY", "ANTHROPIC_API_KEY"), "LLM API key")
		model       = flag.String("model", firstEnv("LLM_MODEL", "OPENAI_MODEL"), "model name")
		sessionDir  = flag.String("session-dir", "", "directory for JSONL session logs (empty = memory)")
		cwd         = flag.String("cwd", "", "working directory (default current directory)")
		runnerURL   = flag.String("runner", "", "safeguard-runner URL (enables sandbox execution)")
		runnerToken = flag.String("runner-token", os.Getenv("SAFEGUARD_RUNNER_TOKEN"), "runner bearer token")
		taskID      = flag.String("task-id", "", "sandbox task id on the runner")
		runDir      = flag.String("run-dir", "", "runner run leaf (optional)")
		scopes      = flag.String("scope-domains", "", "comma-separated allowed egress domains (empty + allow-public-egress = public internet)")
		scopeCIDRs  = flag.String("scope-cidrs", "", "comma-separated allowed egress CIDRs")
		allowPublic = flag.Bool("allow-public-egress", true, "allow public internet egress from sandbox")
		maxDuration = flag.Duration("max-duration", 30*time.Minute, "max total run duration")
		auto        = flag.Bool("auto", false, "long-chain fully autonomous mode (auto-continue until proven DONE, no extra tools)")
		maxRounds   = flag.Int("max-rounds", 60, "max autonomous turns when -auto is set")
		targetDom   = flag.String("target-domain", "", "target root domain auto-allowed in sandbox egress (includes subdomains, no approval)")
	)
	flag.Parse()

	if *promptText == "" {
		b, _ := os.ReadFile("/dev/stdin")
		*promptText = strings.TrimSpace(string(b))
	}
	if *promptText == "" || *model == "" || *apiKey == "" {
		fmt.Fprintln(os.Stderr, "usage: safeguard-minimal -prompt <task> -model <model> -key <apikey> [-format openai|anthropic] [-base-url URL] [-runner URL -task-id ID]")
		os.Exit(2)
	}

	p, err := resolvePreset(*presetName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "preset error:", err)
		os.Exit(1)
	}

	prov, err := llm.NewProvider(llm.ProviderConfig{
		Format: llm.Format(*format), BaseURL: *baseURL, APIKey: *apiKey, Model: *model,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "provider error:", err)
		os.Exit(1)
	}
	prov = llm.WithRetry(prov, llm.RetryPolicy())

	deps := preset.BuildDeps{
		Provider:   prov,
		Model:      *model,
		SessionDir: *sessionDir,
		CWD:        *cwd,
		RawOnEvent: makePrinter(),
	}
	if *targetDom != "" {
		*scopes = strings.TrimSpace(*scopes + "," + strings.TrimPrefix(*targetDom, "*."))
	}
	if *runnerURL != "" {
		deps.SandboxRunner = &sandbox.RunnerClient{
			BaseURL: *runnerURL, Token: *runnerToken, TaskID: *taskID, RunDir: *runDir,
			ScopeDomains:      splitCSV(*scopes),
			ScopeCIDRs:        splitCSV(*scopeCIDRs),
			AllowPublicEgress: *allowPublic,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), *maxDuration)
	defer cancel()
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *auto {
		r := runner.New(runner.Config{MaxRounds: *maxRounds, MaxDuration: *maxDuration}, deps)
		exitCode := 0
		for item, err := range r.Run(ctx, *promptText) {
			if err != nil {
				fmt.Fprintln(os.Stderr, "\n[error]", err)
				os.Exit(1)
			}
			if item.Agent != nil {
				ev := *item.Agent
				if ev.Kind == kagent.EventTextDelta {
					fmt.Print(ev.Text)
				} else if ev.Kind == kagent.EventToolCall {
					fmt.Fprintf(os.Stderr, "\n[$] %s %s\n", ev.Call.Name, ev.Call.ArgumentsJSON)
				}
			}
			if item.Status != nil {
				switch item.Status.Kind {
				case "verify", "nudge":
					fmt.Fprintf(os.Stderr, "\n[autonomous %s]\n", item.Status.Kind)
				}
			}
			if item.Result != nil {
				fmt.Println()
				fmt.Fprintf(os.Stderr, "\n[result] done=%v rounds=%d stop=%s\n", item.Result.Done, item.Result.Rounds, item.Result.StopReason)
				if !item.Result.Done {
					exitCode = 1
				}
			}
		}
		os.Exit(exitCode)
	}

	built, err := preset.Build(p, deps)
	if err != nil {
		fmt.Fprintln(os.Stderr, "build error:", err)
		os.Exit(1)
	}
	defer built.Close()

	for ev, err := range built.Agent.Prompt(ctx, *promptText) {
		if err != nil {
			fmt.Fprintln(os.Stderr, "\n[error]", err)
			os.Exit(1)
		}
		_ = ev
	}
	fmt.Println()
}

func resolvePreset(spec string) (*preset.Preset, error) {
	switch spec {
	case "minimal":
		return preset.Minimal(), nil
	case "autonomous-minimal":
		return preset.Autonomous(), nil
	default:
		b, err := os.ReadFile(spec)
		if err != nil {
			return nil, err
		}
		return preset.Parse(b)
	}
}

func makePrinter() func(ev kagent.Event) {
	return func(ev kagent.Event) {
		switch ev.Kind {
		case kagent.EventTextDelta:
			fmt.Print(ev.Text)
		case kagent.EventToolCall:
			fmt.Fprintf(os.Stderr, "\n[$] %s %s\n", ev.Call.Name, ev.Call.ArgumentsJSON)
		case kagent.EventTurnEnd:
			if ev.Reason.Kind != "completed" {
				fmt.Fprintf(os.Stderr, "\n[%s] %s\n", ev.Reason.Kind, ev.Reason.Kind)
			}
		}
	}
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
