package hookvm

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"
)

func requireVMBudgetError(t *testing.T, want error, f func()) {
	t.Helper()
	defer func() {
		raised := recover()
		if ve, ok := raised.(vmErr); !ok || !errors.Is(ve.err, want) {
			t.Fatalf("budget error = %v, want %v", raised, want)
		}
	}()
	f()
}

func TestHookBuiltinBudgets(t *testing.T) {
	t.Run("overflow", func(t *testing.T) {
		e := &vm{ctx: t.Context(), memLimit: math.MaxInt64, memUsed: math.MaxInt64 - 1}
		e.alloc(1)
		requireVMBudgetError(t, ErrMemoryLimit, func() { e.alloc(1) })
		if e.memUsed != math.MaxInt64 {
			t.Fatal("failed allocation changed charged bytes")
		}
	})
	t.Run("split", func(t *testing.T) {
		for _, test := range [][2]string{{"", ""}, {"", "|"}, {"|A||末|", "|"}, {"齐💡x\xff", ""}} {
			s, sep := test[0], test[1]
			want := strings.Split(s, sep)
			budget := int64(len(s) + 32*len(want))
			e := &vm{ctx: t.Context(), memLimit: budget}
			got := e.callPkg("strings", "Split", []any{s, sep}).([]any)
			if len(got) != len(want) || e.memUsed != budget {
				t.Fatalf("Split %q by %q = %q, used %d, want %q within %d", s, sep, got, e.memUsed, want, budget)
			}
			for i, part := range want {
				if got[i] != part {
					t.Fatalf("part %d = %q, want %q", i, got[i], part)
				}
			}
			if budget > 0 {
				e.memUsed, e.memLimit = 0, budget-1
				requireVMBudgetError(t, ErrMemoryLimit, func() { e.callPkg("strings", "Split", []any{s, sep}) })
			}
		}
	})
	t.Run("replacement", func(t *testing.T) {
		for _, args := range [][3]string{{"(报)(告)", "报告 A 报告", "$2$1"}, {"(?P<x>abc)", "abc", "${x}"}, {"", "λxy", "|"}, {"a*", "aba", "$0$$"}, {"z", "xyz", ""}, {"q", "xyz", "$1"}} {
			pat, s, repl := args[0], args[1], args[2]
			want := regexp.MustCompile(pat).ReplaceAllString(s, repl)
			e := &vm{ctx: t.Context(), maxSteps: 100, memLimit: DefaultMaxMemory}
			got := e.callPkg("regexp", "ReplaceAllString", []any{pat, s, repl})
			if got != want || e.memUsed < int64(len(want))+regexpCompileCost {
				t.Fatalf("regexp %q: %q, charged %d for %q", pat, got, e.memUsed, want)
			}
		}
		e := &vm{ctx: t.Context(), maxSteps: 2, memLimit: DefaultMaxMemory}
		requireVMBudgetError(t, ErrStepLimit, func() { e.callPkg("regexp", "ReplaceAllString", []any{"", "ab", "x"}) })
	})
}
