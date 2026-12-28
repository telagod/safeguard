"use client";

import * as React from "react";

import { EyeIcon, EyeOffIcon, RotateCcwIcon, XIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";

export const SECRET_CLEAR_SENTINEL = "__clear__";

export interface SecretFieldState {
  value: string;
  cleared: boolean;
}

export function emptySecretState(): SecretFieldState {
  return { value: "", cleared: false };
}

/** Resolve a SecretFieldState for PUT /api/settings: undefined keeps stored, "__clear__" clears, non-empty replaces. */
export function serializeSecretField(state: SecretFieldState): string | undefined {
  if (state.cleared) return SECRET_CLEAR_SENTINEL;
  const trimmed = state.value.trim();
  return trimmed ? trimmed : undefined;
}

export function SecretInput({
  id,
  label,
  description,
  isSet,
  hint,
  state,
  onChange,
  placeholder,
  disabled,
  autoComplete = "off",
}: {
  id: string;
  label: string;
  description?: string;
  isSet: boolean;
  hint?: string;
  state: SecretFieldState;
  onChange: (next: SecretFieldState) => void;
  placeholder?: string;
  disabled?: boolean;
  autoComplete?: string;
}) {
  const [visible, setVisible] = React.useState(false);

  let effectivePlaceholder = placeholder ?? "";
  if (state.cleared) {
    effectivePlaceholder = t("Will be cleared on save");
  } else if (isSet) {
    effectivePlaceholder = hint
      ? t("Configured ({hint}), leave blank to keep", { hint })
      : t("Configured, leave blank to keep");
  }

  const isDisabled = Boolean(disabled) || state.cleared;

  return (
    <div className="grid gap-1.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Label htmlFor={id}>{label}</Label>
        <div className="flex items-center gap-1.5">
          {state.cleared && (
            <Badge variant="destructive" className="text-[11px] font-normal">
              {t("Pending clear")}
            </Badge>
          )}
          {!state.cleared && isSet && (
            <Badge
              variant="outline"
              className="border-emerald-500/30 bg-emerald-500/10 font-mono text-[11px] font-normal text-emerald-700 dark:text-emerald-300"
            >
              {hint ? t("Set · {hint}", { hint }) : t("Set")}
            </Badge>
          )}
          {!state.cleared && !isSet && <span className="text-muted-foreground text-xs">{t("Not set")}</span>}
        </div>
      </div>
      <div className="flex items-center gap-1.5">
        <div className="relative min-w-0 flex-1">
          <Input
            id={id}
            type={visible ? "text" : "password"}
            autoComplete={autoComplete}
            value={state.value}
            disabled={isDisabled}
            placeholder={effectivePlaceholder}
            onChange={(e) => onChange({ value: e.target.value, cleared: false })}
            className="pr-8 font-mono text-xs"
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            disabled={isDisabled}
            onClick={() => setVisible((v) => !v)}
            aria-label={visible ? t("Hide secret") : t("Show secret")}
            className="text-muted-foreground hover:text-foreground absolute top-1/2 right-1 -translate-y-1/2"
          >
            {visible ? <EyeOffIcon className="size-3.5" /> : <EyeIcon className="size-3.5" />}
          </Button>
        </div>
        {state.cleared ? (
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={disabled}
            onClick={() => onChange({ value: "", cleared: false })}
          >
            <RotateCcwIcon className="size-3.5" aria-hidden="true" />
            {t("Undo")}
          </Button>
        ) : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={Boolean(disabled) || (!isSet && !state.value)}
            onClick={() => onChange({ value: "", cleared: isSet })}
            aria-label={t("Clear {label}", { label })}
          >
            <XIcon className="size-3.5" aria-hidden="true" />
            {t("Clear")}
          </Button>
        )}
      </div>
      {description && <p className="text-muted-foreground text-xs">{description}</p>}
    </div>
  );
}
