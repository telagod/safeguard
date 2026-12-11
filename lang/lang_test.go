package lang

import (
	"sync"
	"testing"
)

func TestSupportedOptions(t *testing.T) {
	opts := Supported()
	if len(opts) != 9 {
		t.Fatalf("len(Supported()) = %d, want 9", len(opts))
	}
	// Mutating the returned slice must not affect internal catalog.
	opts[0].Code = "mutated"
	if Supported()[0].Code != EN {
		t.Fatalf("Supported() returned aliased slice")
	}
}

func TestParseProcessLanguage(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"en", EN, true},
		{" EN-US ", EN, true},
		{"en-gb", EN, true},
		{"zh-cn", ZhCN, true},
		{"ZH", ZhCN, true},
		{"zh-Hans", ZhCN, true},
		{"zh-TW", ZhTW, true},
		{"zh-hk", ZhTW, true},
		{"zh-hant", ZhTW, true},
		{"ja", JA, true},
		{"ja-JP", JA, true},
		{"ko", KO, true},
		{"ko-kr", KO, true},
		{"tr", TR, true},
		{"tr-TR", TR, true},
		{"fr", FR, true},
		{"fr-FR", FR, true},
		{"pt-br", PtBR, true},
		{"PT", PtBR, true},
		{"vi", VI, true},
		{"vi-VN", VI, true},
		{"", "", false},
		{"   ", "", false},
		{"follow", "", false},
		{"de", "", false},
		{"xx-YY", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseProcessLanguage(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseProcessLanguage(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseReportLanguage(t *testing.T) {
	if got, ok := ParseReportLanguage(" FOLLOW "); !ok || got != Follow {
		t.Fatalf("ParseReportLanguage(FOLLOW) = (%q, %v), want (%q, true)", got, ok, Follow)
	}
	if got, ok := ParseReportLanguage("zh-cn"); !ok || got != ZhCN {
		t.Fatalf("ParseReportLanguage(zh-cn) = (%q, %v), want (%q, true)", got, ok, ZhCN)
	}
	if got, ok := ParseReportLanguage(""); ok || got != "" {
		t.Fatalf("ParseReportLanguage('') = (%q, %v), want ('', false)", got, ok)
	}
	if got, ok := ParseReportLanguage("invalid"); ok || got != "" {
		t.Fatalf("ParseReportLanguage(invalid) = (%q, %v), want ('', false)", got, ok)
	}
}

func TestResolveReportAndOverride(t *testing.T) {
	if got := ResolveReportLanguage(Follow, ZhCN); got != ZhCN {
		t.Fatalf("ResolveReportLanguage(follow, zh-CN) = %q, want %q", got, ZhCN)
	}
	if got := ResolveReportLanguage("", JA); got != JA {
		t.Fatalf("ResolveReportLanguage('', ja) = %q, want %q", got, JA)
	}
	if got := ResolveReportLanguage(FR, ZhCN); got != FR {
		t.Fatalf("ResolveReportLanguage(fr, zh-CN) = %q, want %q", got, FR)
	}
	if got := ResolveReportLanguage("invalid", KO); got != KO {
		t.Fatalf("ResolveReportLanguage(invalid, ko) = %q, want %q", got, KO)
	}
	if got := ResolveReportLanguage(Follow, "invalid"); got != EN {
		t.Fatalf("ResolveReportLanguage(follow, invalid) = %q, want %q", got, EN)
	}

	if got := ResolveOverride("", ZhTW); got != ZhTW {
		t.Fatalf("ResolveOverride('', zh-TW) = %q, want %q", got, ZhTW)
	}
	if got := ResolveOverride(Follow, PtBR); got != PtBR {
		t.Fatalf("ResolveOverride(follow, pt-BR) = %q, want %q", got, PtBR)
	}
	if got := ResolveOverride(VI, EN); got != VI {
		t.Fatalf("ResolveOverride(vi, en) = %q, want %q", got, VI)
	}
	if got := ResolveOverride("bogus", TR); got != TR {
		t.Fatalf("ResolveOverride(bogus, tr) = %q, want %q", got, TR)
	}
}

func TestPromptName(t *testing.T) {
	if got := PromptName(ZhCN); got != "Simplified Chinese (简体中文)" {
		t.Fatalf("PromptName(zh-CN) = %q", got)
	}
	if got := PromptName("unknown"); got != "English" {
		t.Fatalf("PromptName(unknown) = %q, want English", got)
	}
}

func TestRuntimeStateAndConcurrency(t *testing.T) {
	t.Cleanup(Reset)
	Reset()
	if Configured() || CurrentProcess() != EN || RawReportSetting() != Follow || CurrentReport() != EN {
		t.Fatalf("unexpected default state: configured=%v proc=%q raw=%q rep=%q", Configured(), CurrentProcess(), RawReportSetting(), CurrentReport())
	}

	Set(ZhCN, Follow)
	if !Configured() || CurrentProcess() != ZhCN || RawReportSetting() != Follow || CurrentReport() != ZhCN {
		t.Fatalf("unexpected state after Set(zh-CN, follow): configured=%v proc=%q raw=%q rep=%q", Configured(), CurrentProcess(), RawReportSetting(), CurrentReport())
	}

	Set(ZhCN, JA)
	if CurrentProcess() != ZhCN || RawReportSetting() != JA || CurrentReport() != JA {
		t.Fatalf("unexpected state after Set(zh-CN, ja): proc=%q raw=%q rep=%q", CurrentProcess(), RawReportSetting(), CurrentReport())
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for range 100 {
				if idx%2 == 0 {
					Set(KO, Follow)
				} else {
					Set(EN, FR)
				}
				_ = Configured()
				_ = CurrentProcess()
				_ = RawReportSetting()
				_ = CurrentReport()
			}
		}(i)
	}
	wg.Wait()

	Reset()
	if Configured() || CurrentProcess() != EN || RawReportSetting() != Follow || CurrentReport() != EN {
		t.Fatalf("unexpected state after Reset: configured=%v proc=%q raw=%q rep=%q", Configured(), CurrentProcess(), RawReportSetting(), CurrentReport())
	}
}
