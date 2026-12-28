"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import { AlertCircleIcon, Loader2Icon, RocketIcon } from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { parseListInput } from "@/lib/time";
import {
  type CreateRunInput,
  type DefaultsSettings,
  isDelegatedRunResult,
  type LLMProfile,
  type Run,
} from "@/lib/types";

export function NewRunSheet({
  open,
  onOpenChange,
  profiles,
  defaults,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  profiles: LLMProfile[];
  defaults?: DefaultsSettings;
  onCreated?: (run: Run) => void;
}) {
  const router = useRouter();
  const [target, setTarget] = React.useState("");
  const [objective, setObjective] = React.useState("");
  const [scopeDomains, setScopeDomains] = React.useState("");
  const [scopeCidrs, setScopeCidrs] = React.useState("");
  const [allowPublicEgress, setAllowPublicEgress] = React.useState(false);
  const [enableIntel, setEnableIntel] = React.useState(false);
  const [maxRounds, setMaxRounds] = React.useState("");
  const [maxDurationSec, setMaxDurationSec] = React.useState("");
  const [maxTokens, setMaxTokens] = React.useState("");
  const [selectedProfileIds, setSelectedProfileIds] = React.useState<number[]>([]);
  const [rotate, setRotate] = React.useState(true);
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState("");

  React.useEffect(() => {
    if (!open) return;
    setError("");
    if (defaults) {
      setMaxRounds((prev) => prev || String(defaults.max_rounds));
      setMaxDurationSec((prev) => prev || String(defaults.max_duration_sec));
      setMaxTokens((prev) => prev || (defaults.max_tokens > 0 ? String(defaults.max_tokens) : ""));
    }
  }, [open, defaults]);

  function toggleProfile(id: number, checked: boolean) {
    setSelectedProfileIds((prev) => {
      if (checked) return prev.includes(id) ? prev : [...prev, id];
      return prev.filter((item) => item !== id);
    });
  }

  function resetForm() {
    setTarget("");
    setObjective("");
    setScopeDomains("");
    setScopeCidrs("");
    setAllowPublicEgress(false);
    setEnableIntel(false);
    setMaxRounds(defaults ? String(defaults.max_rounds) : "");
    setMaxDurationSec(defaults ? String(defaults.max_duration_sec) : "");
    setMaxTokens(defaults && defaults.max_tokens > 0 ? String(defaults.max_tokens) : "");
    setSelectedProfileIds([]);
    setRotate(true);
    setError("");
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const trimmedTarget = target.trim();
    if (!trimmedTarget) {
      setError(t("Target is required"));
      return;
    }

    const input: CreateRunInput = {
      target: trimmedTarget,
      ...(objective.trim() ? { objective: objective.trim() } : {}),
      allow_public_egress: allowPublicEgress,
      enable_intel: enableIntel,
    };

    const domains = parseListInput(scopeDomains);
    if (domains.length > 0) input.scope_domains = domains;
    const cidrs = parseListInput(scopeCidrs);
    if (cidrs.length > 0) input.scope_cidrs = cidrs;

    const rounds = Math.trunc(Number(maxRounds));
    if (maxRounds.trim() && Number.isFinite(rounds) && rounds > 0) input.max_rounds = rounds;
    const dur = Math.trunc(Number(maxDurationSec));
    if (maxDurationSec.trim() && Number.isFinite(dur) && dur > 0) input.max_duration_sec = dur;
    const tok = Math.trunc(Number(maxTokens));
    if (maxTokens.trim() && Number.isFinite(tok) && tok > 0) input.max_tokens = tok;

    if (selectedProfileIds.length > 0) {
      input.profile_ids = selectedProfileIds;
      input.rotate = rotate;
    }

    setSubmitting(true);
    setError("");
    try {
      const res = await api.createRun(input);
      if (isDelegatedRunResult(res)) {
        toast.info(res.message || t("Delegated to supervisor for review"));
        resetForm();
        onOpenChange(false);
        router.push("/chat");
        return;
      }
      toast.success(t("Run started for {target}", { target: res.target }));
      onCreated?.(res);
      resetForm();
      onOpenChange(false);
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="w-full overflow-y-auto sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>{t("New run")}</SheetTitle>
          <SheetDescription>
            {t("Configure target, scope, budgets, and model profiles for a new automated run.")}
          </SheetDescription>
        </SheetHeader>

        <form id="new-run-sheet-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-4 px-4 pb-2">
          {error && (
            <Alert variant="destructive">
              <AlertCircleIcon />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}

          <div className="grid gap-1.5">
            <Label htmlFor="sheet-run-target">{t("Target")}</Label>
            <Input
              id="sheet-run-target"
              value={target}
              disabled={submitting}
              placeholder={t("app.example.com or https://app.example.com")}
              onChange={(e) => {
                setTarget(e.target.value);
                setError("");
              }}
              className="font-mono text-sm"
            />
          </div>

          <div className="grid gap-1.5">
            <Label htmlFor="sheet-run-objective">{t("Objective (optional)")}</Label>
            <Textarea
              id="sheet-run-objective"
              rows={3}
              value={objective}
              disabled={submitting}
              placeholder={t("Describe what to verify, key entrypoints, or areas of concern…")}
              onChange={(e) => setObjective(e.target.value)}
            />
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="sheet-scope-domains">{t("Scope domains")}</Label>
              <Textarea
                id="sheet-scope-domains"
                rows={2}
                value={scopeDomains}
                disabled={submitting}
                placeholder="app.example.com, api.example.com"
                onChange={(e) => setScopeDomains(e.target.value)}
                className="font-mono text-xs"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="sheet-scope-cidrs">{t("Scope CIDRs")}</Label>
              <Textarea
                id="sheet-scope-cidrs"
                rows={2}
                value={scopeCidrs}
                disabled={submitting}
                placeholder="203.0.113.0/24"
                onChange={(e) => setScopeCidrs(e.target.value)}
                className="font-mono text-xs"
              />
            </div>
          </div>

          <div className="grid gap-2.5">
            <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
              <div className="grid gap-0.5">
                <Label htmlFor="sheet-public-egress" className="cursor-pointer text-xs">
                  {t("Allow public egress")}
                </Label>
                <p className="text-muted-foreground text-[11px]">
                  {t("Permit the sandbox to reach public hosts beyond scoped domains.")}
                </p>
              </div>
              <Switch
                id="sheet-public-egress"
                checked={allowPublicEgress}
                disabled={submitting}
                onCheckedChange={setAllowPublicEgress}
              />
            </div>

            <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
              <div className="grid gap-0.5">
                <Label htmlFor="sheet-enable-intel" className="cursor-pointer text-xs">
                  {t("Enable external intelligence")}
                </Label>
                <p className="text-muted-foreground text-[11px]">
                  {t("Requires web search, Shodan, or FOFA to be enabled in Settings.")}
                </p>
              </div>
              <Switch
                id="sheet-enable-intel"
                checked={enableIntel}
                disabled={submitting}
                onCheckedChange={setEnableIntel}
              />
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-3">
            <div className="grid gap-1.5">
              <Label htmlFor="sheet-max-rounds" className="text-xs">
                {t("Max rounds")}
              </Label>
              <Input
                id="sheet-max-rounds"
                type="number"
                min={0}
                value={maxRounds}
                disabled={submitting}
                placeholder={String(defaults?.max_rounds ?? 80)}
                onChange={(e) => setMaxRounds(e.target.value)}
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="sheet-max-duration" className="text-xs">
                {t("Max duration (seconds)")}
              </Label>
              <Input
                id="sheet-max-duration"
                type="number"
                min={0}
                value={maxDurationSec}
                disabled={submitting}
                placeholder={String(defaults?.max_duration_sec ?? 7200)}
                onChange={(e) => setMaxDurationSec(e.target.value)}
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="sheet-max-tokens" className="text-xs">
                {t("Max tokens")}
              </Label>
              <Input
                id="sheet-max-tokens"
                type="number"
                min={0}
                value={maxTokens}
                disabled={submitting}
                placeholder={t("Default")}
                onChange={(e) => setMaxTokens(e.target.value)}
              />
            </div>
          </div>

          <div className="grid gap-2">
            <div className="flex items-center justify-between gap-2">
              <Label className="text-xs">{t("Model profiles (optional)")}</Label>
              <span className="text-muted-foreground text-[11px]">
                {selectedProfileIds.length === 0
                  ? t("Auto (active profile + failover pool)")
                  : t("{count} selected", { count: selectedProfileIds.length })}
              </span>
            </div>
            {profiles.length === 0 ? (
              <p className="text-muted-foreground rounded-lg border px-3 py-2 text-xs">
                {t("No model channels configured")}
              </p>
            ) : (
              <div className="grid max-h-40 gap-1.5 overflow-y-auto rounded-lg border p-2.5">
                {profiles.map((p) => {
                  const checked = selectedProfileIds.includes(p.id);
                  const checkId = `sheet-profile-${p.id}`;
                  return (
                    <div
                      key={p.id}
                      className="hover:bg-muted/50 flex items-center gap-2.5 rounded-md px-2 py-1.5 text-xs"
                    >
                      <Checkbox
                        id={checkId}
                        checked={checked}
                        disabled={submitting}
                        onCheckedChange={(v) => toggleProfile(p.id, v === true)}
                      />
                      <Label htmlFor={checkId} className="min-w-0 flex-1 cursor-pointer truncate font-medium">
                        {p.name}
                      </Label>
                      <span className="text-muted-foreground truncate font-mono text-[11px]">{p.model}</span>
                    </div>
                  );
                })}
              </div>
            )}
            {selectedProfileIds.length > 0 && (
              <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2">
                <Label htmlFor="sheet-rotate" className="cursor-pointer text-xs">
                  {t("Allow fallback to other pool profiles")}
                </Label>
                <Switch id="sheet-rotate" checked={rotate} disabled={submitting} onCheckedChange={setRotate} />
              </div>
            )}
          </div>
        </form>

        <SheetFooter className="border-t sm:flex-row sm:justify-between">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => {
              onOpenChange(false);
              router.push("/");
            }}
          >
            {t("Full launch form")}
          </Button>
          <div className="flex items-center justify-end gap-2">
            <Button type="button" variant="outline" disabled={submitting} onClick={() => onOpenChange(false)}>
              {t("Cancel")}
            </Button>
            <Button type="submit" form="new-run-sheet-form" disabled={submitting}>
              {submitting ? <Loader2Icon className="animate-spin" /> : <RocketIcon />}
              {submitting ? t("Starting…") : t("Start run")}
            </Button>
          </div>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}
