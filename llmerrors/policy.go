// Package llmerrors implements the user-configurable HTTP error policy shared
// by the global LLM pool and task-local profile chains.
package llmerrors

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Action string

const (
	ActionRetry    Action = "retry_same"
	ActionFailover Action = "failover"
	ActionReject   Action = "reject"
	MaxRules              = 32
)

// Rule matches one exact HTTP status (for example "402") or one status family
// ("4xx" / "5xx"). Exact rules always win over family rules.
type Rule struct {
	Status string `json:"status"`
	Action Action `json:"action"`
	Hard   bool   `json:"hard_failure"`
}

type Decision struct {
	Action Action
	Hard   bool
	Found  bool
}

var statusRE = regexp.MustCompile(`(?i)(?:http\s*)?status(?:\s+code)?\s*[:=]?\s*(\d{3})`)

// StatusOf extracts the HTTP status code embedded in an LLM provider error, or 0 if none.
func StatusOf(err error) int {
	if err == nil {
		return 0
	}
	m := statusRE.FindStringSubmatch(err.Error())
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// Normalize validates and canonicalizes a slice of HTTP error rules.
func Normalize(rules []Rule) ([]Rule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if len(rules) > MaxRules {
		return nil, fmt.Errorf("at most %d error handling rules are allowed", MaxRules)
	}
	out := make([]Rule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for i, rule := range rules {
		key := strings.ToLower(strings.TrimSpace(rule.Status))
		if len(key) == 3 && key[1:] == "xx" {
			if key[0] < '1' || key[0] > '5' {
				return nil, fmt.Errorf("rule #%d has invalid status family %q", i+1, rule.Status)
			}
		} else {
			n, err := strconv.Atoi(key)
			if err != nil || n < 100 || n > 599 {
				return nil, fmt.Errorf("rule #%d has invalid HTTP status %q", i+1, rule.Status)
			}
			key = strconv.Itoa(n)
		}
		switch rule.Action {
		case ActionRetry, ActionFailover, ActionReject:
		default:
			return nil, fmt.Errorf("rule #%d has invalid action %q", i+1, rule.Action)
		}
		if key == "413" && rule.Action != ActionReject {
			return nil, fmt.Errorf("HTTP 413 indicates oversized context and can only be set to reject")
		}
		if _, ok := seen[key]; ok {
			return nil, fmt.Errorf("duplicate error rule for status %s", key)
		}
		seen[key] = struct{}{}
		rule.Status = key
		out = append(out, rule)
	}
	return out, nil
}

// Decide evaluates rules against err, returning exact matches before family ("Nxx") matches.
func Decide(rules []Rule, err error) Decision {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Decision{}
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "too long") || strings.Contains(lower, "context length") ||
		strings.Contains(lower, "context_length") || strings.Contains(lower, "maximum context") ||
		StatusOf(err) == 413 {
		return Decision{Action: ActionReject, Found: true}
	}
	code := StatusOf(err)
	if code == 0 {
		return Decision{}
	}
	exact, family := strconv.Itoa(code), fmt.Sprintf("%dxx", code/100)
	for _, wanted := range []string{exact, family} {
		for _, rule := range rules {
			if strings.EqualFold(strings.TrimSpace(rule.Status), wanted) {
				return Decision{Action: rule.Action, Hard: rule.Hard, Found: true}
			}
		}
	}
	return Decision{}
}

// Resolve overlays a profile's error rules on top of the global rules: a
// profile rule takes precedence per status, and any global rule whose status
// the profile does NOT specify is appended after. An empty profile slice
// returns the global rules unchanged (inherit). Both inputs are assumed
// already Normalize'd (status keys canonical).
func Resolve(profile, global []Rule) []Rule {
	if len(profile) == 0 {
		return global
	}
	seen := make(map[string]struct{}, len(profile)+len(global))
	out := make([]Rule, 0, len(profile)+len(global))
	add := func(rules []Rule) {
		for _, r := range rules {
			key := strings.ToLower(strings.TrimSpace(r.Status))
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, r)
		}
	}
	add(profile)
	add(global)
	return out
}
