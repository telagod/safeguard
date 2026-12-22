# SAFEGUARD CI/CD integration

`safeguard_ci.py` is a small, dependency-free client for running a SAFEGUARD
assessment from a CI/CD pipeline and gating the build on confirmed severity.

It uses the existing SAFEGUARD HTTP API: the target is still governed by the
task's scope, target gate, approval rules, budgets, and egress proxy. The
script never contacts the target directly.

## Usage

```bash
SAFEGUARD_BASE=https://safeguard.example.com \
SAFEGUARD_TOKEN=<jwt> \
python3 scripts/ci/safeguard_ci.py \
  --target https://staging.example.com \
  --severity-gate high \
  --verified-only \
  --sarif-out out/safeguard.sarif.json \
  --json-out out/findings.json
```

Or mint a token from the server's `jwt.key` (for a self-hosted runner that can
read the key):

```bash
SAFEGUARD_JWT_KEY=/path/to/keys/jwt.key python3 scripts/ci/safeguard_ci.py \
  --base-url http://safeguard:8787 --target https://staging.example.com
```

Exit codes:

| Code | Meaning |
|---:|---|
| 0 | No finding at or above the severity gate |
| 1 | At least one finding at or above the severity gate |
| 2 | Setup/API error or the task did not reach a terminal state |

`--severity-gate` is one of `none`, `low`, `medium`, `high`, `critical`
(default `high`). `--verified-only` counts only findings whose
`verification_status` is `verified` or whose `funnel_verdict` is `confirmed`.
Findings marked `false_positive`, `duplicate`, `ignored`, or `risk_accepted` are
never counted.

Use `--task-id` to evaluate an already-created task instead of creating a new
one. `--llm-profiles 3,2` selects the task's LLM chain. `--company-id` reuses an
existing company instead of creating one from the target host.

## GitHub Actions example

```yaml
name: safeguard-scan
on:
  workflow_dispatch:
  pull_request:
    branches: [main]

jobs:
  safeguard:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-python@v5
        with:
          python-version: "3.12"
      - name: Run SAFEGUARD assessment
        env:
          SAFEGUARD_BASE: ${{ secrets.SAFEGUARD_BASE }}
          SAFEGUARD_TOKEN: ${{ secrets.SAFEGUARD_TOKEN }}
        run: |
          python3 scripts/ci/safeguard_ci.py \
            --target "${{ vars.SAFEGUARD_TARGET }}" \
            --severity-gate high \
            --verified-only \
            --sarif-out out/safeguard.sarif.json \
            --json-out out/findings.json
      - name: Upload SARIF
        if: always()
        uses: github/codeql-action/upload-sarif@v3
        with:
          sarif_file: out/safeguard.sarif.json
```

The same script works in GitLab CI, Jenkins, or any runner with Python 3.11+.
For a private target, run the SAFEGUARD panel/runner on the same network or
configure the task's scope/egress policy explicitly; do not bypass the target
gate.

## Tests

```bash
python3 -m unittest discover -s scripts/ci -p 'test_*.py' -v
```
