#!/usr/bin/env python3
"""
build_perm_tree.py <JSDIR> <OUTDIR> [--config recon/config.json] [--roots ROOT1,ROOT2]

Rebuild a permissive permission/menu stub from frontend auth modules.

Typical consumer chain (enterprise admin SPAs):
  POST /api/web/user/role_permissions  -> { permissions: [...], role_type }
  POST /api/web/permissions/all        -> tree[{ code, position, children }]
  getResultTree(tree, permissions)     -> menu include lists
  userRouteAuth[code].url              -> frontend route path

This script:
  1. Locates userRouteAuth={...} in js/
  2. Resolves webpack alias refs (He=o.DASHBOARD) via route_map.json
  3. Infers hierarchy dynamically from code prefixes (e.g. FOO_BAR -> FOO), or --roots
  4. Writes permissions_tree.json, permissions_all_stub.json,
     role_permissions_stub.json, userRouteAuth.json
  5. Optionally patches config.json stubs (permissions/all + role_permissions)
"""
import re, json, os, sys, glob, argparse


def extract_balanced_object(txt, open_brace_idx):
    """Extract balanced {...} object literal starting at open_brace_idx."""
    if open_brace_idx < 0 or open_brace_idx >= len(txt) or txt[open_brace_idx] != '{':
        return ''
    depth = 0
    in_str = None
    esc = False
    for i in range(open_brace_idx, min(len(txt), open_brace_idx + 200_000)):
        ch = txt[i]
        if in_str:
            if esc:
                esc = False
            elif ch == '\\':
                esc = True
            elif ch == in_str:
                in_str = None
            continue
        if ch in ('"', "'", '`'):
            in_str = ch
        elif ch == '{':
            depth += 1
        elif ch == '}':
            depth -= 1
            if depth == 0:
                return txt[open_brace_idx:i + 1]
    return ''


def find_auth_file(jsdir):
    best_fp, best_len = None, 0
    for fp in glob.glob(os.path.join(jsdir, '*.js')):
        try:
            with open(fp, encoding='utf-8', errors='ignore') as fh:
                txt = fh.read()
        except Exception:
            continue
        if 'userRouteAuth' not in txt:
            continue
        m = re.search(r'(?:\b\w+\.)?userRouteAuth\s*=\s*\{', txt)
        if m:
            obj = extract_balanced_object(txt, m.end() - 1)
            if len(obj) > best_len:
                best_fp, best_len = fp, len(obj)
        elif best_fp is None:
            best_fp = fp
    return best_fp


def parse_aliases(chunk):
    aliases = {}
    for m in re.finditer(r'([a-zA-Z_$][\w$]*)=o\.([A-Z_0-9]+)\b', chunk[:8000]):
        aliases[m.group(1)] = m.group(2)
    return aliases


def resolve_ref(token, aliases, route_map):
    token = token.strip()
    if token.startswith('"'):
        try:
            return json.loads(token)
        except Exception:
            return token.strip('"')
    if token in aliases:
        key = aliases[token]
        return route_map.get(key, {}).get('link', key)
    return token


def parse_user_route_auth(txt, route_map):
    m = re.search(r'(?:\b\w+\.)?userRouteAuth\s*=\s*\{', txt)
    if not m:
        return None, {}
    obj_src = extract_balanced_object(txt, m.end() - 1)
    if not obj_src:
        return None, {}

    chunk_start = max(0, m.start() - 4000)
    chunk = txt[chunk_start:m.start() + len(obj_src) + 4000]
    aliases = parse_aliases(chunk)

    entries = {}
    for em in re.finditer(
        r'([A-Z_0-9]+):\{url:([^,}]+)(?:,control:(\[.*?\]|[^,}]+))?\}', obj_src
    ):
        key = em.group(1)
        url = resolve_ref(em.group(2).strip(), aliases, route_map)
        controls = []
        if em.group(3):
            raw = em.group(3).strip()
            vars_ = re.findall(r'([A-Za-z_$][\w$]*)', raw) if raw.startswith('[') else [raw]
            controls = [aliases.get(v, v) for v in vars_]
        entries[key] = {'code': key, 'url': url, 'control': controls}
    return obj_src, entries


def infer_roots(entries, explicit_roots):
    if explicit_roots:
        return explicit_roots
    codes = sorted(entries.keys())
    roots = []
    for c in codes:
        has_prefix_parent = any(
            other != c and c.startswith(other + '_') for other in codes
        )
        if not has_prefix_parent:
            roots.append(c)
    return roots


def parent_of(code, roots):
    if code in roots:
        return None
    best = None
    for r in roots:
        if code.startswith(r + '_') and (best is None or len(r) > len(best)):
            best = r
    return best


def build_tree(entries, roots):
    children_of = {k: [] for k in entries}
    for code in entries:
        p = parent_of(code, roots)
        if p:
            children_of.setdefault(p, []).append(code)

    def make_node(code):
        node = {
            'code': code,
            'position': 'top' if code in roots else 'left',
            'name': code,
        }
        kids = sorted(children_of.get(code, []))
        if kids:
            node['children'] = [make_node(c) for c in kids]
        return node

    tree = [make_node(r) for r in roots if r in entries or children_of.get(r)]
    orphans = [c for c in entries if parent_of(c, roots) is None and c not in roots]
    for code in sorted(orphans):
        tree.append(make_node(code))
    return tree


def flat_codes(nodes):
    out = []
    for n in nodes:
        out.append(n['code'])
        out.extend(flat_codes(n.get('children', [])))
    return out


def write_json(path, obj):
    with open(path, 'w', encoding='utf-8') as fh:
        json.dump(obj, fh, ensure_ascii=False, indent=2)


def main():
    ap = argparse.ArgumentParser(description='Build permission tree stubs from JS auth modules')
    ap.add_argument('jsdir')
    ap.add_argument('outdir')
    ap.add_argument('--config', help='patch stubs into config.json')
    ap.add_argument('--role', default='SUPER_ADMIN', help='role_type in role_permissions stub')
    ap.add_argument('--roots', default='', help='comma-separated top-level root codes (optional)')
    args = ap.parse_args()
    os.makedirs(args.outdir, exist_ok=True)

    route_map_path = os.path.join(args.outdir, 'route_map.json')
    if not os.path.exists(route_map_path):
        print('[*] route_map.json missing — run extract_route_map.py first')
        route_map = {}
    else:
        with open(route_map_path, encoding='utf-8') as fh:
            route_map = json.load(fh)

    auth_fp = find_auth_file(args.jsdir)
    if not auth_fp:
        print('[!] userRouteAuth module not found in js/')
        sys.exit(1)
    print(f'[*] auth module: {os.path.basename(auth_fp)}')
    with open(auth_fp, encoding='utf-8', errors='ignore') as fh:
        txt = fh.read()
    _, entries = parse_user_route_auth(txt, route_map)
    if not entries:
        print('[!] failed to parse userRouteAuth object — adjust regex in script')
        sys.exit(1)

    explicit_roots = [r.strip() for r in args.roots.split(',') if r.strip()]
    roots = infer_roots(entries, explicit_roots)
    tree = build_tree(entries, roots)
    all_codes = sorted(set(flat_codes(tree) + [c for e in entries.values() for c in e.get('control', [])]))

    perm_all = {'response_code': 0, 'verbose_msg': 'ok', 'data': tree}
    role_perm = {
        'response_code': 0,
        'verbose_msg': 'ok',
        'data': {'role_type': args.role, 'permissions': all_codes},
    }

    write_json(os.path.join(args.outdir, 'userRouteAuth.json'), entries)
    write_json(os.path.join(args.outdir, 'permissions_tree.json'), tree)
    with open(os.path.join(args.outdir, 'perm_codes_all.txt'), 'w', encoding='utf-8') as fh:
        fh.write('\n'.join(all_codes))
    write_json(os.path.join(args.outdir, 'permissions_all_stub.json'), perm_all)
    write_json(os.path.join(args.outdir, 'role_permissions_stub.json'), role_perm)

    print(f'[+] entries={len(entries)} codes={len(all_codes)} tree_roots={len(tree)}')

    cfg_path = args.config or os.path.join(args.outdir, 'config.json')
    if os.path.exists(cfg_path):
        with open(cfg_path, encoding='utf-8') as fh:
            cfg = json.load(fh)
        stubs = [s for s in cfg.get('stubs', []) if not re.search(r'permissions/all|role_permissions', s.get('match', ''))]
        stubs = [
            {'match': 'permissions/all', 'body': perm_all},
            {'match': 'role_permissions', 'body': role_perm},
        ] + stubs
        cfg['stubs'] = stubs
        write_json(cfg_path, cfg)
        print(f'[+] patched stubs -> {cfg_path}')


if __name__ == '__main__':
    main()
