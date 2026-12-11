package server

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
)

const (
	settingOutputLanguage = "output_language"
	settingReportLanguage = "report_language"
	envOutputLanguage     = "SAFEGUARD_OUTPUT_LANGUAGE"
	envReportLanguage     = "SAFEGUARD_REPORT_LANGUAGE"
)

// startupLanguages resolves the initial process and report output languages
// with precedence: valid DB setting > valid environment variable > defaults
// ("en" / "follow"). configured is true whenever at least one setting or env
// override was explicitly present and valid.
func startupLanguages(pg *db.DB) (outLang, repSetting string, configured bool) {
	outLang = lang.EN
	repSetting = lang.Follow

	outFromDB := false
	if pg != nil {
		if v, ok, err := pg.GetSetting(settingOutputLanguage); err != nil {
			log.Printf("[lang] read %s setting: %v; using %s", settingOutputLanguage, err, envOutputLanguage)
		} else if ok {
			if code, valid := lang.ParseProcessLanguage(v); valid {
				outLang = code
				outFromDB = true
				configured = true
			} else {
				log.Printf("[lang] stored %s=%q is invalid; using %s", settingOutputLanguage, v, envOutputLanguage)
			}
		}
	}
	if !outFromDB {
		if env := strings.TrimSpace(os.Getenv(envOutputLanguage)); env != "" {
			if code, valid := lang.ParseProcessLanguage(env); valid {
				outLang = code
				configured = true
			} else {
				log.Printf("[lang] %s=%q is invalid; using %s", envOutputLanguage, env, lang.EN)
			}
		}
	}

	repFromDB := false
	if pg != nil {
		if v, ok, err := pg.GetSetting(settingReportLanguage); err != nil {
			log.Printf("[lang] read %s setting: %v; using %s", settingReportLanguage, err, envReportLanguage)
		} else if ok {
			if code, valid := lang.ParseReportLanguage(v); valid {
				repSetting = code
				repFromDB = true
				configured = true
			} else {
				log.Printf("[lang] stored %s=%q is invalid; using %s", settingReportLanguage, v, envReportLanguage)
			}
		}
	}
	if !repFromDB {
		if env := strings.TrimSpace(os.Getenv(envReportLanguage)); env != "" {
			if code, valid := lang.ParseReportLanguage(env); valid {
				repSetting = code
				configured = true
			} else {
				log.Printf("[lang] %s=%q is invalid; using %s", envReportLanguage, env, lang.Follow)
			}
		}
	}

	return outLang, repSetting, configured
}

func applyStartupLanguages(pg *db.DB) (outLang, repSetting string) {
	var configured bool
	outLang, repSetting, configured = startupLanguages(pg)
	if configured {
		lang.Set(outLang, repSetting)
	} else {
		lang.Reset()
	}
	return outLang, repSetting
}

// OutputLanguage returns the active natural-language code for agent processes.
func (m *Manager) OutputLanguage() string {
	if m == nil {
		return lang.CurrentProcess()
	}
	m.langMu.RLock()
	v := m.outputLang
	m.langMu.RUnlock()
	if v != "" {
		return v
	}
	return lang.CurrentProcess()
}

// ReportLanguage returns the stored report language setting ("follow" or a language code).
func (m *Manager) ReportLanguage() string {
	if m == nil {
		return lang.RawReportSetting()
	}
	m.langMu.RLock()
	v := m.reportLang
	m.langMu.RUnlock()
	if v != "" {
		return v
	}
	return lang.RawReportSetting()
}

// EffectiveReportLanguage returns the concrete language code resolved for reports.
func (m *Manager) EffectiveReportLanguage() string {
	return lang.ResolveReportLanguage(m.ReportLanguage(), m.OutputLanguage())
}

// SetOutputLanguage validates, persists, and activates the process output language.
func (m *Manager) SetOutputLanguage(raw string) error {
	code, ok := lang.ParseProcessLanguage(raw)
	if !ok {
		return fmt.Errorf("output_language must be one of: en, zh-CN, zh-TW, ja, ko, tr, fr, pt-BR, vi")
	}
	if m != nil && m.pg != nil {
		if err := m.pg.SetSetting(settingOutputLanguage, code); err != nil {
			return err
		}
	}
	rep := lang.RawReportSetting()
	if m != nil {
		m.langMu.Lock()
		m.outputLang = code
		if m.reportLang != "" {
			rep = m.reportLang
		}
		m.langMu.Unlock()
	}
	lang.Set(code, rep)
	return nil
}

// SetReportLanguage validates, persists, and activates the report output language setting.
func (m *Manager) SetReportLanguage(raw string) error {
	code, ok := lang.ParseReportLanguage(raw)
	if !ok {
		return fmt.Errorf("report_language must be follow or one of: en, zh-CN, zh-TW, ja, ko, tr, fr, pt-BR, vi")
	}
	if m != nil && m.pg != nil {
		if err := m.pg.SetSetting(settingReportLanguage, code); err != nil {
			return err
		}
	}
	proc := lang.CurrentProcess()
	if m != nil {
		m.langMu.Lock()
		m.reportLang = code
		if m.outputLang != "" {
			proc = m.outputLang
		}
		m.langMu.Unlock()
	}
	lang.Set(proc, code)
	return nil
}
