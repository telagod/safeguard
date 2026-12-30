package cve

import (
	"strconv"
	"strings"
	"unicode"
)

// VersionRange represents a half-open interval [Introduced, Fixed) in dotted
// version space. Empty Introduced means 0 (from the beginning); empty Fixed
// means unbounded above. LastAffected (from CVE List V5 `lessThanOrEqual` or
// semver ranges without fix) is inclusive when set.
type VersionRange struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
}

// VersionInRange reports whether ver falls in the given range.
func VersionInRange(ver string, r VersionRange) bool {
	v := NormalizeVersion(ver)
	if v == "" {
		return false
	}
	if s := strings.TrimSpace(r.Introduced); s != "" && s != "0" && CompareVersions(v, s) < 0 {
		return false
	}
	if s := strings.TrimSpace(r.Fixed); s != "" {
		if CompareVersions(v, s) >= 0 {
			return false
		}
	}
	if s := strings.TrimSpace(r.LastAffected); s != "" {
		if CompareVersions(v, s) > 0 {
			return false
		}
	}
	return true
}

// VersionAffectedInAny reports whether ver is in at least one range; if ranges
// is empty, returns false (caller decides whether unknown range implies affected).
func VersionAffectedInAny(ver string, ranges []VersionRange) bool {
	for _, r := range ranges {
		if VersionInRange(ver, r) {
			return true
		}
	}
	return false
}

// NormalizeVersion strips common prefixes/suffixes like "v", "ver", product
// names ("v4.37.0", "litellm 1.40.0", "2.14.1-1", "release-1.2.3").
func NormalizeVersion(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	// Extract the first token that looks like a version (digit followed by digits/dots/dashes).
	fields := strings.Fields(s)
	for _, f := range fields {
		f = strings.TrimLeft(f, "v")
		if f != "" && f[0] >= '0' && f[0] <= '9' {
			return cleanVersionToken(f)
		}
	}
	s = strings.TrimLeft(s, "v")
	return cleanVersionToken(s)
}

func cleanVersionToken(s string) string {
	// Cut packaging build metadata after '+' or epoch.
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, ':'); i >= 0 && i > 0 {
		// epoch:1.2.3 -> 1.2.3
		s = s[i+1:]
	}
	// Strip distro revision suffix only if there are >=3 numeric segments (e.g. 2.14.1-1).
	parts := strings.Split(s, "-")
	if len(parts) > 1 {
		firstDots := strings.Count(parts[0], ".")
		if firstDots >= 2 && isAllDigits(parts[1]) {
			return parts[0]
		}
	}
	return s
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type vseg struct {
	num    int
	str    string
	isStr  bool
	weight int // prerelease tag weight: alpha<a1<b<beta<rc<pre<release
}

func splitVersionSegments(ver string) []vseg {
	// Handle '-' prerelease (e.g. 1.0-rc1) carefully without splitting distro build after cleanVersionToken.
	s := strings.ToLower(strings.TrimSpace(ver))
	var raw []string
	var cur strings.Builder
	for _, r := range s {
		switch {
		case r == '.' || r == '-' || r == '_' || r == '~' || r == '+':
			if cur.Len() > 0 {
				raw = append(raw, cur.String())
				cur.Reset()
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur.WriteRune(r)
		default:
			if cur.Len() > 0 {
				raw = append(raw, cur.String())
				cur.Reset()
			}
		}
	}
	if cur.Len() > 0 {
		raw = append(raw, cur.String())
	}
	var out []vseg
	for _, tok := range raw {
		// split leading digits from trailing letters e.g. rc1 -> "rc", "1"
		i := 0
		for i < len(tok) {
			j := i
			if tok[i] >= '0' && tok[i] <= '9' {
				for j < len(tok) && tok[j] >= '0' && tok[j] <= '9' {
					j++
				}
			} else {
				for j < len(tok) && !(tok[j] >= '0' && tok[j] <= '9') {
					j++
				}
			}
			part := tok[i:j]
			if isAllDigits(part) {
				n, _ := strconv.Atoi(part)
				if n > 1_000_000 {
					n = 1_000_000
				}
				out = append(out, vseg{num: n})
			} else {
				w := 0
				switch part {
				case "dev", "snapshot", "nightly":
					w = -4
				case "a", "alpha":
					w = -3
				case "b", "beta":
					w = -2
				case "pre", "rc", "cr", "preview":
					w = -1
				case "sp", "p", "patch", "hotfix":
					w = 1
				case "final", "release", "ga":
					w = 0
				default:
					w = -5
				}
				out = append(out, vseg{str: part, isStr: true, weight: w})
			}
			i = j
		}
	}
	return out
}

// CompareVersions compares two version strings: returns -1 if a < b, 0 if equal, 1 if a > b.
func CompareVersions(a, b string) int {
	na := NormalizeVersion(a)
	nb := NormalizeVersion(b)
	sa := splitVersionSegments(na)
	sb := splitVersionSegments(nb)
	n := len(sa)
	if len(sb) > n {
		n = len(sb)
	}
	for i := 0; i < n; i++ {
		if i >= len(sa) {
			// Remaining segments in sb: release is greater than prerelease (-4..-1), smaller than sp/patch (+1).
			if sb[i].isStr {
				if sb[i].weight < 0 {
					return 1
				}
				if sb[i].weight > 0 {
					return -1
				}
				continue
			}
			if sb[i].num != 0 {
				return -1
			}
			continue
		}
		if i >= len(sb) {
			if sa[i].isStr {
				if sa[i].weight < 0 {
					return -1
				}
				if sa[i].weight > 0 {
					return 1
				}
				continue
			}
			if sa[i].num != 0 {
				return 1
			}
			continue
		}
		va, vb := sa[i], sb[i]
		if va.isStr != vb.isStr {
			if va.isStr {
				return -1 // letters (prerelease) sort before numeric segment
			}
			return 1
		}
		if va.isStr {
			if va.weight != vb.weight {
				if va.weight < vb.weight {
					return -1
				}
				return 1
			}
			if va.str != vb.str {
				if va.str < vb.str {
					return -1
				}
				return 1
			}
			continue
		}
		if va.num != vb.num {
			if va.num < vb.num {
				return -1
			}
			return 1
		}
	}
	return 0
}

// MatchVersionSpec checks PEP440/npm-style range strings like ">=1.0.0,<2.0.0"
// or "==1.2.3" or "<1.5.0 || >=2.0.0,<2.1.4".
func MatchVersionSpec(ver, spec string) bool {
	v := NormalizeVersion(ver)
	if v == "" {
		return true
	}
	for _, clause := range strings.Split(spec, "||") {
		ok := true
		for _, term := range strings.Split(clause, ",") {
			term = strings.TrimSpace(term)
			if term == "" {
				continue
			}
			op := "="
			val := term
			for _, p := range []string{"<=", ">=", "==", "!=", "<", ">", "~=", "^", "*"} {
				if strings.HasPrefix(term, p) {
					op = p
					val = strings.TrimSpace(strings.TrimPrefix(term, p))
					break
				}
			}
			val = strings.TrimSuffix(val, ".*")
			cmp := CompareVersions(v, val)
			switch op {
			case "<":
				ok = cmp < 0
			case "<=":
				ok = cmp <= 0
			case ">":
				ok = cmp > 0
			case ">=":
				ok = cmp >= 0
			case "!=":
				ok = cmp != 0
			case "~=":
				ok = cmp >= 0 && CompareVersions(v, nextMajorOrMinor(val)) < 0
			case "^":
				ok = cmp >= 0 && CompareVersions(v, nextMajor(val)) < 0
			default:
				ok = cmp == 0
			}
			if !ok {
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func nextMajor(ver string) string {
	p := strings.Split(NormalizeVersion(ver), ".")
	return p[0] + ".0.0"
}

func nextMajorOrMinor(ver string) string {
	p := strings.Split(NormalizeVersion(ver), ".")
	if len(p) >= 2 {
		n, _ := strconv.Atoi(p[1])
		return p[0] + "." + strconv.Itoa(n+1) + ".0"
	}
	return nextMajor(ver)
}
