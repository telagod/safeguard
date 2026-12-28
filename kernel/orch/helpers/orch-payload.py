#!/usr/bin/env python3
"""orch-payload: generate common URL/encoding variants of a payload (no external deps)."""
import sys, json, base64, urllib.parse

def html_entity(s):
    return ''.join('&#%d;' % ord(c) for c in s)

def main():
    args = sys.argv[1:]
    if not args or args[0] in ('-h', '--help'):
        print("Usage: orch-payload <value> [--json] | orch-payload -f <file> [--json]")
        print("Generates plain, url, url_double, url_unicode, hex, base64, html_entity variants.")
        return 0
    as_json = '--json' in args
    args = [a for a in args if a != '--json']
    if args[0] == '-f' and len(args) >= 2:
        with open(args[1], 'rb') as f:
            raw = f.read()
        s = raw.decode('utf-8', errors='surrogateescape')
    else:
        s = args[0]
    try:
        s.encode('utf-8')
        variants = {
            'plain': s,
            'url': urllib.parse.quote(s, safe=''),
            'url_spaces_plus': urllib.parse.quote_plus(s),
            'url_double': urllib.parse.quote(urllib.parse.quote(s, safe=''), safe=''),
            'url_unicode': ''.join('%%%02X' % b for b in s.encode('utf-8')),
            'hex': s.encode('utf-8').hex(),
            'base64': base64.b64encode(s.encode('utf-8')).decode('ascii'),
            'html_entity_dec': html_entity(s),
        }
    except UnicodeEncodeError:
        variants = {
            'url': urllib.parse.quote_from_bytes(raw, safe=''),
            'url_double': urllib.parse.quote(urllib.parse.quote_from_bytes(raw, safe=''), safe=''),
            'hex': raw.hex(),
            'base64': base64.b64encode(raw).decode('ascii'),
        }
    if as_json:
        print(json.dumps({'byte_len': len(s.encode('utf-8', errors='replace')), 'variants': variants}, ensure_ascii=False, indent=2))
    else:
        for k, v in variants.items():
            print(f"{k} ({len(v.encode('utf-8'))}B): {v}")
    return 0

if __name__ == '__main__':
    sys.exit(main())
