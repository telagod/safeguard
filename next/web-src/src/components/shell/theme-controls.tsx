"use client";

import { Languages, Moon, Sun } from "lucide-react";

import { Button } from "@/components/ui/button";
import { LOCALES, locale, setLocale, t } from "@/i18n";
import { persistPreference } from "@/lib/preferences/preferences-storage";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

export function ThemeToggleButton() {
  const resolved = usePreferencesStore((s) => s.resolvedThemeMode);
  const setThemeMode = usePreferencesStore((s) => s.setThemeMode);
  const isDark = resolved === "dark";
  const toggle = () => {
    const next = isDark ? "light" : "dark";
    setThemeMode(next);
    void persistPreference("theme_mode", next);
  };
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      onClick={toggle}
      aria-label={isDark ? t("Light") : t("Dark")}
      title={isDark ? t("Light") : t("Dark")}
      className="text-muted-foreground hover:text-foreground size-7"
    >
      {isDark ? <Sun className="size-3.5" aria-hidden="true" /> : <Moon className="size-3.5" aria-hidden="true" />}
    </Button>
  );
}

export function LocaleSwitcher() {
  const other = LOCALES.find((l) => l.code !== locale) ?? LOCALES[0];
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      onClick={() => setLocale(other.code)}
      aria-label={t("Language")}
      title={other.label}
      className="text-muted-foreground hover:text-foreground size-7"
    >
      <Languages className="size-3.5" aria-hidden="true" />
    </Button>
  );
}
