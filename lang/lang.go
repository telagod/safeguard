// Package lang defines supported process and report output languages and holds
// the process-wide runtime language policy configured by the server.
package lang

import (
	"strings"
	"sync"
)

const (
	EN     = "en"
	ZhCN   = "zh-CN"
	ZhTW   = "zh-TW"
	JA     = "ja"
	KO     = "ko"
	TR     = "tr"
	FR     = "fr"
	PtBR   = "pt-BR"
	VI     = "vi"
	Follow = "follow"
)

// Option describes one supported output language.
type Option struct {
	Code        string `json:"code"`
	EnglishName string `json:"english_name"`
	NativeLabel string `json:"native_label"`
	PromptLabel string `json:"prompt_label"`
}

var supportedOptions = []Option{
	{Code: EN, EnglishName: "English", NativeLabel: "English", PromptLabel: "English"},
	{Code: ZhCN, EnglishName: "Simplified Chinese", NativeLabel: "简体中文", PromptLabel: "Simplified Chinese (简体中文)"},
	{Code: ZhTW, EnglishName: "Traditional Chinese", NativeLabel: "繁體中文", PromptLabel: "Traditional Chinese (繁體中文)"},
	{Code: JA, EnglishName: "Japanese", NativeLabel: "日本語", PromptLabel: "Japanese (日本語)"},
	{Code: KO, EnglishName: "Korean", NativeLabel: "한국어", PromptLabel: "Korean (한국어)"},
	{Code: TR, EnglishName: "Turkish", NativeLabel: "Türkçe", PromptLabel: "Turkish (Türkçe)"},
	{Code: FR, EnglishName: "French", NativeLabel: "Français", PromptLabel: "French (Français)"},
	{Code: PtBR, EnglishName: "Brazilian Portuguese", NativeLabel: "Português", PromptLabel: "Brazilian Portuguese (Português do Brasil)"},
	{Code: VI, EnglishName: "Vietnamese", NativeLabel: "Tiếng Việt", PromptLabel: "Vietnamese (Tiếng Việt)"},
}

var promptNames = func() map[string]string {
	m := make(map[string]string, len(supportedOptions))
	for _, opt := range supportedOptions {
		m[opt.Code] = opt.PromptLabel
	}
	return m
}()

// Supported returns a copy of all supported output language options.
func Supported() []Option {
	out := make([]Option, len(supportedOptions))
	copy(out, supportedOptions)
	return out
}

// ParseProcessLanguage validates and normalizes an explicit output language code.
// Empty or unrecognized inputs return ("", false).
func ParseProcessLanguage(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	switch s {
	case "en", "en-us", "en-gb":
		return EN, true
	case "zh-cn", "zh", "zh-hans":
		return ZhCN, true
	case "zh-tw", "zh-hk", "zh-hant":
		return ZhTW, true
	case "ja", "ja-jp":
		return JA, true
	case "ko", "ko-kr":
		return KO, true
	case "tr", "tr-tr":
		return TR, true
	case "fr", "fr-fr":
		return FR, true
	case "pt-br", "pt":
		return PtBR, true
	case "vi", "vi-vn":
		return VI, true
	default:
		return "", false
	}
}

// ParseReportLanguage validates and normalizes a report language setting.
// Both "follow" and any explicit process language code are accepted.
func ParseReportLanguage(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if strings.EqualFold(s, Follow) {
		return Follow, true
	}
	return ParseProcessLanguage(s)
}

// ResolveReportLanguage returns the effective concrete language code for reports,
// resolving "follow" (or empty/invalid) against processLang (defaulting to "en").
func ResolveReportLanguage(reportSetting, processLang string) string {
	p := EN
	if parsed, ok := ParseProcessLanguage(processLang); ok {
		p = parsed
	}
	trimmed := strings.TrimSpace(reportSetting)
	if trimmed == "" || strings.EqualFold(trimmed, Follow) {
		return p
	}
	if r, ok := ParseProcessLanguage(trimmed); ok {
		return r
	}
	return p
}

// ResolveOverride resolves an optional per-request override against a fallback
// concrete language code. Empty or "follow" inherits fallback.
func ResolveOverride(override, fallback string) string {
	fb := EN
	if parsed, ok := ParseProcessLanguage(fallback); ok {
		fb = parsed
	}
	trimmed := strings.TrimSpace(override)
	if trimmed == "" || strings.EqualFold(trimmed, Follow) {
		return fb
	}
	if c, ok := ParseProcessLanguage(trimmed); ok {
		return c
	}
	return fb
}

// PromptName returns the descriptive language label used in LLM prompt instructions.
func PromptName(code string) string {
	if c, ok := ParseProcessLanguage(code); ok {
		if label, found := promptNames[c]; found {
			return label
		}
	}
	return promptNames[EN]
}

var (
	stateMu       sync.RWMutex
	configured    bool
	processLang   = EN
	reportSetting = Follow
)

// Set updates the runtime process and report language settings and marks runtime
// language configuration active.
func Set(proc, rep string) {
	p := EN
	if parsed, ok := ParseProcessLanguage(proc); ok {
		p = parsed
	}
	r := Follow
	if parsed, ok := ParseReportLanguage(rep); ok {
		r = parsed
	}
	stateMu.Lock()
	configured = true
	processLang = p
	reportSetting = r
	stateMu.Unlock()
}

// Reset restores the unconfigured default state (English, unconfigured).
func Reset() {
	stateMu.Lock()
	configured = false
	processLang = EN
	reportSetting = Follow
	stateMu.Unlock()
}

// Configured reports whether runtime language settings have been explicitly applied.
func Configured() bool {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return configured
}

// CurrentProcess returns the active process output language code.
func CurrentProcess() string {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return processLang
}

// RawReportSetting returns the stored report language setting ("follow" or a language code).
func RawReportSetting() string {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return reportSetting
}

// CurrentReport returns the effective concrete report language code.
func CurrentReport() string {
	stateMu.RLock()
	p := processLang
	r := reportSetting
	stateMu.RUnlock()
	return ResolveReportLanguage(r, p)
}
