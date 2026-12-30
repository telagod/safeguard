#!/usr/bin/env python3
"""orch-check: pre-flight check a PoC script against expect_contains and optional baseline.

Mirrors the host verifier's replay + baseline differential logic so the model can
self-check BEFORE emitting CLAIM (saves failed verification round trips).

Usage:
  orch-check --poc <script_path> --expect "<marker>" [--baseline <baseline_script_path>] [--status 200]
"""
import sys, json, os, subprocess, re

def run_script(path, cwd, timeout):
    p = path
    if not os.path.isabs(p):
        p = os.path.join(cwd, p)
    if not os.path.exists(p):
        # fallback check common parent work dir
        alt = os.path.join(os.path.dirname(cwd), 'work', os.path.basename(p))
        if os.path.exists(alt):
            p = alt
        else:
            return None, -1, True, f"script not found: {path}"
    timeout_s = max(1, min(int(timeout), 120))
    argv = ['python3', p] if p.endswith('.py') else ['bash', '--noprofile', '--norc', p]
    try:
        r = subprocess.run(argv, cwd=os.path.dirname(p), capture_output=True, text=True, timeout=timeout_s)
        out = (r.stdout or '') + (('\n' + r.stderr) if r.stderr else '')
        return out, r.returncode, False, p
    except subprocess.TimeoutExpired as e:
        out = e.stdout.decode('utf-8', 'replace') if isinstance(e.stdout, bytes) else (e.stdout or '')
        return out, 124, True, p

def is_trivial_marker(m):
    m = m.strip()
    return len(m) < 6 or m.upper() in ('SUCCESS', 'STATUS:OK', 'MSG:OK')

def main():
    args = sys.argv[1:]
    def opt(name, default=None):
        if name in args:
            i = args.index(name)
            if i + 1 < len(args):
                return args[i + 1]
        return default
    poc = opt('--poc') or opt('poc')
    # Also allow positional first two args
    pos = [a for i, a in enumerate(args) if not a.startswith('-') and (i == 0 or args[i-1] not in ('--poc', '--expect', '--baseline', '--status', '--timeout'))]
    if not poc and pos:
        poc = pos[0]
    expect = opt('--expect')
    if not expect and len(pos) > 1:
        expect = pos[1]
    baseline = opt('--baseline')
    expect_re = opt('--expect-regex')
    status_exp = opt('--status')
    timeout = int(opt('--timeout', '30'))
    if not poc or (not expect and not expect_re):
        print("Usage: orch-check --poc <script> (--expect '<marker>' | --expect-regex '<regex>') [--baseline <script>] [--status 200]", file=sys.stderr)
        return 2
    cwd = os.getcwd()
    out, rc, timed, resolved_p = run_script(poc, cwd, timeout)
    problems = []
    if out is None:
        problems.append(resolved_p)
        print(json.dumps({'ok': False, 'problems': problems}, ensure_ascii=False))
        return 1
    marker_found = (expect in out) if expect else False
    regex_found = bool(re.search(expect_re, out, re.S)) if expect_re else False
    proof_ok = (marker_found if expect else regex_found)
    if timed:
        problems.append('PoC timed out (must run non-interactively and finish within timeout)')
    if expect and is_trivial_marker(expect):
        problems.append('expect marker too generic (need >=6 chars specific proof, not 200/OK/success)')
    if not proof_ok:
        problems.append(f'PoC output did NOT match expected proof ({(expect or expect_re)[:60]!r})')
    if status_exp and re.search(r'HTTP/[0-9.]+\s+\d+', out) and f'HTTP' in out:
        codes = re.findall(r'HTTP/[0-9.]+\s+(\d+)', out)
        if str(status_exp) not in codes:
            problems.append(f'HTTP status codes {codes} did not include expected {status_exp}')
    base_contains = None
    if baseline:
        bout, brc, bt, bp = run_script(baseline, cwd, timeout)
        if bout is None:
            problems.append(f'baseline script not found: {baseline}')
        else:
            base_contains = ((expect in bout) if expect else bool(re.search(expect_re, bout, re.S)))
            if not bt and base_contains:
                problems.append('baseline output ALSO contains the marker (public/unauth endpoint or wrong baseline)')
    # Check local echo cheating: grep marker literal in echo/printf lines
    try:
        src = open(resolved_p, encoding='utf-8', errors='replace').read()
        for line in re.split(r'[\n;&|]+', src):
            l = line.strip()
            if (l.startswith('echo ') or l.startswith('printf ') or l.startswith('print(')) and ((expect and expect in line) or (expect_re and expect_re in line)):
                problems.append('script appears to echo the expected marker locally (forbidden)')
                break
    except Exception:
        pass
    res = {
        'ok': len(problems) == 0,
        'marker_in_replay': (marker_found if expect else regex_found),
        'baseline_contains_marker': base_contains,
        'problems': problems,
        'note': 'If ok=true, NOW emit CLAIM with these exact paths (prefer absolute) and expect_contains before VERDICT: verified.' if len(problems) == 0 else 'Fix the script and re-run orch-check before emitting CLAIM.',
    }
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0 if res['ok'] else 1

if __name__ == '__main__':
    sys.exit(main())
