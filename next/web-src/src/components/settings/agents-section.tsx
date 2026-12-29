"use client";

import * as React from "react";

import { AlertCircleIcon, BotIcon, Loader2Icon, SaveIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AgentsSettings, LLMProfile } from "@/lib/types";

const DEFAULT_AGENTS: AgentsSettings = {
  autonomy_mode: "full_auto",
  chat_profile_id: 0,
  supervisor_profile_id: 0,
  auto_launch_enabled: true,
  strict_supervisor_dispatch: false,
  daily_token_budget: 0,
  auto_approve_max_concurrent_runs: 3,
  auto_approve_max_budget_tokens: 500000,
  supervisor_auto_reply: true,
  soul_overrides: "",
  bot_max_steps: 40,
  bot_turn_timeout_sec: 900,
};

export function AgentsSection({
  agents,
  profiles,
  onSaved,
}: {
  agents?: AgentsSettings;
  profiles: LLMProfile[];
  onSaved: () => Promise<void>;
}) {
  const initial = agents ?? DEFAULT_AGENTS;
  const [chatProfileId, setChatProfileId] = React.useState(String(initial.chat_profile_id));
  const [supervisorProfileId, setSupervisorProfileId] = React.useState(String(initial.supervisor_profile_id));
  const [autoLaunch, setAutoLaunch] = React.useState(initial.auto_launch_enabled);
  const [strictDispatch, setStrictDispatch] = React.useState(initial.strict_supervisor_dispatch);
  const [autonomyMode, setAutonomyMode] = React.useState(initial.autonomy_mode || "full_auto");
  const [maxConc, setMaxConc] = React.useState(String(initial.auto_approve_max_concurrent_runs));
  const [maxBudgetTokens, setMaxBudgetTokens] = React.useState(String(initial.auto_approve_max_budget_tokens));
  const [dailyBudget, setDailyBudget] = React.useState(String(initial.daily_token_budget));
  const [botMaxSteps, setBotMaxSteps] = React.useState(String(initial.bot_max_steps));
  const [botTurnTimeout, setBotTurnTimeout] = React.useState(String(initial.bot_turn_timeout_sec));
  const [autoReply, setAutoReply] = React.useState(initial.supervisor_auto_reply);
  const [soulOverrides, setSoulOverrides] = React.useState(initial.soul_overrides);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");

  const lastKeyRef = React.useRef("");
  React.useEffect(() => {
    const cur = agents ?? DEFAULT_AGENTS;
    const key = JSON.stringify(cur);
    if (key === lastKeyRef.current) return;
    lastKeyRef.current = key;
    setChatProfileId(String(cur.chat_profile_id));
    setSupervisorProfileId(String(cur.supervisor_profile_id));
    setAutoLaunch(cur.auto_launch_enabled);
    setStrictDispatch(cur.strict_supervisor_dispatch);
    setAutonomyMode(cur.autonomy_mode || "full_auto");
    setMaxConc(String(cur.auto_approve_max_concurrent_runs));
    setMaxBudgetTokens(String(cur.auto_approve_max_budget_tokens));
    setDailyBudget(String(cur.daily_token_budget));
    setBotMaxSteps(String(cur.bot_max_steps));
    setBotTurnTimeout(String(cur.bot_turn_timeout_sec));
    setAutoReply(cur.supervisor_auto_reply);
    setSoulOverrides(cur.soul_overrides);
  }, [agents]);

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    const conc = Math.trunc(Number(maxConc));
    const budgetTok = Math.trunc(Number(maxBudgetTokens));
    const dailyTok = Math.trunc(Number(dailyBudget));

    if (!Number.isFinite(conc) || conc < 1 || conc > 32) {
      setError(t("Auto-approve max concurrent runs must be between 1 and 32"));
      return;
    }
    if (!Number.isFinite(budgetTok) || budgetTok < 0) {
      setError(t("Auto-approve token budget must be 0 or greater"));
      return;
    }
    if (!Number.isFinite(dailyTok) || dailyTok < 0) {
      setError(t("Daily token budget must be 0 or greater"));
      return;
    }
    const steps = Math.trunc(Number(botMaxSteps));
    const turnTimeout = Math.trunc(Number(botTurnTimeout));
    if (!Number.isFinite(steps) || steps < 1 || steps > 200) {
      setError(t("Bot max steps must be between 1 and 200"));
      return;
    }
    if (!Number.isFinite(turnTimeout) || turnTimeout < 30 || turnTimeout > 86400) {
      setError(t("Bot turn timeout must be between 30 and 86400 seconds"));
      return;
    }

    setSaving(true);
    setError("");
    try {
      await api.putSettings({
        agents: {
          chat_profile_id: Number(chatProfileId) || 0,
          supervisor_profile_id: Number(supervisorProfileId) || 0,
          auto_launch_enabled: autoLaunch,
          autonomy_mode: autonomyMode,
          strict_supervisor_dispatch: strictDispatch,
          auto_approve_max_concurrent_runs: conc,
          auto_approve_max_budget_tokens: budgetTok,
          daily_token_budget: dailyTok,
          supervisor_auto_reply: autoReply,
          soul_overrides: soulOverrides,
          bot_max_steps: steps,
          bot_turn_timeout_sec: turnTimeout,
        },
      });
      toast.success(t("Bot & scheduling settings saved"));
      await onSaved();
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="grid gap-4">
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <BotIcon className="text-primary size-4" aria-hidden="true" />
            {t("Bots & Scheduling")}
          </CardTitle>
          <CardDescription>
            {t("Configure default Bot model profiles, autonomous scheduling thresholds, and global Bot preferences.")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form noValidate onSubmit={(e) => void handleSave(e)} className="grid gap-4">
            {error && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}

            {/* Model channel bindings */}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="agents-chat-profile">{t("Default chat Bot model profile")}</Label>
                <Select value={chatProfileId} disabled={saving} onValueChange={setChatProfileId}>
                  <SelectTrigger id="agents-chat-profile" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="0">{t("Follow default / active profile")}</SelectItem>
                    {profiles.map((p) => (
                      <SelectItem key={p.id} value={String(p.id)}>
                        {`${p.name} · ${p.model}`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="grid gap-1.5">
                <Label htmlFor="agents-supervisor-profile">{t("Chief Bot model profile (when unset)")}</Label>
                <Select value={supervisorProfileId} disabled={saving} onValueChange={setSupervisorProfileId}>
                  <SelectTrigger id="agents-supervisor-profile" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="0">{t("Follow default / active profile")}</SelectItem>
                    {profiles.map((p) => (
                      <SelectItem key={p.id} value={String(p.id)}>
                        {`${p.name} · ${p.model}`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            {/* Autonomy mode */}
            <div className="grid gap-1.5">
              <Label htmlFor="agents-autonomy-mode">{t("Autonomy mode")}</Label>
              <Select value={autonomyMode} disabled={saving} onValueChange={setAutonomyMode}>
                <SelectTrigger id="agents-autonomy-mode" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="full_auto">
                    {t("Full auto (no human approval; observable activity feed)")}
                  </SelectItem>
                  <SelectItem value="supervised">
                    {t("Supervised (approval cards for over-threshold actions)")}
                  </SelectItem>
                </SelectContent>
              </Select>
              <p className="text-muted-foreground text-xs">
                {t(
                  "Full auto lets Bots create Bots and launch runs immediately; every action is streamed to the activity feed.",
                )}
              </p>
            </div>

            {/* Dispatch toggles */}
            <div className="grid gap-2.5">
              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="agents-auto-launch" className="cursor-pointer text-sm">
                    {t("Allow autonomous run launch")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t("Permit Bots to launch runs automatically within concurrency and token thresholds.")}
                  </p>
                </div>
                <Switch
                  id="agents-auto-launch"
                  checked={autoLaunch}
                  disabled={saving}
                  onCheckedChange={setAutoLaunch}
                />
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="agents-strict-dispatch" className="cursor-pointer text-sm">
                    {t("Strict Bot dispatch")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "Route manual run launches from Home and Runs through the Chief Bot for review before starting.",
                    )}
                  </p>
                </div>
                <Switch
                  id="agents-strict-dispatch"
                  checked={strictDispatch}
                  disabled={saving}
                  onCheckedChange={setStrictDispatch}
                />
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="agents-auto-reply" className="cursor-pointer text-sm">
                    {t("Bot chat reports")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t("Automatically post progress summaries and approval prompts into each Bot conversation.")}
                  </p>
                </div>
                <Switch id="agents-auto-reply" checked={autoReply} disabled={saving} onCheckedChange={setAutoReply} />
              </div>
            </div>

            {/* Numeric thresholds */}
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="grid gap-1.5">
                <Label htmlFor="agents-max-conc">{t("Auto-approve max concurrent")}</Label>
                <Input
                  id="agents-max-conc"
                  type="number"
                  min={1}
                  max={32}
                  value={maxConc}
                  disabled={saving}
                  onChange={(e) => setMaxConc(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("1–32 runs")}</p>
              </div>

              <div className="grid gap-1.5">
                <Label htmlFor="agents-max-budget">{t("Auto-approve token cap")}</Label>
                <Input
                  id="agents-max-budget"
                  type="number"
                  min={0}
                  value={maxBudgetTokens}
                  disabled={saving}
                  onChange={(e) => setMaxBudgetTokens(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = no auto-approve cap")}</p>
              </div>

              <div className="grid gap-1.5">
                <Label htmlFor="agents-daily-budget">{t("Daily token budget")}</Label>
                <Input
                  id="agents-daily-budget"
                  type="number"
                  min={0}
                  value={dailyBudget}
                  disabled={saving}
                  onChange={(e) => setDailyBudget(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = unlimited")}</p>
              </div>
            </div>

            {/* Bot turn depth */}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="agents-bot-max-steps">{t("Bot turn max steps")}</Label>
                <Input
                  id="agents-bot-max-steps"
                  type="number"
                  min={1}
                  max={200}
                  value={botMaxSteps}
                  disabled={saving}
                  onChange={(e) => setBotMaxSteps(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("1–200 tool steps per Bot turn")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="agents-bot-turn-timeout">{t("Bot turn timeout (seconds)")}</Label>
                <Input
                  id="agents-bot-turn-timeout"
                  type="number"
                  min={30}
                  max={86400}
                  value={botTurnTimeout}
                  disabled={saving}
                  onChange={(e) => setBotTurnTimeout(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("30–86400s per Bot turn")}</p>
              </div>
            </div>

            {/* Soul overrides + non-overridable safety floor */}
            <div className="grid gap-3 lg:grid-cols-[minmax(0,1fr)_280px]">
              <div className="grid gap-1.5">
                <Label htmlFor="agents-soul-overrides">{t("Additional preferences (soul overrides)")}</Label>
                <Textarea
                  id="agents-soul-overrides"
                  rows={5}
                  value={soulOverrides}
                  disabled={saving}
                  placeholder={t("e.g. Prioritize authentication and API authorization checks; summarize in Chinese.")}
                  onChange={(e) => setSoulOverrides(e.target.value)}
                />
              </div>

              <div className="bg-muted/30 flex flex-col gap-2 rounded-lg border p-3 text-xs">
                <div className="flex items-center gap-1.5 font-semibold">
                  <ShieldAlertIcon className="size-3.5 shrink-0 text-amber-500" aria-hidden="true" />
                  <span>{t("Non-overridable safety floor")}</span>
                </div>
                <ul className="text-muted-foreground list-disc space-y-1.5 pl-4 leading-relaxed">
                  <li>{t("Strict sandbox runner isolation cannot be bypassed.")}</li>
                  <li>{t("Stored credentials and secrets are never disclosed.")}</li>
                  <li>{t("Public egress or over-budget launches always require owner approval.")}</li>
                </ul>
              </div>
            </div>

            <div>
              <Button type="submit" disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {saving ? t("Saving…") : t("Save")}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
