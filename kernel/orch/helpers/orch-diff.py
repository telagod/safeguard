#!/usr/bin/env python3
"""orch-diff: compare two HTTP responses (from files or by running curl commands).

Usage:
  orch-diff --cmd-a "curl -s -i https://target/a" --cmd-b "curl -s -i https://target/b"
  orch-diff --file-a out_a.txt --file-b out_b.txt
"""
import sys, json, subprocess, difflib, hashlib, time

def parse_status_and_body(raw):
    status = None
    lines = raw.splitlines()
    body_start = 0
    # Find LAST HTTP status line (handles proxy "HTTP/1.1 200 Connection established")
    for i, ln in enumerate(lines):
        if ln.startswith("HTTP/"):
            try:
                status = int(ln.split()[1])
            except Exception:
                pass
            body_start = i + 1
            # skip headers until blank line if not last
    # Better: split on blank line after last status block
    idx = raw.rfind("\r\n\r\n")
    if idx >= 0:
        body = raw[idx+4:]
    else:
        idx2 = raw.rfind("\n\n")
        body = raw[idx2+2:] if idx2 >= 0 else raw
    return status, body

def run_curl(cmd, timeout):
    t0 = time.time()
    try:
        p = subprocess.run(["bash", "-c", cmd], capture_output=True, text=True, timeout=timeout)
        ms = int((time.time() - t0) * 1000)
        raw = (p.stdout or '') + (('\n' + p.stderr) if p.stderr else '')
        return raw, p.returncode, ms
    except subprocess.TimeoutExpired as e:
        out = (e.stdout.decode('utf-8', 'replace') if isinstance(e.stdout, bytes) else (e.stdout or ''))
        return out + "\n[timeout]", 124, timeout * 1000

def main():
    args = sys.argv[1:]
    def opt(name, default=None):
        if name in args:
            i = args.index(name)
            if i + 1 < len(args):
                return args[i + 1]
        return default
    timeout = int(opt('--timeout', '20'))
    fa, fb = opt('--file-a'), opt('--file-b')
    ca, cb = opt('--cmd-a'), opt('--cmd-b')
    if (not fa and not ca) or (not fb and not cb):
        print("Usage: orch-diff (--cmd-a 'curl ...' --cmd-b 'curl ...') | (--file-a a.txt --file-b b.txt) [--timeout 20]", file=sys.stderr)
        return 2
    ra, ea, ta = (open(fa, encoding='utf-8', errors='replace').read(), 0, 0) if fa else run_curl(ca, timeout)
    rb, eb, tb = (open(fb, encoding='utf-8', errors='replace').read(), 0, 0) if fb else run_curl(cb, timeout)
    sa, ba = parse_status_and_body(ra)
    sb, bb = parse_status_and_body(rb)
    la, lb = len(ba.encode('utf-8', errors='replace')), len(bb.encode('utf-8', errors='replace'))
    ratio = (round(lb / la, 3) if la > 0 else (1.0 if lb == 0 else None))
    same_body = hashlib.sha256(ba.encode('utf-8', 'replace')).hexdigest() == hashlib.sha256(bb.encode('utf-8', 'replace')).hexdigest()
    diff = list(difflib.unified_diff(ba.splitlines(), bb.splitlines(), lineterm='', n=0))
    interesting = [d for d in diff if d.startswith(('+', '-')) and not d.startswith(('+++', '---'))][:40]
    out = {
        'a': {'status': sa, 'exit': ea, 'ms': ta, 'body_bytes': la},
        'b': {'status': sb, 'exit': eb, 'ms': tb, 'body_bytes': lb},
        'length_ratio_b_over_a': ratio,
        'identical_body': same_body,
        'time_delta_ms_b_minus_a': tb - ta,
        'diff_sample': interesting,
    }
    print(json.dumps(out, ensure_ascii=False, indent=2))
    return 0

if __name__ == '__main__':
    sys.exit(main())
