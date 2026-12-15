package agent

// workerEfficiencyBlock returns static execution-hygiene rules appended to the
// cacheable worker prefix so workers maximize throughput while bounding host
// memory, CPU forks, and temporary disk usage.
func workerEfficiencyBlock() string {
	return "\n\n**Execution efficiency & resource rules**:\n" +
		"- **No orphan daemons or sleep polling**: never leave background `&`, `nohup`, or `setsid` jobs running after a shell command returns, and never occupy a worker turn with `sleep N` polling loops. Run focused single-shot commands with tight timeouts.\n" +
		"- **Avoid fork-heavy subprocess loops**: for multi-URL fetching/probing in Python, reuse connections via `requests.Session()` / `urllib3.PoolManager` with `concurrent.futures.ThreadPoolExecutor` (or `curl -Z` / `--parallel`) — never spawn `curl` inside a Python loop except when retrying a rate-limited host across rotating exit IPs (see the egress rotation rule); use `rg` (ripgrep) instead of recursive `grep` for fast text/bundle scanning.\n" +
		"- **Stream instead of hoarding disk**: process large remote files/tarballs/logs via streaming pipelines (`curl ... | grep`) or in-memory bounds instead of keeping >10 MiB raw binaries/archives on disk; delete unpacked archives once extracted.\n" +
		"- **Keep exploration tightly scoped**: verify high-signal leads and record findings (`record_fact`, `insert_assets`, `report_finding`) incrementally well before hitting wall-clock limits."
}

// workerEgressRotationBlock is code-owned guidance appended to the worker
// system prompt in sandbox mode. The per-task egress proxy rotates the upstream
// exit per NEW connection when the operator's proxy pool runs in per_request
// mode; reusing one tunnel pins a single exit IP, and individual pool exits can
// be rate-limited (429/403) by public hosts while other exits are clean.
func workerEgressRotationBlock() string {
	return "\n\n**Egress IP rotation & rate-limit handling (sandbox)**: all destination traffic leaves through the task egress proxy. The proxy pool rotates the upstream exit at the connection level (`per_request`): every NEW TCP/HTTP connection gets the next pool IP, while a reused connection (`requests.Session`, HTTP keep-alive, or one tunnel reused for many URLs on the same host) stays on ONE exit IP. Some pool exits are themselves HTTP-429/403-limited by popular public hosts (e.g. Hugging Face) while other exits are clean, so a 429 usually means this exit IP is rate-limited — not that the destination is unreachable or that the sandbox has only one exit. On 429/403: do not sleep for minutes and do not record a single-exit negative conclusion after 1-2 attempts; retry with FRESH connections — a separate `curl` invocation per attempt, or a new `requests.Session` / `Connection: close` per attempt (never reuse one Session across retries) — up to ~15-20 attempts within budget, with at most a short ~1s backoff. Example: `for i in $(seq 1 20); do code=$(curl -s -o out.json -w '%{http_code}' --max-time 20 URL); [ \"$code\" = 200 ] && break; sleep 1; done`. Only after many fresh-connection attempts still return 429 may you report a rate-limit negative."
}
