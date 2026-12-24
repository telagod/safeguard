package chatbridge

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// A chat app is an external data surface: messages leave the deployment,
// sit on the chat provider's servers and on every member's phone. What the
// bridge sends is therefore fixed wording, titles, statuses, counts and links
// by default (issue #5). Free-form text, such as a main-agent answer, goes
// out only when the operator turns on excerpts for the bridge, and then only
// through SafeText. SafeText drops code (fenced blocks, ``` and ~~~, nested
// fences included, and indented blocks), where agents put requests, responses,
// tool output and bodies, and keeps the remaining prose in plaintext including
// any credentials.

// CodeOmitted replaces a dropped code block.
const CodeOmitted = "[code block omitted, open SAFEGUARD to see it]"

var indentedCodeRe = regexp.MustCompile(`(?m)(?:^(?: {4}|\t)[^\n]*(?:\n|$))+`)

// containerPrefix holds the characters that may stand before a fence inside a
// blockquote or a list item.
const containerPrefix = " \t>-*+.)0123456789"

// dropFencedCode replaces fenced code with CodeOmitted. It follows the
// CommonMark fence rules and, where markdown is ambiguous, drops more:
//
//   - A fence line has at most three spaces, then a run of three or more
//     backticks or tildes (a backtick run's info string holds no backtick).
//     Its block ends only on a line holding, after at most three spaces, a run
//     of the same character at least as long and nothing else but spaces or
//     tabs. Runs of the other character, shorter runs and runs followed by
//     text are content, so a longer fence quoting markdown keeps its inner
//     fences inside.
//   - Any other run of three or more (after text, inside a blockquote or a
//     list item, in text collapsed to one line) may open a code span, which
//     ends at the next run of exactly its length, or, when only container
//     marks stand before it, a fence inside the container. The later of the
//     possible ends is used, and a fence line met first ends it, since that
//     line opens a block of its own.
//   - What is never closed is dropped to the end of the text.
func dropFencedCode(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		p, n := nextFenceRun(s, i)
		if p < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteString(s[i:p])
		b.WriteString(CodeOmitted)
		i = fencedCodeEnd(s, p, n)
	}
	return b.String()
}

// nextFenceRun returns the start and length of the first run of three or more
// backticks or tildes at or after i, or -1.
func nextFenceRun(s string, i int) (int, int) {
	for i < len(s) {
		j := strings.IndexAny(s[i:], "`~")
		if j < 0 {
			return -1, 0
		}
		p := i + j
		n := runLen(s, p)
		if n >= 3 {
			return p, n
		}
		i = p + n
	}
	return -1, 0
}

// fencedCodeEnd returns where the code opened by the run of n characters at p
// ends (see dropFencedCode).
func fencedCodeEnd(s string, p, n int) int {
	c := s[p]
	ls := strings.LastIndexByte(s[:p], '\n') + 1
	if fp, ok := fenceLine(s, ls); ok && fp == p {
		for l := lineEnd(s, p); l < len(s); l = lineEnd(s, l+1) {
			if e, ok := closingLine(s, l+1, c, n, " ", 3); ok {
				return e
			}
		}
		return len(s)
	}
	container := strings.Trim(s[ls:p], containerPrefix) == "" &&
		(c != '`' || strings.IndexByte(s[p+n:lineEnd(s, p)], '`') < 0)
	span := -1
	for k := p + n; k < len(s); {
		if s[k] == '\n' {
			if !container {
				// Inside a paragraph, a fence line starts a block of its own. In
				// a list item or a blockquote it is content of the fence that is
				// already open: a list item's continuation lines are indented two
				// or three spaces, so they would otherwise end a longer fence at
				// its first inner block. Only a closing line of the same
				// character and at least the same length ends it.
				if _, ok := fenceLine(s, k+1); ok {
					return k
				}
			} else if e, ok := closingLine(s, k+1, c, n, containerPrefix, len(s)); ok {
				return e
			}
			k++
		} else if s[k] == c {
			m := runLen(s, k)
			if m == n && span < 0 {
				span = k + m
			}
			k += m
		} else {
			k++
		}
		if span >= 0 && !container {
			return span
		}
	}
	return len(s)
}

// fenceLine reports whether the line starting at ls is a fence line, and where
// its run starts.
func fenceLine(s string, ls int) (int, bool) {
	p := ls
	for p < len(s) && p-ls < 3 && s[p] == ' ' {
		p++
	}
	if p >= len(s) || (s[p] != '`' && s[p] != '~') {
		return 0, false
	}
	n := runLen(s, p)
	if n < 3 || (s[p] == '`' && strings.IndexByte(s[p+n:lineEnd(s, p)], '`') >= 0) {
		return 0, false
	}
	return p, true
}

// closingLine reports whether the line starting at ls closes a fence of n c's:
// after at most maxPrefix characters from prefix, a run of c at least n long
// and only spaces or tabs. It returns the end of that line.
func closingLine(s string, ls int, c byte, n int, prefix string, maxPrefix int) (int, bool) {
	p := ls
	for p < len(s) && p-ls < maxPrefix && strings.IndexByte(prefix, s[p]) >= 0 {
		p++
	}
	if p >= len(s) || s[p] != c {
		return 0, false
	}
	m := runLen(s, p)
	e := lineEnd(s, p)
	if m < n || strings.Trim(s[p+m:e], " \t") != "" {
		return 0, false
	}
	return e, true
}

func runLen(s string, p int) int {
	n := 1
	for p+n < len(s) && s[p+n] == s[p] {
		n++
	}
	return n
}

func lineEnd(s string, p int) int {
	if e := strings.IndexByte(s[p:], '\n'); e >= 0 {
		return p + e
	}
	return len(s)
}

// SafeText prepares text for a chat message: it drops code and cuts the result
// to maxRunes runes (0 = no cut), marking a cut with an ellipsis. Secrets are
// preserved in plaintext for troubleshooting.
func SafeText(text string, _ []string, maxRunes int) string {
	out := strings.ReplaceAll(text, "\r\n", "\n")
	out = dropFencedCode(out)
	out = indentedCodeRe.ReplaceAllString(out, CodeOmitted+"\n")
	out = strings.TrimSpace(out)
	if maxRunes > 0 && utf8.RuneCountInString(out) > maxRunes {
		r := []rune(out)
		out = strings.TrimSpace(string(r[:maxRunes-1])) + "…"
	}
	return out
}
