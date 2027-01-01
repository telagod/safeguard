"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import { AlertCircleIcon, ChevronDownIcon, Loader2Icon, PlusIcon, RocketIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { CANONICAL_EGRESS_RULE_KINDS, normalizeEgressRuleKind } from "@/components/runs/run-action-dialogs";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Sheet,
  SheetBody,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { parseListInput } from "@/lib/time";
import {
  type CreateRunInput,
  type DefaultsSettings,
  type EgressRule,
  isDelegatedRunResult,
  type LLMProfile,
  type Run,
} from "@/lib/types";
import { cn } from "@/lib/utils";

interface KeyedDenyRule {
  key: string;
  rule: EgressRule;
}

export function NewRunSheet({
  open,
  onOpenChange,
  profiles: profilesProp,
  defaults: defaultsProp,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  profiles?: LLMProfile[];
  defaults?: DefaultsSettings;
  onCreated?: (run: Run) => void;
}) {
  const router = useRouter();
  const selfMeta = useSnapshot(
    open && (profilesProp === undefined || defaultsProp === undefined) ? "new-run-sheet:self-meta" : null,
    async (signal) => {
      const [pr, st] = await Promise.all([
        api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] as LLMProfile[] })),
        api.settings(signal).catch(() => undefined),
      ]);
      return {
        profiles: pr.profiles ?? pr.items ?? [],
        defaults: st?.settings.defaults as DefaultsSettings | undefined,
      };
    },
    0,
  );
  const profiles = profilesProp ?? selfMeta.value?.profiles ?? [];
  const defaults = defaultsProp ?? selfMeta.value?.defaults;
  const [advancedOpen, setAdvancedOpen] = React.useState(false);
  const [denyRules, setDenyRules] = React.useState<KeyedDenyRule[]>([]);
  const nextRuleKey = React.useRef(1);
  const [target, setTarget] = React.useState("");
  const [objective, setObjective] = React.useState("");
  const [scopeDomains, setScopeDomains] = React.useState("");
  const [scopeCidrs, setScopeCidrs] = React.useState("");
  const [allowPublicEgress, setAllowPublicEgress] = React.useState(true);
  const [enableIntel, setEnableIntel] = React.useState(false);
  const [maxRounds, setMaxRounds] = React.useState("");
  const [maxDurationSec, setMaxDurationSec] = React.useState("");
  const [selectedProfileIds, setSelectedProfileIds] = React.useState<number[]>([]);
  const [rotate, setRotate] = React.useState(true);
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState("");

  const wasOpenRef = React.useRef(false);
  React.useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      return;
    }
    setError("");
    if (!wasOpenRef.current) {
      wasOpenRef.current = true;
      if (defaults) {
        setMaxRounds(defaults.max_rounds > 0 ? String(defaults.max_rounds) : "");
        setMaxDurationSec(defaults.max_duration_sec > 0 ? String(defaults.max_duration_sec) : "");
      }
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
    setAllowPublicEgress(true);
    setEnableIntel(false);
    setMaxRounds(defaults && defaults.max_rounds > 0 ? String(defaults.max_rounds) : "");
    setMaxDurationSec(defaults && defaults.max_duration_sec > 0 ? String(defaults.max_duration_sec) : "");
    setSelectedProfileIds([]);
    setRotate(true);
    setDenyRules([]);
    setAdvancedOpen(false);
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

    const rounds = maxRounds.trim() ? Math.trunc(Number(maxRounds)) : 0;
    if (Number.isFinite(rounds) && rounds >= 0) input.max_rounds = rounds;
    const dur = maxDurationSec.trim() ? Math.trunc(Number(maxDurationSec)) : 0;
    if (Number.isFinite(dur) && dur >= 0) input.max_duration_sec = dur;

    if (selectedProfileIds.length > 0) {
      input.profile_ids = selectedProfileIds;
      input.rotate = rotate;
    }

    const validDeny = denyRules
      .map((r) => ({ kind: r.rule.kind, pattern: r.rule.pattern.trim() }))
      .filter((r) => r.pattern.length > 0);
    if (validDeny.length > 0) input.deny_rules = validDeny;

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
      router.push(`/runs/detail?id=${encodeURIComponent(res.id)}`);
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
      <SheetContent side="right" size="lg">
        <SheetHeader>
          <SheetTitle>{t("New run")}</SheetTitle>
          <SheetDescription>
            {t("Configure target, scope, budgets, and model profiles for a new automated run.")}
          </SheetDescription>
        </SheetHeader>

        <SheetBody>
          <form id="new-run-sheet-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-4">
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
                    {t(
                      "Public egress is enabled by default; turning it off restricts the sandbox to scoped domains/CIDRs only.",
                    )}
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
                  placeholder={t("0 = unlimited")}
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
                  placeholder={t("0 = unlimited")}
                  onChange={(e) => setMaxDurationSec(e.target.value)}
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
            <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
              <CollapsibleTrigger asChild>
                <Button type="button" variant="ghost" size="sm" className="w-full justify-between px-3 text-xs">
                  <span>{t("Advanced egress rules")}</span>
                  <ChevronDownIcon className={cn("size-3.5 transition-transform", advancedOpen && "rotate-180")} />
                </Button>
              </CollapsibleTrigger>
              <CollapsibleContent className="pt-2">
                <div className="grid gap-2 rounded-lg border p-3">
                  <div className="flex items-center justify-between">
                    <Label className="text-xs">{t("Deny rules")}</Label>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      onClick={() =>
                        setDenyRules((prev) => [
                          ...prev,
                          { key: String(nextRuleKey.current++), rule: { kind: "domain_suffix", pattern: "" } },
                        ])
                      }
                    >
                      <PlusIcon className="size-3" />
                      {t("Add rule")}
                    </Button>
                  </div>
                  {denyRules.length === 0 ? (
                    <p className="text-muted-foreground text-xs">{t("No deny rules — default policy applies.")}</p>
                  ) : (
                    denyRules.map((row, idx) => (
                      <div key={row.key} className="flex items-center gap-1.5">
                        <Select
                          value={normalizeEgressRuleKind(row.rule.kind)}
                          onValueChange={(v) =>
                            setDenyRules((prev) =>
                              prev.map((r, i) =>
                                i === idx ? { ...r, rule: { ...r.rule, kind: v as EgressRule["kind"] } } : r,
                              ),
                            )
                          }
                        >
                          <SelectTrigger className="h-8 w-36 text-xs">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {CANONICAL_EGRESS_RULE_KINDS.map((k) => (
                              <SelectItem key={k.value} value={k.value} className="text-xs">
                                {k.label()}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <Input
                          value={row.rule.pattern}
                          placeholder="ads.example.com"
                          onChange={(e) =>
                            setDenyRules((prev) =>
                              prev.map((r, i) =>
                                i === idx ? { ...r, rule: { ...r.rule, pattern: e.target.value } } : r,
                              ),
                            )
                          }
                          className="h-8 flex-1 font-mono text-xs"
                        />
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          aria-label={t("Remove rule")}
                          onClick={() => setDenyRules((prev) => prev.filter((_, i) => i !== idx))}
                        >
                          <Trash2Icon className="size-3.5" />
                        </Button>
                      </div>
                    ))
                  )}
                </div>
              </CollapsibleContent>
            </Collapsible>
          </form>
        </SheetBody>

        <SheetFooter className="flex-row items-center justify-end gap-2">
          <Button type="button" variant="outline" disabled={submitting} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="new-run-sheet-form" disabled={submitting}>
            {submitting ? <Loader2Icon className="animate-spin" /> : <RocketIcon />}
            {submitting ? t("Starting…") : t("Start run")}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}
