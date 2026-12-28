#!/usr/bin/env python3
"""orch-state: query and record structured working memory for the agent.

Usage:
  orch-state summary                     -> prints compact hypothesis/verified/dead-end state (from ledger.json copy if present, plus local dead_ends.log)
  orch-state dead "<what failed and exact reason>"  -> append to dead_ends.log (prevents forgetting dead ends across compactions)
  orch-state note "<fact or credential>"           -> append to facts.log
  orch-state show                         -> print tail of dead_ends.log and facts.log
"""
import sys, os, json

DEAD_FILE = 'dead_ends.log'
FACTS_FILE = 'facts.log'

def append_line(path, text):
    text = ' '.join(text.split()).strip()
    if not text:
        print("empty text ignored")
        return 1
    existing = set()
    if os.path.exists(path):
        with open(path, 'r', encoding='utf-8', errors='replace') as f:
            existing = {l.strip() for l in f if l.strip()}
    if text in existing:
        print("ALREADY_RECORDED (duplicate ignored)")
        return 0
    with open(path, 'a', encoding='utf-8') as f:
        f.write(text[:500] + '\n')
    print("RECORDED: " + path)
    return 0

def tail_lines(path, n):
    if not os.path.exists(path):
        return []
    with open(path, 'r', encoding='utf-8', errors='replace') as f:
        return [l.rstrip('\n') for l in f if l.strip()][-n:]

def main():
    args = sys.argv[1:]
    if not args or args[0] in ('-h', '--help'):
        print(__doc__)
        return 0
    cmd = args[0]
    if cmd == 'dead' and len(args) >= 2:
        return append_line(DEAD_FILE, ' '.join(args[1:]))
    if cmd == 'note' and len(args) >= 2:
        return append_line(FACTS_FILE, ' '.join(args[1:]))
    if cmd == 'summary':
        out = {}
        for p in ('.orch_ledger.json', 'ledger.json'):
            if os.path.exists(p):
                try:
                    d = json.load(open(p, encoding='utf-8'))
                    hyps = d.get('hypotheses') or []
                    out['ledger_summary'] = {
                        'open': [h.get('title') for h in hyps if h.get('status') == 'open'][:20],
                        'verified': [h.get('title') for h in hyps if h.get('status') == 'verified'][:20],
                        'refuted_or_exhausted': [f"{h.get('title')}: {h.get('last_error','')}" for h in hyps if h.get('status') in ('refuted', 'exhausted')][:20],
                    }
                except Exception:
                    pass
                break
        out['dead_ends_tail'] = tail_lines(DEAD_FILE, 25)
        out['facts_tail'] = tail_lines(FACTS_FILE, 25)
        print(json.dumps(out, ensure_ascii=False, indent=2))
        return 0
    if cmd == 'show':
        print("=== dead_ends.log ===")
        for l in tail_lines(DEAD_FILE, 40):
            print("- " + l)
        print("=== facts.log ===")
        for l in tail_lines(FACTS_FILE, 40):
            print("- " + l)
        return 0
    print(__doc__)
    return 2

if __name__ == '__main__':
    sys.exit(main())
