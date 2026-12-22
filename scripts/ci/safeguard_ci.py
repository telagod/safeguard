#!/usr/bin/env python3
"""SAFEGUARD CI runner: create a task, wait, export SARIF, and gate on severity.

This is a thin client over the existing SAFEGUARD HTTP API. It is intended for
GitHub Actions, GitLab CI, Jenkins, or any pipeline that can run Python 3.
It never talks to the target directly: SAFEGUARD's scope, approval, and egress
controls remain the enforcement point.

Exit codes:
  0  no finding at or above the severity gate
  1  at least one finding at or above the severity gate
  2  setup/API error or task did not reach a terminal state
"""
from __future__ import annotations

import argparse
import base64
import datetime
import hashlib
import hmac
import json
import os
import pathlib
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

TERMINAL_STATUSES = {"done", "timeout", "failed", "stopped", "archived", "canceled"}
SEVERITY_RANK = {"info": 0, "low": 1, "medium": 2, "high": 3, "critical": 4}
INVALID_FINDING_STATUSES = {"false_positive", "duplicate", "ignored", "risk_accepted"}


class ApiError(RuntimeError):
    pass


class Api:
    def __init__(self, base: str, token: str):
        self.base = base.rstrip("/")
        self.token = token

    def req(self, method: str, path: str, body: dict | None = None, raw: bool = False):
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + self.token)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=90) as resp:
                payload = resp.read()
                if raw:
                    return resp.status, payload
                return resp.status, json.loads(payload.decode() or "{}")
        except urllib.error.HTTPError as exc:
            body_text = exc.read().decode(errors="replace")[:500]
            raise ApiError(f"{method} {path}: HTTP {exc.code}: {body_text}") from exc
        except urllib.error.URLError as exc:
            raise ApiError(f"{method} {path}: {exc}") from exc

    def get(self, path: str):
        return self.req("GET", path)[1]

    def post(self, path: str, body: dict):
        return self.req("POST", path, body)[1]


def mint_jwt(key_path: str) -> str:
    key = pathlib.Path(key_path).read_bytes().strip()

    def b64(b: bytes) -> str:
        return base64.urlsafe_b64encode(b).decode().rstrip("=")

    header = b64(json.dumps({"alg": "HS256", "typ": "JWT"}).encode())
    now = int(time.time())
    payload = b64(json.dumps({"sub": "SAFEGUARD", "iat": now, "exp": now + 7 * 86400}).encode())
    sig = b64(hmac.new(key, f"{header}.{payload}".encode(), hashlib.sha256).digest())
    return f"{header}.{payload}.{sig}"


def parse_target(target: str) -> tuple[str, str]:
    """Return (host, scope_kind) for a URL or bare host/IP."""
    raw = target.strip()
    if not raw:
        raise ValueError("target is required")
    parsed = urllib.parse.urlparse(raw if "://" in raw else "//" + raw)
    host = parsed.hostname or raw.split("/")[0].split(":")[0]
    host = host.strip().strip("[]")
    if not host:
        raise ValueError(f"could not parse target host from {target!r}")
    try:
        import ipaddress

        ipaddress.ip_address(host)
        return host, "ip"
    except ValueError:
        return host, "domain"


def severity_rank(severity: str) -> int:
    return SEVERITY_RANK.get((severity or "").strip().lower(), 0)


def finding_is_gateable(finding: dict, verified_only: bool) -> bool:
    status = str(finding.get("status") or "").strip().lower()
    if status in INVALID_FINDING_STATUSES:
        return False
    if verified_only:
        verdict = str(finding.get("funnel_verdict") or "").strip().lower()
        verification = str(finding.get("verification_status") or "").strip().lower()
        if verdict != "confirmed" and verification != "verified":
            return False
    return True


def gate_findings(findings: list[dict], threshold: str, verified_only: bool) -> list[dict]:
    rank = SEVERITY_RANK.get(threshold.lower(), 0)
    if threshold.lower() == "none" or rank == 0:
        return []
    out = []
    for f in findings:
        if not finding_is_gateable(f, verified_only):
            continue
        if severity_rank(str(f.get("severity") or "")) >= rank:
            out.append(f)
    return out


def build_task_payload(args, company_id: int, host: str) -> dict:
    goal = args.goal or (
        f"Assess {args.target} for exploitable security weaknesses. "
        "Report only confirmed findings with an executed PoC and measured impact. "
        "Zero confirmed findings is a valid outcome; never soften criteria to produce output."
    )
    payload = {
        "name": args.name or f"ci-scan-{host}-{int(time.time())}",
        "company_ids": [company_id],
        "goal": goal,
        "timeout_seconds": args.task_timeout,
    }
    if args.llm_profiles:
        payload["llm_profile_ids"] = [
            int(x) for x in args.llm_profiles.split(",") if x.strip()
        ]
    return payload


def ensure_company(api: Api, args, host: str, scope_kind: str) -> int:
    if args.company_id:
        return args.company_id
    name = args.company_name or f"ci-{host}-{int(time.time())}"
    body = {"name": name, "scope": [{"kind": scope_kind, "value": host}]}
    res = api.post("/api/companies", body)
    cid = res.get("id") or (res.get("company") or {}).get("id")
    if not cid:
        raise ApiError(f"company create returned no id: {json.dumps(res)[:300]}")
    return int(cid)


def wait_task(api: Api, task_id: int, budget_s: int) -> str:
    deadline = time.time() + budget_s
    last = ""
    while time.time() < deadline:
        task = api.get(f"/api/tasks/{task_id}")
        status = str(task.get("status") or "").lower()
        if status != last:
            print(f"[safeguard-ci] task #{task_id} status: {status or 'unknown'}", file=sys.stderr)
            last = status
        if status in TERMINAL_STATUSES:
            return status
        time.sleep(15)
    raise ApiError(f"task #{task_id} did not reach a terminal state within {budget_s}s")


def fetch_findings(api: Api, task_id: int) -> list[dict]:
    res = api.get(f"/api/exploration/findings?task={task_id}")
    items = res.get("findings") if isinstance(res, dict) else res
    if not isinstance(items, list):
        raise ApiError(f"unexpected findings payload: {json.dumps(res)[:300]}")
    return items


def fetch_sarif(api: Api, task_id: int) -> bytes:
    _, raw = api.req("GET", f"/api/findings/export/sarif?scope=filtered&task_id={task_id}", raw=True)
    return raw


def write_output(path: str, data: bytes) -> None:
    p = pathlib.Path(path)
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_bytes(data)


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="Run a SAFEGUARD scan and gate on severity.")
    ap.add_argument("--base-url", default=os.environ.get("SAFEGUARD_BASE", "http://localhost:8787"))
    ap.add_argument("--token", default=os.environ.get("SAFEGUARD_TOKEN", ""))
    ap.add_argument("--jwt-key", default=os.environ.get("SAFEGUARD_JWT_KEY", ""))
    ap.add_argument("--target", help="URL, host, or IP to assess")
    ap.add_argument("--goal", default="", help="optional task goal override")
    ap.add_argument("--company-id", type=int, default=0)
    ap.add_argument("--company-name", default="")
    ap.add_argument("--name", default="")
    ap.add_argument("--llm-profiles", default="", help="comma-separated LLM profile ids")
    ap.add_argument("--task-timeout", type=int, default=1800)
    ap.add_argument("--wait-timeout", type=int, default=0, help="wait budget in seconds (default task-timeout + 300)")
    ap.add_argument("--task-id", type=int, default=0, help="evaluate an existing task instead of creating one")
    ap.add_argument("--severity-gate", default="high", choices=["none", "low", "medium", "high", "critical"])
    ap.add_argument("--verified-only", action="store_true", help="gate only on verified/confirmed findings")
    ap.add_argument("--sarif-out", default="", help="write SARIF 2.1.0 to this path")
    ap.add_argument("--json-out", default="", help="write the findings JSON to this path")
    args = ap.parse_args(argv)

    token = args.token
    if not token and args.jwt_key:
        token = mint_jwt(args.jwt_key)
    if not token:
        print("error: provide --token/SAFEGUARD_TOKEN or --jwt-key/SAFEGUARD_JWT_KEY", file=sys.stderr)
        return 2
    if not args.task_id and not args.target:
        print("error: --target is required unless --task-id is given", file=sys.stderr)
        return 2

    api = Api(args.base_url, token)
    try:
        if args.task_id:
            task_id = args.task_id
        else:
            host, scope_kind = parse_target(args.target)
            company_id = ensure_company(api, args, host, scope_kind)
            task = api.post("/api/tasks", build_task_payload(args, company_id, host))
            task_id = int(task.get("id") or 0)
            if task_id <= 0:
                raise ApiError(f"task create returned no id: {json.dumps(task)[:300]}")
            print(f"[safeguard-ci] created task #{task_id} for {host}", file=sys.stderr)
        wait_budget = args.wait_timeout or (args.task_timeout + 300)
        status = wait_task(api, task_id, wait_budget) if not args.task_id else "existing"
        findings = fetch_findings(api, task_id)
        if args.json_out:
            write_output(args.json_out, json.dumps(findings, indent=2).encode())
        if args.sarif_out:
            write_output(args.sarif_out, fetch_sarif(api, task_id))
        gated = gate_findings(findings, args.severity_gate, args.verified_only)
        summary = {
            "task_id": task_id,
            "status": status,
            "findings_total": len(findings),
            "severity_gate": args.severity_gate,
            "verified_only": args.verified_only,
            "gated_findings": len(gated),
            "gated": [
                {
                    "id": f.get("id") or f.get("finding_id"),
                    "severity": f.get("severity"),
                    "name": f.get("name") or f.get("vulnclass"),
                    "status": f.get("status"),
                }
                for f in gated
            ],
        }
        print(json.dumps(summary, ensure_ascii=False))
        return 1 if gated else 0
    except (ApiError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
