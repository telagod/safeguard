# kernel — Minimal Agent Harness (Go)

A self-contained, MIT-licensed agent harness written from scratch in Go with **no external agent framework dependencies** (stdlib + `x/sys` + `creack/pty` for local PTY).

Its design and minimal preset mirror DeepSeek Harness (`dsh`) **极简模式 (`minimal`)**: cutting the composition manifest, never splitting the loop.

## What "minimal" means here

| Aspect | `minimal` preset | DSH `minimal` preset |
|---|---|---|
| System prompt | Fixed complete persona (`You are a helpful software engineer assistant.`), no runtime-context snapshots or global identity appended | Identical (`complete: true`, `includeRuntimeContext: false`) |
| Advertised tools | Exactly 2: persistent `bash` and `str_replace_editor` | Exactly 2: persistent `bash` and `str_replace_editor` |
| Loop | Same `agent.Agent` loop used by every preset | Same `dsh-agent-loop` used by every preset |
| Compaction | Absent by default row; mounted only if enabled | Absent (list row absent) |
| Skills / subagents / plan / approvals | Not mounted in `minimal` | Not mounted |
| Approval | None — tools run immediately; **safety comes from the execution backend** (sandbox / runner / FS root) | `danger-full-access` in `sdk-minimal`, local sandbox otherwise |

## Packages

| Package | Role |
|---|---|
| `kernel/llm` | Vendor-neutral messages, tool calls, thinking blocks, streaming events; OpenAI Chat Completions and Anthropic Messages SSE providers; retry wrapper |
| `kernel/tool` | Fail-closed `Tool` contract, concurrency classification (`ConcurrencySafe`), JSON schema validation, `Registry`, `ExecuteBatch`, `Hooks` |
| `kernel/tools` | Built-in `bash` (owner-scoped persistent PTY shell with command markers, 300s timeout, 16k output clip) and `str_replace_editor` (`view/create/str_replace/insert`, absolute paths, atomic writes) |
| `kernel/session` | Append-only JSONL session log, surface projection (`user/message`, `assistant/message`, `tool/result`), surface `replace` for compaction, crash-repair closers on reopen (`interrupted`) |
| `kernel/agent` | `ReactLoopAgent`-style driver: turn/step loop, inbox (`next-turn` / `next-step` steer/followup/inject), rolling parallel tool pool with model-order result commits, synthetic `aborted before dispatch` results on cancellation |
| `kernel/preset` | Declarative YAML/JSON preset manifests (`Row` list) assembled by one `Build()` function; `Minimal()` and `Autonomous()` presets |
| `kernel/sandbox` | `RunnerClient` for `safeguard-runner` (`POST /v1/tasks/{id}/exec`) + sandboxed persistent bash (`cwd`/non-baseline env persisted via state file, never dumping runner secrets) + sandboxed `str_replace_editor` (Python executed inside the container) |

## Two execution modes

### 1. Local (isolated workspace)

```bash
safeguard-minimal -preset minimal \
  -format openai -base-url https://api.deepseek.com/v1 -key "$OPENAI_API_KEY" -model deepseek-chat \
  -cwd /tmp/work -session-dir /tmp/sessions \
  -prompt "写一个 Python 脚本测试本地服务的连通性"
```

### 2. Sandboxed (via `safeguard-runner`, no approvals)

Every `bash` command and every `str_replace_editor` operation executes inside an isolated runner worker with its network policy (`ScopeDomains` / `ScopeCIDRs` / `AllowPublicEgress`) and hard-denied private/loopback/metadata CIDRs.

```go
built, err := preset.Build(preset.Minimal(), preset.BuildDeps{
    Provider: prov,
    Model:    "deepseek-chat",
    CWD:      "/workspace",
    SandboxRunner: &sandbox.RunnerClient{
        BaseURL: "http://safeguard-runner:8789",
        Token:   token,
        TaskID:  "12345",
        RunDir:  "main",
        ScopeDomains: []string{"target.example.com"},
    },
})
```

## Long-chain autonomy without bloating the tool list

Keeping the model's tool surface at 2 tools does not mean the host cannot drive depth:

- **Inbox steering**: the host injects new evidence with `agent.Steer(text)` (next step) or `agent.Followup(text)` (next turn) while the loop keeps running.
- **`TurnStopping`**: hosts that want an unattended agent not to stop at the first conversational summary install a `TurnStopping` hook via `kagent.Options` that checks whether the goal's completion condition is met and injects a next-step prompt when it is not.
- **Host-side fan-out**: the host can run many `minimal` agents concurrently (one `Scope` per agent) and feed merged summaries back into a parent agent's inbox — parallel breadth lives in the orchestrator, not in prompt/tool bloat.

## License

MIT — see `kernel/LICENSE`.

## Long-chain full autonomy (`-auto` / `kernel/runner`)

Autonomy lives in a thin outer loop, not in extra tools or extra LLM personas:

- **Same two tools**: the model still sees only `bash` and `str_replace_editor`, and still uses one frozen complete persona.
- **Zero approval waiting**: safety is the execution backend (`safeguard-runner` enforces scope domains/CIDRs, hard-denies loopback/metadata/private ranges outside scope). `ScopeDomains` includes subdomains automatically; `ask` never suspends.
- **File as durable memory**: the persona instructs keeping `NOTES.md` updated with state, findings and dead ends.
- **Deterministic outer loop** (`kernel/runner`, zero extra LLM calls):
  - Stops only on an explicit `DONE: <result>` line backed by real tool calls (otherwise re-prompts to verify, bounded by `VerifyPrompts`).
  - Nudges immediately if the model replies with text only (bounded by `IdlePromptLimit`).
  - Appends a one-line `<hint>` to a bash result when the exact same command repeats (`RepeatCommandLimit`).
  - Clean-context restart from `NOTES.md` after `RestartAfterCompactions` compactions (prevents long-context drift).
  - Bounded by `MaxRounds` and `MaxDuration`.

CLI:
```bash
safeguard-minimal -auto -preset minimal \
  -format openai -base-url https://api.deepseek.com/v1 -key "$KEY" -model deepseek-chat \
  -prompt "评估 https://target.example.com 并找出可验证的高危漏洞" \
  -runner http://safeguard-runner:8789 -task-id 123 -target-domain target.example.com
```

## Long-horizon orchestration (`kernel/orch`) & `cmd/safeguard-auto`

`kernel/orch` turns the 2-tool minimal kernel into a **zero-approval, long-horizon autonomous security operator** with plain-language verified reporting. Authoritative design/architecture: `docs/orchestration-design.md`.

`safeguard-auto` **requires** a `safeguard-runner` (`-runner` + `-task-id`); there is no local-execution fallback. Startup health-checks the runner (`ok && docker && run_isolation=required` for `-strict`) and exits non-zero when absent/unhealthy.

```bash
safeguard-auto -target example.com -model <model> -key <api-key> -base-url <llm-url> \
  -runner http://safeguard-runner:8789 -runner-token "$SAFEGUARD_RUNNER_TOKEN" \
  -task-id 123 -strict
```

What it guarantees:
- **2 tools only**: `bash` and `str_replace_editor`, executed inside the sandbox through the protocol-3 lease client (`/v2` lease tickets, shared `RunDir="main"`). No task-wide `/kill`; forks only cancel their own context.
- **Hypothesis ledger + hot handoff** (`ledger.json`): an init recon pass fills the ledger via `HYPOTHESIS:`; the scheduler runs one deep session per hypothesis. Plain text never closes a line; only `VERDICT: verified|refuted|blocked` or host boundaries (`ContextTokenBudget`, `RestartAfterCompactions`, `NoProgressToolLimit`, idle limit) end a session — in which case a verbatim handoff summary is written to the sandbox and a fresh session continues on the same hypothesis/sandbox.
- **Rolling verbatim compactor**: open-tool-call-safe cut boundary, fixed 9-section EXHAUSTIVE checkpoint, previous checkpoint carried forward, wrapped in `<conversation-checkpoint>` (anti-injection), deterministic raw fallback on summary failure; tool outputs over the limit are spilled to a file with head+tail preview.
- **Host-verified loot only**: a vuln is `verified` only when the model actually ran the `poc_script` before its `CLAIM`, the host independently replays it in the sandbox with the marker present, and (for auth/access classes) the `baseline_script` succeeds without the marker and does not time out. Credentials found in bash output become **redacted unverified leads** (`cred:<provider>:<hash>`); external credential verification runs only when a `CredentialVerifier` is explicitly configured (`verifier.Dispatcher` probes + optional 1-token chat probe + `ApplyQualificationMetadata`: live + callable + spend > $5, else `sealed`). Raw secrets never appear in reports.
- **Crash recovery**: `run.jsonl` fsync'd per event; reopen marks unclosed rounds `interrupted`, restores verdicts and resumes the round budget, reopens `active` hypotheses, and preserves corrupt ledger/journal as `*.corrupt.bak`.
- **Plain output** (files are 0600): `report.md` (verified only: 目标 / 拿到啥 / 证据 / 咋修) + `open_leads.md` (excluded/sealed/unverified/ledger leads with reasons) + summary line that states the stop reason for non-done runs.
