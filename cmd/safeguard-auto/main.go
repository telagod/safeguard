// Command safeguard-auto runs an explicitly authorized task through safeguard-runner.
// Example with strict protocol-3 leases:
//
//	safeguard-auto -target example.com -model kimi-k3 -key $LLM_KEY \
//	  -runner http://127.0.0.1:8789 -runner-token $SAFEGUARD_RUNNER_TOKEN \
//	  -task-id 123 -strict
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

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/orch"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

func main() {
	var (
		target      = flag.String("target", "", "授权目标（域名/IP/URL，可用逗号或空格分隔多个）")
		promptText  = flag.String("prompt", "", "任务目标（留空用默认高价值目标）")
		format      = flag.String("format", "openai", "LLM wire format: openai | anthropic")
		baseURL     = flag.String("base-url", os.Getenv("OPENAI_BASE_URL"), "LLM base URL")
		apiKey      = flag.String("key", firstEnv("OPENAI_API_KEY", "DEEPSEEK_API_KEY", "ANTHROPIC_API_KEY"), "LLM API key")
		model       = flag.String("model", firstEnv("LLM_MODEL", "OPENAI_MODEL"), "LLM model name")
		runnerURL   = flag.String("runner", "", "safeguard-runner 地址（必填）")
		runnerToken = flag.String("runner-token", os.Getenv("SAFEGUARD_RUNNER_TOKEN"), "runner token")
		taskID      = flag.String("task-id", "", "runner 任务 ID（必填）")
		runDir      = flag.String("run-dir", "main", "runner run leaf（默认 main，所有 agent 共享）")
		policyRev   = flag.Int64("policy-revision", 1, "沙箱策略版本号（strict 协议 3 租约用）")
		strict      = flag.Bool("strict", true, "runner 为 run_isolation=required 严格模式（走 /v2 协议 3 租约）")
		scopeDoms   = flag.String("scope-domains", "", "额外放行的域名（逗号分隔，自动含子域名；默认从 target 推导）")
		scopeCIDRs  = flag.String("scope-cidrs", "", "放行的 IP 网段（逗号分隔）")
		allowPublic = flag.Bool("allow-public-egress", false, "是否允许沙箱访问任意公网地址（默认 false，只允许目标 scope）")
		maxRounds   = flag.Int("max-rounds", 80, "最大轮数")
		maxDuration = flag.Duration("max-duration", 2*time.Hour, "最长运行时间")
		workDir     = flag.String("workdir", "", "运行输出目录（默认 ./safeguard-runs/<时间戳>）")
	)
	flag.Parse()

	if strings.TrimSpace(*target) == "" || *model == "" || *apiKey == "" ||
		strings.TrimSpace(*runnerURL) == "" || strings.TrimSpace(*taskID) == "" {
		fmt.Fprintln(os.Stderr, "用法: safeguard-auto -target example.com -model <model> -key <apikey> -runner URL -task-id ID [-base-url URL]")
		os.Exit(2)
	}

	if *workDir == "" {
		*workDir = fmt.Sprintf("safeguard-runs/%s", time.Now().Format("20060102-150405"))
	}
	prov, err := llm.NewProvider(llm.ProviderConfig{
		Format: llm.Format(*format), BaseURL: *baseURL, APIKey: *apiKey, Model: *model,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "模型初始化失败:", err)
		os.Exit(1)
	}
	prov = llm.WithRetry(prov, llm.RetryPolicy())

	brief := orch.Brief{
		Target:            *target,
		Prompt:            *promptText,
		ScopeCIDRs:        splitCSV(*scopeCIDRs),
		AllowPublicEgress: allowPublic,
	}
	if strings.TrimSpace(*scopeDoms) != "" {
		brief.ScopeDomains = splitCSV(*scopeDoms)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	prodCfg := prodsandbox.PanelConfig{
		RunnerURL: *runnerURL, RunnerToken: *runnerToken,
		RunIsolation: prodsandbox.ModeRequired,
	}
	if !*strict {
		prodCfg.RunIsolation = prodsandbox.IsolationShared
	}
	// 独立 CLI 没有 panel 数据库，无法核验 panel 授权。操作者显式指定
	// -runner、-task-id 和 -target 即授权该单任务，取消 context 即撤销授权。
	prodClient, err := prodsandbox.NewPolicyClient(prodCfg, func(ctx context.Context, _ string, _ int64) error {
		return ctx.Err()
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "runner client 初始化失败:", err)
		os.Exit(1)
	}
	healthCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	h, err := prodClient.Health(healthCtx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "runner 健康检查失败:", err)
		os.Exit(1)
	}
	if !h.OK || !h.Docker || (*strict && h.RunIsolation != prodsandbox.ModeRequired) {
		fmt.Fprintf(os.Stderr, "runner 不满足运行要求 (ok=%t docker=%t run_isolation=%q strict=%t)\n", h.OK, h.Docker, h.RunIsolation, *strict)
		os.Exit(1)
	}
	backend, err := orch.NewBackend(orch.BackendConfig{
		TaskID: *taskID, RunDir: *runDir, RootDir: "/workspace/" + *runDir,
		ProdClient: prodClient, PolicyRevision: *policyRev,
		ScopeDomains: brief.ScopeDomains, ScopeCIDRs: brief.ScopeCIDRs,
		AllowPublicEgress: *allowPublic, MaxTimeoutMS: 300_000,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "后端初始化失败:", err)
		os.Exit(1)
	}

	o, err := orch.New(orch.Config{
		WorkDir: *workDir, Provider: prov, Model: *model, Backend: backend,
		MaxRounds: *maxRounds, MaxDuration: *maxDuration,
		OnEvent: func(ev orch.Event) {
			switch ev.Kind {
			case "round_start":
				fmt.Fprintf(os.Stderr, "\n── 第 %d 轮 ──\n", ev.Round)
			case "claim", "restart":
				fmt.Fprintf(os.Stderr, "\n[%s] %s\n", ev.Kind, ev.Message)
			case "verify":
				fmt.Fprintf(os.Stderr, "\n[宿主] %s\n", ev.Message)
			}
		},
	}, brief)
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}
	defer o.Close()

	fmt.Fprintf(os.Stderr, "目标：%s\n输出目录：%s\n", *target, *workDir)
	rep, err := o.Run(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "运行出错:", err)
		os.Exit(1)
	}
	fmt.Println()
	md, err := os.ReadFile(*workDir + "/report.md")
	if err == nil {
		fmt.Println(string(md))
	} else {
		fmt.Println(rep.SummaryLine)
	}
	fmt.Fprintf(os.Stderr, "\n报告已写入 %s/report.md 和 %s/open_leads.md\n", *workDir, *workDir)
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
