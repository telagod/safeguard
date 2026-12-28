"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import {
  AlertCircleIcon,
  ChevronDownIcon,
  Loader2Icon,
  PlusIcon,
  RocketIcon,
  SlidersHorizontalIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { parseListInput } from "@/lib/time";
import {
  type CreateRunInput,
  type DefaultsSettings,
  type EgressRule,
  isDelegatedRunResult,
  type LLMProfile,
} from "@/lib/types";
import { cn } from "@/lib/utils";

const AUTO_PROFILE = "__auto__";

interface KeyedDenyRule {
  key: string;
  rule: EgressRule;
}

export function RunLaunchCard({
  profiles,
  defaults,
  onCreated,
}: {
  profiles: LLMProfile[];
  defaults?: DefaultsSettings;
  onCreated?: () => void;
}) {
  const router = useRouter();
  const [target, setTarget] = React.useState("");
  const [objective, setObjective] = React.useState("");
  const [advancedOpen, setAdvancedOpen] = React.useState(false);

  const [selectedProfile, setSelectedProfile] = React.useState(AUTO_PROFILE);
  const [rotate, setRotate] = React.useState(true);
  const [allowPublicEgress, setAllowPublicEgress] = React.useState(false);
  const [enableIntel, setEnableIntel] = React.useState(false);

  const [maxRounds, setMaxRounds] = React.useState("");
  const [maxDurationSec, setMaxDurationSec] = React.useState("");
  const [maxTokens, setMaxTokens] = React.useState("");
  const [scopeDomains, setScopeDomains] = React.useState("");
  const [scopeCidrs, setScopeCidrs] = React.useState("");
  const nextRuleKey = React.useRef(1);
  const [denyRules, setDenyRules] = React.useState<KeyedDenyRule[]>([]);

  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState("");

  const prefilledDefaults = React.useRef(false);
  React.useEffect(() => {
    if (!defaults || prefilledDefaults.current) return;
    prefilledDefaults.current = true;
    setMaxRounds(String(defaults.max_rounds));
    setMaxDurationSec(String(defaults.max_duration_sec));
    setMaxTokens(defaults.max_tokens > 0 ? String(defaults.max_tokens) : "");
  }, [defaults]);

  function addDenyRule() {
    setDenyRules((prev) => [...prev, { key: `deny-${nextRuleKey.current++}`, rule: { kind: "domain", pattern: "" } }]);
  }

  function updateDenyRule(index: number, patch: Partial<EgressRule>) {
    setDenyRules((prev) => prev.map((row, i) => (i === index ? { ...row, rule: { ...row.rule, ...patch } } : row)));
  }

  function removeDenyRule(index: number) {
    setDenyRules((prev) => prev.filter((_, i) => i !== index));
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

    if (selectedProfile !== AUTO_PROFILE) {
      const id = Number(selectedProfile);
      if (Number.isFinite(id) && id > 0) {
        input.profile_ids = [id];
        input.rotate = rotate;
      }
    }

    const rounds = Math.trunc(Number(maxRounds));
    if (maxRounds.trim() && Number.isFinite(rounds) && rounds > 0) input.max_rounds = rounds;
    const dur = Math.trunc(Number(maxDurationSec));
    if (maxDurationSec.trim() && Number.isFinite(dur) && dur > 0) input.max_duration_sec = dur;
    const tok = Math.trunc(Number(maxTokens));
    if (maxTokens.trim() && Number.isFinite(tok) && tok > 0) input.max_tokens = tok;

    const domains = parseListInput(scopeDomains);
    if (domains.length > 0) input.scope_domains = domains;
    const cidrs = parseListInput(scopeCidrs);
    if (cidrs.length > 0) input.scope_cidrs = cidrs;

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
        onCreated?.();
        router.push("/chat");
        return;
      }
      toast.success(t("Run started for {target}", { target: res.target }));
      onCreated?.();
      router.push(`/runs/detail?id=${encodeURIComponent(res.id)}`);
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSubmitting(false);
    }
  }

  const isPinnedProfile = selectedProfile !== AUTO_PROFILE;

  return (
    <Card className="border-primary/20">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <RocketIcon className="text-primary size-4" aria-hidden="true" />
          {t("Launch autonomous run")}
        </CardTitle>
        <CardDescription>
          {t("Provide a target host or URL and optional focus areas. SafeGuard handles recon, verification, and loot.")}
        </CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={(e) => void handleSubmit(e)} className="grid gap-4">
          {error && (
            <Alert variant="destructive">
              <AlertCircleIcon />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}

          <div className="grid gap-1.5">
            <Label htmlFor="run-target">{t("Target")}</Label>
            <Input
              id="run-target"
              aria-label={t("Target")}
              value={target}
              disabled={submitting}
              placeholder={t("app.example.com or https://app.example.com")}
              onChange={(e) => {
                setTarget(e.target.value);
                setError("");
              }}
              className="h-10 font-mono text-sm"
            />
          </div>

          <div className="grid gap-1.5">
            <Label htmlFor="run-objective">{t("Objective (optional)")}</Label>
            <Textarea
              id="run-objective"
              rows={3}
              value={objective}
              disabled={submitting}
              placeholder={t("Describe what to verify, key entrypoints, or areas of concern…")}
              onChange={(e) => setObjective(e.target.value)}
            />
          </div>

          <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen} className="bg-muted/20 rounded-lg border">
            <CollapsibleTrigger asChild>
              <button
                type="button"
                className="hover:bg-muted/40 focus-visible:outline-ring flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left text-sm font-medium transition-colors focus-visible:outline-2"
              >
                <span className="flex items-center gap-2">
                  <SlidersHorizontalIcon className="text-muted-foreground size-3.5" aria-hidden="true" />
                  {t("Advanced options")}
                </span>
                <ChevronDownIcon
                  className={cn("text-muted-foreground size-4 transition-transform", advancedOpen && "rotate-180")}
                  aria-hidden="true"
                />
              </button>
            </CollapsibleTrigger>
            <CollapsibleContent className="grid gap-4 border-t px-3.5 py-3.5">
              {/* Model selection */}
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="run-model">{t("Model channel")}</Label>
                  <Select value={selectedProfile} disabled={submitting} onValueChange={setSelectedProfile}>
                    <SelectTrigger id="run-model" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={AUTO_PROFILE}>{t("Auto (active profile + failover pool)")}</SelectItem>
                      {profiles.map((p) => (
                        <SelectItem key={p.id} value={String(p.id)}>
                          {`${p.name} · ${p.model}`}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div className="bg-background flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
                  <div className="grid gap-0.5">
                    <Label
                      htmlFor="run-rotate"
                      className={cn("text-xs", !isPinnedProfile ? "text-muted-foreground" : "cursor-pointer")}
                    >
                      {t("Allow fallback to other pool profiles")}
                    </Label>
                    <p className="text-muted-foreground text-[11px]">
                      {t("Applies when a specific profile is selected above.")}
                    </p>
                  </div>
                  <Switch
                    id="run-rotate"
                    checked={rotate}
                    disabled={submitting || !isPinnedProfile}
                    onCheckedChange={setRotate}
                  />
                </div>
              </div>

              {/* Sandbox egress & intel toggles */}
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="bg-background flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
                  <div className="grid gap-0.5">
                    <Label htmlFor="run-public-egress" className="cursor-pointer text-xs">
                      {t("Allow public egress")}
                    </Label>
                    <p className="text-muted-foreground text-[11px]">
                      {t("Permit the sandbox to reach public hosts beyond scoped domains.")}
                    </p>
                  </div>
                  <Switch
                    id="run-public-egress"
                    checked={allowPublicEgress}
                    disabled={submitting}
                    onCheckedChange={setAllowPublicEgress}
                  />
                </div>

                <div className="bg-background flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
                  <div className="grid gap-0.5">
                    <Label htmlFor="run-enable-intel" className="cursor-pointer text-xs">
                      {t("Enable external intelligence")}
                    </Label>
                    <p className="text-muted-foreground text-[11px]">
                      {t("Requires web search, Shodan, or FOFA to be enabled in Settings.")}
                    </p>
                  </div>
                  <Switch
                    id="run-enable-intel"
                    checked={enableIntel}
                    disabled={submitting}
                    onCheckedChange={setEnableIntel}
                  />
                </div>
              </div>

              {/* Budgets */}
              <div className="grid gap-3 sm:grid-cols-3">
                <div className="grid gap-1.5">
                  <Label htmlFor="run-max-rounds" className="text-xs">
                    {t("Max rounds")}
                  </Label>
                  <Input
                    id="run-max-rounds"
                    type="number"
                    min={0}
                    value={maxRounds}
                    disabled={submitting}
                    placeholder={String(defaults?.max_rounds ?? 80)}
                    onChange={(e) => setMaxRounds(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="run-max-duration" className="text-xs">
                    {t("Max duration (seconds)")}
                  </Label>
                  <Input
                    id="run-max-duration"
                    type="number"
                    min={0}
                    value={maxDurationSec}
                    disabled={submitting}
                    placeholder={String(defaults?.max_duration_sec ?? 7200)}
                    onChange={(e) => setMaxDurationSec(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="run-max-tokens" className="text-xs">
                    {t("Max tokens")}
                  </Label>
                  <Input
                    id="run-max-tokens"
                    type="number"
                    min={0}
                    value={maxTokens}
                    disabled={submitting}
                    placeholder={t("Default")}
                    onChange={(e) => setMaxTokens(e.target.value)}
                  />
                </div>
              </div>

              {/* Scope */}
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="run-scope-domains" className="text-xs">
                    {t("Scope domains")}
                  </Label>
                  <Textarea
                    id="run-scope-domains"
                    rows={2}
                    value={scopeDomains}
                    disabled={submitting}
                    placeholder="app.example.com, api.example.com"
                    onChange={(e) => setScopeDomains(e.target.value)}
                    className="font-mono text-xs"
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="run-scope-cidrs" className="text-xs">
                    {t("Scope CIDRs")}
                  </Label>
                  <Textarea
                    id="run-scope-cidrs"
                    rows={2}
                    value={scopeCidrs}
                    disabled={submitting}
                    placeholder="203.0.113.0/24"
                    onChange={(e) => setScopeCidrs(e.target.value)}
                    className="font-mono text-xs"
                  />
                </div>
              </div>

              {/* Deny rules */}
              <div className="grid gap-2">
                <div className="flex items-center justify-between gap-2">
                  <Label className="text-xs">{t("Deny rules")}</Label>
                  <Button type="button" size="xs" variant="outline" disabled={submitting} onClick={addDenyRule}>
                    <PlusIcon className="size-3" aria-hidden="true" />
                    {t("Add deny rule")}
                  </Button>
                </div>
                {denyRules.length === 0 ? (
                  <p className="text-muted-foreground text-xs">{t("No egress deny rules added.")}</p>
                ) : (
                  <div className="grid gap-2">
                    {denyRules.map((row, idx) => (
                      <div key={row.key} className="grid grid-cols-[110px_minmax(0,1fr)_auto] items-center gap-2">
                        <Select
                          value={row.rule.kind}
                          disabled={submitting}
                          onValueChange={(v) => updateDenyRule(idx, { kind: v as EgressRule["kind"] })}
                        >
                          <SelectTrigger aria-label={t("Deny rule kind")} className="w-full text-xs">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            <SelectItem value="domain">domain</SelectItem>
                            <SelectItem value="cidr">cidr</SelectItem>
                            <SelectItem value="ip">ip</SelectItem>
                          </SelectContent>
                        </Select>
                        <Input
                          value={row.rule.pattern}
                          disabled={submitting}
                          placeholder={
                            { domain: "billing.example.com", cidr: "10.0.0.0/8", ip: "198.51.100.10" }[row.rule.kind]
                          }
                          aria-label={t("Deny rule pattern")}
                          onChange={(e) => updateDenyRule(idx, { pattern: e.target.value })}
                          className="font-mono text-xs"
                        />
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          disabled={submitting}
                          aria-label={t("Remove deny rule")}
                          onClick={() => removeDenyRule(idx)}
                          className="text-muted-foreground hover:text-destructive"
                        >
                          <Trash2Icon className="size-3.5" />
                        </Button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </CollapsibleContent>
          </Collapsible>

          <div className="flex flex-wrap items-center justify-end gap-2">
            <Button type="submit" size="lg" disabled={submitting} className="w-full sm:w-auto">
              {submitting ? <Loader2Icon className="animate-spin" /> : <RocketIcon />}
              {submitting ? t("Starting…") : t("Start run")}
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
