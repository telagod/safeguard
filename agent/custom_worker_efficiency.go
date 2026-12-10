package agent

// workerEfficiencyBlock returns static execution-hygiene rules appended to the
// cacheable worker prefix so workers maximize throughput while bounding host
// memory, CPU forks, and temporary disk usage.
func workerEfficiencyBlock() string {
	return "\n\n**Execution efficiency & resource rules**:\n" +
		"- **No orphan daemons or sleep polling**: never leave background `&`, `nohup`, or `setsid` jobs running after a shell command returns, and never occupy a worker turn with `sleep N` polling loops. Run focused single-shot commands with tight timeouts.\n" +
		"- **Avoid fork-heavy subprocess loops**: for multi-URL fetching/probing in Python, reuse connections via `requests.Session()` / `urllib3.PoolManager` with `concurrent.futures.ThreadPoolExecutor` (or `curl -Z` / `--parallel`) — never spawn `curl` inside a Python loop; use `rg` (ripgrep) instead of recursive `grep` for fast text/bundle scanning.\n" +
		"- **Stream instead of hoarding disk**: process large remote files/tarballs/logs via streaming pipelines (`curl ... | grep`) or in-memory bounds instead of keeping >10 MiB raw binaries/archives on disk; delete unpacked archives once extracted.\n" +
		"- **Keep exploration tightly scoped**: verify high-signal leads and record findings (`record_fact`, `insert_assets`, `report_finding`) incrementally well before hitting wall-clock limits."
}
