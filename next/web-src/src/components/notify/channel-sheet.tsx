"use client";

import * as React from "react";

import { AlertCircleIcon, EyeIcon, EyeOffIcon, Loader2Icon, RotateCcwIcon, XIcon } from "lucide-react";
import { toast } from "sonner";

import {
  CHANNEL_FIELDS,
  isMaskedSecret,
  maskedSecretHint,
  NOTIFY_EVENT_OPTIONS,
  NOTIFY_VERDICT_OPTIONS,
  type NotifyFieldDef,
} from "@/components/notify/channel-fields";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { parseListInput } from "@/lib/time";
import type { NotifyChannel, NotifyChannelInput, NotifyKindMeta } from "@/lib/types";

function formatConfigForForm(config: Record<string, unknown>, fieldDefs: NotifyFieldDef[]): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const def of fieldDefs) {
    const raw = config[def.key];
    if (raw === undefined || raw === null) {
      if (def.kind === "select") out[def.key] = def.options?.[0]?.value ?? "";
      else if (def.kind === "switch") out[def.key] = false;
      else out[def.key] = "";
      continue;
    }
    if (def.kind === "list" && Array.isArray(raw)) {
      out[def.key] = raw.join(", ");
    } else if (def.kind === "kv" && typeof raw === "object" && !Array.isArray(raw)) {
      out[def.key] = Object.entries(raw as Record<string, unknown>)
        .map(([k, v]) => `${k}=${String(v ?? "")}`)
        .join("\n");
    } else {
      out[def.key] = raw;
    }
  }
  return out;
}

export function ChannelSheet({
  open,
  channel,
  kinds,
  onOpenChange,
  onSaved,
}: {
  open: boolean;
  channel: NotifyChannel | null;
  kinds: NotifyKindMeta[];
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const isEditing = channel !== null;
  const defaultKind = kinds[0]?.kind ?? "webhook";

  const [name, setName] = React.useState("");
  const [kind, setKind] = React.useState(defaultKind);
  const [mode, setMode] = React.useState<"realtime" | "digest">("realtime");
  const [enabled, setEnabled] = React.useState(true);
  const [ratePerMin, setRatePerMin] = React.useState("20");
  const [events, setEvents] = React.useState<string[]>(["run_done", "loot_verified"]);
  const [minVerdict, setMinVerdict] = React.useState("__any__");

  const [config, setConfig] = React.useState<Record<string, unknown>>({});
  // Preserves backend __masked__:… values so untouched secret fields echo back verbatim.
  const [maskedOriginals, setMaskedOriginals] = React.useState<Record<string, string>>({});
  const [clearedSecrets, setClearedSecrets] = React.useState<Record<string, boolean>>({});
  const [visibleSecrets, setVisibleSecrets] = React.useState<Record<string, boolean>>({});

  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");

  const kindMeta = React.useMemo(() => kinds.find((k) => k.kind === kind), [kinds, kind]);
  const fieldDefs = CHANNEL_FIELDS[kind] ?? [];
  const secretKeySet = React.useMemo(() => new Set(kindMeta?.secret_keys ?? []), [kindMeta]);

  React.useEffect(() => {
    if (!open) return;
    setError("");
    setClearedSecrets({});
    setVisibleSecrets({});
    if (channel) {
      const defs = CHANNEL_FIELDS[channel.kind] ?? [];
      setName(channel.name);
      setKind(channel.kind);
      setMode(channel.mode);
      setEnabled(channel.enabled);
      setRatePerMin(String(channel.rate_per_min || 20));
      setEvents(channel.filter.events ?? []);
      setMinVerdict(channel.filter.min_verdict ?? "__any__");

      const originals: Record<string, string> = {};
      const formatted = formatConfigForForm(channel.config, defs);
      for (const [k, v] of Object.entries(channel.config)) {
        if (isMaskedSecret(v)) {
          originals[k] = v;
          formatted[k] = "";
        }
      }
      setMaskedOriginals(originals);
      setConfig(formatted);
    } else {
      const initialKind = kinds[0]?.kind ?? "webhook";
      const meta = kinds.find((k) => k.kind === initialKind);
      const defs = CHANNEL_FIELDS[initialKind] ?? [];
      setName("");
      setKind(initialKind);
      setMode("realtime");
      setEnabled(true);
      setRatePerMin(String(meta?.default_rate_per_min ?? 20));
      setEvents(["run_done", "loot_verified"]);
      setMinVerdict("__any__");
      setMaskedOriginals({});
      setConfig(formatConfigForForm({}, defs));
    }
  }, [open, channel, kinds]);

  function handleKindChange(nextKind: string) {
    setKind(nextKind);
    const meta = kinds.find((k) => k.kind === nextKind);
    if (meta) setRatePerMin(String(meta.default_rate_per_min));
    setMaskedOriginals({});
    setClearedSecrets({});
    setConfig(formatConfigForForm({}, CHANNEL_FIELDS[nextKind] ?? []));
  }

  function toggleEvent(ev: string, checked: boolean) {
    setEvents((prev) => {
      if (checked) return prev.includes(ev) ? prev : [...prev, ev];
      return prev.filter((item) => item !== ev);
    });
  }

  function updateField(key: string, value: unknown) {
    setConfig((prev) => ({ ...prev, [key]: value }));
    if (clearedSecrets[key]) {
      setClearedSecrets((prev) => ({ ...prev, [key]: false }));
    }
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const trimmedName = name.trim();
    if (!trimmedName) {
      setError(t("Channel name is required"));
      return;
    }

    const builtConfig: Record<string, unknown> = {};
    for (const def of fieldDefs) {
      const val = config[def.key];
      const originalMasked = maskedOriginals[def.key];
      const isCleared = Boolean(clearedSecrets[def.key]);

      if (originalMasked) {
        if (isCleared) {
          builtConfig[def.key] = "";
        } else if (typeof val === "string" && val.trim() !== "") {
          builtConfig[def.key] = val.trim();
        } else {
          // Echo back __masked__:… unchanged so the backend preserves the stored secret.
          builtConfig[def.key] = originalMasked;
        }
        continue;
      }

      if (def.kind === "switch") {
        builtConfig[def.key] = Boolean(val);
      } else if (def.kind === "number") {
        const n = Number(val);
        if (String(val ?? "").trim() && Number.isFinite(n)) builtConfig[def.key] = Math.trunc(n);
      } else if (def.kind === "list") {
        builtConfig[def.key] = parseListInput(String(val ?? ""));
      } else {
        builtConfig[def.key] = typeof val === "string" ? val.trim() : (val ?? "");
      }
    }

    const parsedRate = Math.trunc(Number(ratePerMin));
    const input: NotifyChannelInput = {
      name: trimmedName,
      kind,
      config: builtConfig,
      mode,
      enabled,
      rate_per_min: Number.isFinite(parsedRate) && parsedRate > 0 ? parsedRate : (kindMeta?.default_rate_per_min ?? 20),
      filter: {
        events,
        ...(minVerdict !== "__any__" ? { min_verdict: minVerdict } : {}),
      },
    };

    setSaving(true);
    setError("");
    try {
      if (channel) {
        await api.updateNotifyChannel(channel.id, input);
        toast.success(t("Updated channel {name}", { name: trimmedName }));
      } else {
        await api.createNotifyChannel(input);
        toast.success(t("Created channel {name}", { name: trimmedName }));
      }
      onSaved();
      onOpenChange(false);
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="w-full overflow-y-auto sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>{isEditing ? t("Edit notification channel") : t("Add notification channel")}</SheetTitle>
          <SheetDescription>
            {t("Configure destination credentials, delivery mode, and event filters.")}
          </SheetDescription>
        </SheetHeader>

        <form id="notify-channel-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-4 px-4 pb-2">
          {error && (
            <Alert variant="destructive">
              <AlertCircleIcon />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="notify-name">{t("Name")}</Label>
              <Input
                id="notify-name"
                value={name}
                disabled={saving}
                placeholder={t("Ops webhook")}
                onChange={(e) => {
                  setName(e.target.value);
                  setError("");
                }}
              />
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="notify-kind">{t("Channel type")}</Label>
              <Select value={kind} disabled={saving || isEditing} onValueChange={handleKindChange}>
                <SelectTrigger id="notify-kind" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {kinds.map((k) => (
                    <SelectItem key={k.kind} value={k.kind}>
                      {k.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="notify-mode">{t("Delivery mode")}</Label>
              <Select value={mode} disabled={saving} onValueChange={(v) => setMode(v as "realtime" | "digest")}>
                <SelectTrigger id="notify-mode" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="realtime">{t("Realtime")}</SelectItem>
                  <SelectItem value="digest">{t("Digest")}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="notify-rate">{t("Rate limit (/ min)")}</Label>
              <Input
                id="notify-rate"
                type="number"
                min={1}
                value={ratePerMin}
                disabled={saving}
                onChange={(e) => setRatePerMin(e.target.value)}
              />
            </div>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
            <Label htmlFor="notify-enabled" className="cursor-pointer text-xs">
              {t("Enabled")}
            </Label>
            <Switch id="notify-enabled" checked={enabled} disabled={saving} onCheckedChange={setEnabled} />
          </div>

          {/* Dynamic per-kind config fields */}
          <div className="grid gap-3 border-t pt-3">
            <p className="text-muted-foreground text-xs font-medium">{t("Destination configuration")}</p>
            {fieldDefs.map((def) => {
              const id = `notify-cfg-${def.key}`;
              const val = config[def.key];
              const isSecret = def.kind === "password" || secretKeySet.has(def.key);
              const originalMasked = maskedOriginals[def.key];
              const isCleared = Boolean(clearedSecrets[def.key]);
              const isVisible = Boolean(visibleSecrets[def.key]);

              if (def.kind === "switch") {
                return (
                  <div key={def.key} className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
                    <div className="grid gap-0.5">
                      <Label htmlFor={id} className="cursor-pointer text-xs">
                        {def.label}
                      </Label>
                      {def.help && <p className="text-muted-foreground text-[11px]">{def.help}</p>}
                    </div>
                    <Switch
                      id={id}
                      checked={val === true}
                      disabled={saving}
                      onCheckedChange={(v) => updateField(def.key, v)}
                    />
                  </div>
                );
              }

              if (def.kind === "select") {
                return (
                  <div key={def.key} className="grid gap-1.5">
                    <Label htmlFor={id}>{def.label}</Label>
                    <Select
                      value={String(val || def.options?.[0]?.value || "")}
                      disabled={saving}
                      onValueChange={(v) => updateField(def.key, v)}
                    >
                      <SelectTrigger id={id} className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {(def.options ?? []).map((opt) => (
                          <SelectItem key={opt.value} value={opt.value}>
                            {opt.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    {def.help && <p className="text-muted-foreground text-xs">{def.help}</p>}
                  </div>
                );
              }

              if (def.kind === "textarea" || def.kind === "kv") {
                return (
                  <div key={def.key} className="grid gap-1.5">
                    <Label htmlFor={id}>{def.label}</Label>
                    <Textarea
                      id={id}
                      rows={3}
                      value={String(val ?? "")}
                      disabled={saving}
                      placeholder={def.placeholder}
                      onChange={(e) => updateField(def.key, e.target.value)}
                      className="font-mono text-xs"
                    />
                    {def.help && <p className="text-muted-foreground text-xs">{def.help}</p>}
                  </div>
                );
              }

              if (isSecret) {
                const hint = originalMasked ? maskedSecretHint(originalMasked) : "";
                let placeholder = def.placeholder ?? "";
                if (isCleared) {
                  placeholder = t("Will be cleared on save");
                } else if (originalMasked) {
                  placeholder = t("Configured ({hint}), leave blank to keep", { hint });
                }
                return (
                  <div key={def.key} className="grid gap-1.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <Label htmlFor={id}>{def.label}</Label>
                      {isCleared && (
                        <Badge variant="destructive" className="text-[11px] font-normal">
                          {t("Pending clear")}
                        </Badge>
                      )}
                      {!isCleared && originalMasked && (
                        <Badge
                          variant="outline"
                          className="border-emerald-500/30 bg-emerald-500/10 font-mono text-[11px] font-normal text-emerald-700 dark:text-emerald-300"
                        >
                          {t("Set · {hint}", { hint })}
                        </Badge>
                      )}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <div className="relative min-w-0 flex-1">
                        <Input
                          id={id}
                          type={isVisible ? "text" : "password"}
                          autoComplete="off"
                          value={String(val ?? "")}
                          disabled={saving || isCleared}
                          placeholder={placeholder}
                          onChange={(e) => updateField(def.key, e.target.value)}
                          className="pr-8 font-mono text-xs"
                        />
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          disabled={saving || isCleared}
                          onClick={() => setVisibleSecrets((p) => ({ ...p, [def.key]: !p[def.key] }))}
                          aria-label={isVisible ? t("Hide secret") : t("Show secret")}
                          className="text-muted-foreground hover:text-foreground absolute top-1/2 right-1 -translate-y-1/2"
                        >
                          {isVisible ? <EyeOffIcon className="size-3.5" /> : <EyeIcon className="size-3.5" />}
                        </Button>
                      </div>
                      {originalMasked &&
                        (isCleared ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={saving}
                            onClick={() => setClearedSecrets((p) => ({ ...p, [def.key]: false }))}
                          >
                            <RotateCcwIcon className="size-3.5" />
                            {t("Undo")}
                          </Button>
                        ) : (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={saving}
                            onClick={() => {
                              updateField(def.key, "");
                              setClearedSecrets((p) => ({ ...p, [def.key]: true }));
                            }}
                          >
                            <XIcon className="size-3.5" />
                            {t("Clear")}
                          </Button>
                        ))}
                    </div>
                    {def.help && <p className="text-muted-foreground text-xs">{def.help}</p>}
                  </div>
                );
              }

              return (
                <div key={def.key} className="grid gap-1.5">
                  <Label htmlFor={id}>{def.label}</Label>
                  <Input
                    id={id}
                    type={def.kind === "number" ? "number" : "text"}
                    value={String(val ?? "")}
                    disabled={saving}
                    placeholder={def.placeholder}
                    onChange={(e) => updateField(def.key, e.target.value)}
                    className={def.kind === "number" ? "" : "font-mono text-xs"}
                  />
                  {def.help && <p className="text-muted-foreground text-xs">{def.help}</p>}
                </div>
              );
            })}
          </div>

          {/* Event filters */}
          <div className="grid gap-3 border-t pt-3">
            <p className="text-muted-foreground text-xs font-medium">{t("Event subscriptions")}</p>
            <div className="grid gap-2 sm:grid-cols-2">
              {NOTIFY_EVENT_OPTIONS.map((opt) => {
                const checkId = `notify-event-${opt.value}`;
                return (
                  <div
                    key={opt.value}
                    className="hover:bg-muted/50 flex items-center gap-2 rounded-md border px-2.5 py-2 text-xs"
                  >
                    <Checkbox
                      id={checkId}
                      checked={events.includes(opt.value)}
                      disabled={saving}
                      onCheckedChange={(v) => toggleEvent(opt.value, v === true)}
                    />
                    <Label htmlFor={checkId} className="cursor-pointer truncate font-normal">
                      {opt.label}
                    </Label>
                  </div>
                );
              })}
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="notify-min-verdict">{t("Minimum verdict")}</Label>
              <Select value={minVerdict} disabled={saving} onValueChange={setMinVerdict}>
                <SelectTrigger id="notify-min-verdict" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {NOTIFY_VERDICT_OPTIONS.map((opt) => (
                    <SelectItem key={opt.value} value={opt.value}>
                      {opt.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
        </form>

        <SheetFooter className="border-t sm:flex-row sm:justify-end">
          <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="notify-channel-form" disabled={saving}>
            {saving && <Loader2Icon className="animate-spin" />}
            {isEditing ? t("Save changes") : t("Create channel")}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}
