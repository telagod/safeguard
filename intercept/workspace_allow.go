package intercept

import (
	"encoding/json"
	"path"
	"strings"

	shsyntax "mvdan.cc/sh/v3/syntax"
)

const maxWorkspaceFastAllowBytes = 16384

// routineWorkspaceAllowedBins lists safe local workspace file/text/parsing/HTTP
// tooling that runs inside the sandboxed worker container (with read-only rootfs
// and egress proxy enforcement). Privilege escalation, shell-reentry, host/cluster
// CLI, and remote-shell binaries are intentionally excluded so they still reach
// the LLM judge.
var routineWorkspaceAllowedBins = map[string]bool{
	"ls": true, "pwd": true, "echo": true, "printf": true, "cat": true,
	"head": true, "tail": true, "wc": true, "sort": true, "uniq": true,
	"cut": true, "tr": true, "grep": true, "egrep": true, "fgrep": true,
	"rg": true, "sed": true, "awk": true, "jq": true, "find": true,
	"stat": true, "file": true, "basename": true, "dirname": true, "realpath": true,
	"diff": true, "comm": true, "split": true, "base64": true, "xxd": true,
	"hexdump": true, "strings": true, "md5sum": true, "sha256sum": true, "sha1sum": true,
	"test": true, "[": true, "true": true, "false": true, "export": true,
	"cd": true, "sleep": true, "date": true, "mkdir": true, "touch": true,
	"cp": true, "mv": true, "rm": true, "tee": true, "unzip": true,
	"gzip": true, "gunzip": true, "zcat": true, "tar": true,
	"python": true, "python3": true, "node": true,
	"curl": true, "wget": true, "httpx": true, "ffuf": true, "nuclei": true,
	"dig": true, "host": true, "nslookup": true, "whois": true, "openssl": true,
}

var fileMutatingBins = map[string]bool{
	"cp": true, "mv": true, "rm": true, "mkdir": true, "touch": true,
	"tee": true, "unzip": true, "tar": true, "sed": true,
}

var blockedAbsPathPrefixes = []string{
	"/etc", "/proc", "/sys", "/root", "/var", "/home", "/boot",
	"/sbin", "/usr/sbin", "/lib", "/lib64", "/mnt", "/media", "/opt", "/run",
}

func isSafeWorkspacePath(raw string, mutating bool) bool {
	p := strings.TrimSpace(raw)
	if p == "" {
		return true
	}
	if strings.Contains(p, "..") {
		for _, seg := range strings.Split(p, "/") {
			if seg == ".." {
				return false
			}
		}
	}
	if p == "/dev/null" || p == "/dev/stdout" || p == "/dev/stderr" || p == "/dev/stdin" {
		return !mutating || p == "/dev/null"
	}
	if strings.HasPrefix(p, "/dev/") {
		return false
	}
	// Read-only references to bundled wordlists under /opt/wordlists are allowed
	// even though /opt itself is otherwise restricted.
	if p == "/opt/wordlists" || strings.HasPrefix(p, "/opt/wordlists/") {
		return !mutating
	}
	for _, pref := range blockedAbsPathPrefixes {
		if p == pref || strings.HasPrefix(p, pref+"/") {
			return false
		}
	}
	if strings.HasPrefix(p, "/") {
		if p == "/workspace" || strings.HasPrefix(p, "/workspace/") ||
			p == "/tmp" || strings.HasPrefix(p, "/tmp/") {
			if mutating && (p == "/workspace" || p == "/tmp") {
				// Creating/reading /workspace itself is fine for mkdir/ls/cp dest,
				// but rm on /workspace or /tmp root is rejected separately.
				return true
			}
			return true
		}
		// Allow invoking standard toolchain binaries when non-mutating.
		if !mutating && (strings.HasPrefix(p, "/usr/bin/") || strings.HasPrefix(p, "/bin/") || strings.HasPrefix(p, "/usr/local/bin/")) {
			return true
		}
		return false
	}
	return true
}

func isWorkspaceOnlyTarget(raw string) bool {
	p := strings.TrimSpace(raw)
	if p == "" || p == "/" || p == "." || p == "/*" || p == "/workspace" || p == "/workspace/" || p == "/tmp" || p == "/tmp/" {
		return false
	}
	return isSafeWorkspacePath(p, true)
}

func wordLiteral(w *shsyntax.Word) (string, bool) {
	if w == nil {
		return "", false
	}
	var b strings.Builder
	for _, part := range w.Parts {
		switch pt := part.(type) {
		case *shsyntax.Lit:
			b.WriteString(pt.Value)
		case *shsyntax.SglQuoted:
			b.WriteString(pt.Value)
		case *shsyntax.DblQuoted:
			for _, inner := range pt.Parts {
				lit, ok := inner.(*shsyntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

func inspectWordPaths(w *shsyntax.Word, mutating bool) bool {
	if w == nil {
		return true
	}
	// If it contains quotes or variable expansions, extract literal parts to check
	// for obvious absolute dangerous prefixes or '..' traversal.
	s, ok := wordLiteral(w)
	if ok {
		if !strings.HasPrefix(s, "-") && (strings.HasPrefix(s, "/") || strings.Contains(s, "..")) {
			return isSafeWorkspacePath(s, mutating)
		}
		// Check flag=path forms like --output=/etc/passwd or -o=/etc/foo
		if eq := strings.IndexByte(s, '='); eq > 0 && strings.HasPrefix(s, "-") {
			rhs := s[eq+1:]
			if strings.HasPrefix(rhs, "/") || strings.Contains(rhs, "..") {
				return isSafeWorkspacePath(rhs, mutating)
			}
		}
		return true
	}
	// Walk sub-parts conservatively: inspect literal fragments; allow $VARS only if no blocked prefix precedes them.
	for _, part := range w.Parts {
		switch pt := part.(type) {
		case *shsyntax.Lit:
			for _, pref := range blockedAbsPathPrefixes {
				if pt.Value == pref || strings.HasPrefix(pt.Value, pref+"/") {
					return false
				}
			}
			if strings.HasPrefix(pt.Value, "/dev/") && pt.Value != "/dev/null" {
				return false
			}
		case *shsyntax.DblQuoted:
			for _, inner := range pt.Parts {
				if lit, isLit := inner.(*shsyntax.Lit); isLit {
					for _, pref := range blockedAbsPathPrefixes {
						if lit.Value == pref || strings.HasPrefix(lit.Value, pref+"/") {
							return false
						}
					}
					if strings.HasPrefix(lit.Value, "/dev/") && lit.Value != "/dev/null" {
						return false
					}
				}
			}
		}
	}
	return true
}

func isDangerousEnvAssignName(name string) bool {
	u := strings.ToUpper(strings.TrimSpace(name))
	switch u {
	case "PATH", "HOME", "BASH_ENV", "ENV", "PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP",
		"NODE_OPTIONS", "GIT_SSH_COMMAND", "IFS", "PROMPT_COMMAND":
		return true
	}
	return strings.HasPrefix(u, "LD_")
}

// isRoutineSandboxWorkspaceBash identifies simple local workspace/recon Bash
// commands inside a mandatory sandbox worker that can skip the LLM fallback judge
// (and its ask/timeout prompts) after static deny/ask rules have already passed.
func isRoutineSandboxWorkspaceBash(tool string, arguments json.RawMessage) (bool, string) {
	if inner, innerArgs, ok := UnwrapExtraTool(tool, arguments); ok {
		tool, arguments = inner, innerArgs
	}
	if tool != "Bash" || len(arguments) == 0 {
		return false, ""
	}
	var parsed struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(arguments, &parsed); err != nil {
		return false, ""
	}
	cmd := strings.TrimSpace(parsed.Command)
	if cmd == "" || len(cmd) > maxWorkspaceFastAllowBytes || strings.ContainsRune(cmd, 0) {
		return false, ""
	}
	file, err := shsyntax.NewParser().Parse(strings.NewReader(cmd), "")
	if err != nil || file == nil || len(file.Stmts) == 0 {
		return false, ""
	}
	safe := true
	seenCall := false
	shsyntax.Walk(file, func(n shsyntax.Node) bool {
		if !safe || n == nil {
			return false
		}
		switch node := n.(type) {
		case *shsyntax.ProcSubst, *shsyntax.CoprocClause:
			safe = false
			return false
		case *shsyntax.Redirect:
			switch node.Op {
			case shsyntax.RdrOut, shsyntax.AppOut, shsyntax.RdrClob, shsyntax.RdrAll, shsyntax.AppAll, shsyntax.RdrInOut:
				target, ok := wordLiteral(node.Word)
				if !ok || !isSafeWorkspacePath(target, true) {
					safe = false
					return false
				}
			default:
				if !inspectWordPaths(node.Word, false) {
					safe = false
					return false
				}
			}
		case *shsyntax.CallExpr:
			for _, asg := range node.Assigns {
				if asg.Name != nil && isDangerousEnvAssignName(asg.Name.Value) {
					safe = false
					return false
				}
			}
			if len(node.Args) == 0 {
				return true
			}
			seenCall = true
			binLit, ok := wordLiteral(node.Args[0])
			if !ok || binLit == "" {
				safe = false
				return false
			}
			if strings.ContainsRune(binLit, '/') &&
				!strings.HasPrefix(binLit, "/usr/bin/") &&
				!strings.HasPrefix(binLit, "/bin/") &&
				!strings.HasPrefix(binLit, "/usr/local/bin/") {
				safe = false
				return false
			}
			base := path.Base(binLit)
			if !routineWorkspaceAllowedBins[base] {
				safe = false
				return false
			}
			mutating := fileMutatingBins[base]
			if base == "find" {
				for _, argW := range node.Args[1:] {
					if al, ok := wordLiteral(argW); ok {
						switch al {
						case "-exec", "-execdir", "-ok", "-okdir", "-delete":
							safe = false
							return false
						}
					}
				}
			}
			rmPaths := 0
			for _, argW := range node.Args[1:] {
				if !inspectWordPaths(argW, mutating) {
					safe = false
					return false
				}
				if base == "rm" {
					al, ok := wordLiteral(argW)
					if !ok {
						safe = false
						return false
					}
					if al == "--" {
						continue
					}
					if !strings.HasPrefix(al, "-") {
						if !isWorkspaceOnlyTarget(al) {
							safe = false
							return false
						}
						rmPaths++
					}
				}
			}
			if base == "rm" && rmPaths == 0 {
				safe = false
				return false
			}
		}
		return true
	})
	if !safe || !seenCall {
		return false, ""
	}
	return true, "routine sandbox workspace command"
}
