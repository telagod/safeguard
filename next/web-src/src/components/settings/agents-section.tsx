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
  auto_approve_max_concurrent_runs: 0,
  supervisor_auto_reply: true,
  soul_overrides: "",
  bot_max_steps: 0,
  bot_turn_timeout_sec: 0,
  patrol_minutes: 5,
  patrol_stale_minutes: 30,
  patrol_backoff_minutes: 60,
  patrol_backoff_cap_minutes: 480,
  knowledge_retrieval: true,
  auto_model_select: false,
  stagnation_no_progress_min: 45,
  stagnation_hard_exit_min: 120,
  stagnation_nudge_min: 10,
  sandbox_stall_timeouts: 6,
  sandbox_stall_window_min: 30,
  sandbox_error_burst: 8,
};

function parseNonNegInt(raw: string): number {
  const trimmed = raw.trim();
  if (trimmed === "") return 0;
  const n = Number(trimmed);
  if (!Number.isFinite(n) || !Number.isInteger(n)) return Number.NaN;
  return n;
}

export function AgentsSection({
  agents,
  profiles,
  onSaved,
}: {
  agents?: AgentsSettings;
  profiles: LLMProfile[];
  onSaved: () => Promise<void>;
}) {
  const initial = { ...DEFAULT_AGENTS, ...agents };
  const [chatProfileId, setChatProfileId] = React.useState(String(initial.chat_profile_id));
  const [supervisorProfileId, setSupervisorProfileId] = React.useState(String(initial.supervisor_profile_id));
  const [strictDispatch, setStrictDispatch] = React.useState(initial.strict_supervisor_dispatch);
  const [autonomyMode, setAutonomyMode] = React.useState(initial.autonomy_mode || "full_auto");
  const [botMaxSteps, setBotMaxSteps] = React.useState(String(initial.bot_max_steps));
  const [botTurnTimeout, setBotTurnTimeout] = React.useState(String(initial.bot_turn_timeout_sec));
  const [patrolMinutes, setPatrolMinutes] = React.useState(String(initial.patrol_minutes));
  const [patrolStale, setPatrolStale] = React.useState(String(initial.patrol_stale_minutes));
  const [patrolBackoff, setPatrolBackoff] = React.useState(String(initial.patrol_backoff_minutes));
  const [patrolBackoffCap, setPatrolBackoffCap] = React.useState(String(initial.patrol_backoff_cap_minutes));
  const [stagnationNoProgress, setStagnationNoProgress] = React.useState(
    String(initial.stagnation_no_progress_min ?? 45),
  );
  const [stagnationHardExit, setStagnationHardExit] = React.useState(String(initial.stagnation_hard_exit_min ?? 120));
  const [stagnationNudge, setStagnationNudge] = React.useState(String(initial.stagnation_nudge_min ?? 10));
  const [sandboxStallTimeouts, setSandboxStallTimeouts] = React.useState(String(initial.sandbox_stall_timeouts ?? 6));
  const [sandboxStallWindow, setSandboxStallWindow] = React.useState(String(initial.sandbox_stall_window_min ?? 30));
  const [sandboxErrorBurst, setSandboxErrorBurst] = React.useState(String(initial.sandbox_error_burst ?? 8));
  const [knowledgeRetrieval, setKnowledgeRetrieval] = React.useState(initial.knowledge_retrieval);
  const [autoModelSelect, setAutoModelSelect] = React.useState(initial.auto_model_select);
  const [soulOverrides, setSoulOverrides] = React.useState(initial.soul_overrides);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");

  const lastKeyRef = React.useRef("");
  React.useEffect(() => {
    const cur = { ...DEFAULT_AGENTS, ...agents };
    const key = JSON.stringify(cur);
    if (key === lastKeyRef.current) return;
    lastKeyRef.current = key;
    setChatProfileId(String(cur.chat_profile_id));
    setSupervisorProfileId(String(cur.supervisor_profile_id));
    setStrictDispatch(cur.strict_supervisor_dispatch);
    setAutonomyMode(cur.autonomy_mode || "full_auto");
    setBotMaxSteps(String(cur.bot_max_steps));
    setBotTurnTimeout(String(cur.bot_turn_timeout_sec));
    setPatrolMinutes(String(cur.patrol_minutes));
    setPatrolStale(String(cur.patrol_stale_minutes));
    setPatrolBackoff(String(cur.patrol_backoff_minutes));
    setPatrolBackoffCap(String(cur.patrol_backoff_cap_minutes));
    setStagnationNoProgress(String(cur.stagnation_no_progress_min ?? 45));
    setStagnationHardExit(String(cur.stagnation_hard_exit_min ?? 120));
    setStagnationNudge(String(cur.stagnation_nudge_min ?? 10));
    setSandboxStallTimeouts(String(cur.sandbox_stall_timeouts ?? 6));
    setSandboxStallWindow(String(cur.sandbox_stall_window_min ?? 30));
    setSandboxErrorBurst(String(cur.sandbox_error_burst ?? 8));
    setKnowledgeRetrieval(cur.knowledge_retrieval);
    setAutoModelSelect(cur.auto_model_select);
    setSoulOverrides(cur.soul_overrides);
  }, [agents]);

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    const steps = parseNonNegInt(botMaxSteps);
    const turnTimeout = parseNonNegInt(botTurnTimeout);
    if (Number.isNaN(steps) || steps < 0 || steps > 10000) {
      setError(t("Bot max steps must be 0 (unlimited) or between 1 and 10000"));
      return;
    }
    if (Number.isNaN(turnTimeout) || (turnTimeout !== 0 && (turnTimeout < 30 || turnTimeout > 604800))) {
      setError(t("Bot turn timeout must be 0 (unlimited) or between 30 and 604800 seconds"));
      return;
    }
    const patrol = parseNonNegInt(patrolMinutes);
    const stale = parseNonNegInt(patrolStale);
    const backoff = parseNonNegInt(patrolBackoff);
    const backoffCap = parseNonNegInt(patrolBackoffCap);
    if (Number.isNaN(patrol) || patrol < 1 || patrol > 1440) {
      setError(t("Patrol interval must be between 1 and 1440 minutes"));
      return;
    }
    if (Number.isNaN(stale) || stale < 5 || stale > 43200) {
      setError(t("Patrol stale threshold must be between 5 and 43200 minutes"));
      return;
    }
    if (Number.isNaN(backoff) || backoff < 0 || backoff > 43200) {
      setError(t("Patrol backoff must be 0 (default) or between 1 and 43200 minutes"));
      return;
    }
    if (Number.isNaN(backoffCap) || backoffCap < 0 || backoffCap > 43200) {
      setError(t("Patrol backoff cap must be 0 (default) or between 1 and 43200 minutes"));
      return;
    }

    const noProg = parseNonNegInt(stagnationNoProgress);
    const hardExit = parseNonNegInt(stagnationHardExit);
    const nudge = parseNonNegInt(stagnationNudge);
    const stallTimeouts = parseNonNegInt(sandboxStallTimeouts);
    const stallWindow = parseNonNegInt(sandboxStallWindow);
    const errorBurst = parseNonNegInt(sandboxErrorBurst);
    if ([noProg, hardExit, nudge, stallTimeouts, stallWindow, errorBurst].some((v) => Number.isNaN(v) || v < 0)) {
      setError(t("Watchdog thresholds must be 0 (built-in default) or a positive integer"));
      return;
    }

    setSaving(true);
    setError("");
    try {
      await api.putSettings({
        agents: {
          chat_profile_id: Number(chatProfileId) || 0,
          supervisor_profile_id: Number(supervisorProfileId) || 0,
          autonomy_mode: autonomyMode,
          strict_supervisor_dispatch: strictDispatch,
          soul_overrides: soulOverrides,
          bot_max_steps: steps,
          bot_turn_timeout_sec: turnTimeout,
          patrol_minutes: patrol,
          patrol_stale_minutes: stale,
          patrol_backoff_minutes: backoff,
          patrol_backoff_cap_minutes: backoffCap,
          stagnation_no_progress_min: noProg,
          stagnation_hard_exit_min: hardExit,
          stagnation_nudge_min: nudge,
          sandbox_stall_timeouts: stallTimeouts,
          sandbox_stall_window_min: stallWindow,
          sandbox_error_burst: errorBurst,
          knowledge_retrieval: knowledgeRetrieval,
          auto_model_select: autoModelSelect,
        },
      } as unknown as Record<string, unknown>);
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
              <Select value="full_auto" disabled onValueChange={setAutonomyMode}>
                <SelectTrigger id="agents-autonomy-mode" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="full_auto">
                    {t("Full auto (no human approval; observable activity feed)")}
                  </SelectItem>
                </SelectContent>
              </Select>
              <p className="text-muted-foreground text-xs">
                {t(
                  "Full auto lets Bots create Bots and launch runs immediately; every action is streamed to the activity feed.",
                )}
              </p>
            </div>

            {/* Dispatch toggle */}
            <div className="grid gap-2.5">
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
            </div>

            {/* Bot turn depth */}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="agents-bot-max-steps">{t("Bot turn max steps")}</Label>
                <Input
                  id="agents-bot-max-steps"
                  type="number"
                  min={0}
                  max={10000}
                  value={botMaxSteps}
                  disabled={saving}
                  onChange={(e) => setBotMaxSteps(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">
                  {t("0 = unlimited, or 1–10000 tool steps per Bot turn")}
                </p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="agents-bot-turn-timeout">{t("Bot turn timeout (seconds)")}</Label>
                <Input
                  id="agents-bot-turn-timeout"
                  type="number"
                  min={0}
                  max={604800}
                  value={botTurnTimeout}
                  disabled={saving}
                  onChange={(e) => setBotTurnTimeout(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = unlimited, or 30–604800s per Bot turn")}</p>
              </div>
            </div>

            {/* Patrol schedule */}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="agents-patrol-minutes">{t("Stale-item patrol interval (minutes)")}</Label>
                <Input
                  id="agents-patrol-minutes"
                  type="number"
                  min={1}
                  max={1440}
                  value={patrolMinutes}
                  disabled={saving}
                  onChange={(e) => setPatrolMinutes(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("1–1440 minutes")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="agents-patrol-stale">{t("Patrol idle threshold (minutes)")}</Label>
                <Input
                  id="agents-patrol-stale"
                  type="number"
                  min={5}
                  max={43200}
                  value={patrolStale}
                  disabled={saving}
                  onChange={(e) => setPatrolStale(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("5–43200 minutes without activity")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="agents-patrol-backoff">{t("Patrol backoff (minutes)")}</Label>
                <Input
                  id="agents-patrol-backoff"
                  type="number"
                  min={0}
                  max={43200}
                  value={patrolBackoff}
                  disabled={saving}
                  onChange={(e) => setPatrolBackoff(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = built-in default (60 min)")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="agents-patrol-backoff-cap">{t("Patrol backoff cap (minutes)")}</Label>
                <Input
                  id="agents-patrol-backoff-cap"
                  type="number"
                  min={0}
                  max={43200}
                  value={patrolBackoffCap}
                  disabled={saving}
                  onChange={(e) => setPatrolBackoffCap(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = built-in default (480 min)")}</p>
              </div>
            </div>

            {/* Watchdog (graceful exit on stagnation / sandbox stall) */}
            <div className="grid gap-3 rounded-lg border p-3.5">
              <div className="grid gap-0.5">
                <h3 className="text-sm font-medium">{t("Watchdog (stagnation / sandbox stall graceful exit)")}</h3>
                <p className="text-muted-foreground text-xs">
                  {t("0 = use built-in defaults (45 / 120 / 10 min; 6 timeouts / 30 min window / 8 error burst).")}
                </p>
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <div className="grid gap-1.5">
                  <Label htmlFor="agents-stag-no-prog">{t("No-progress threshold (min)")}</Label>
                  <Input
                    id="agents-stag-no-prog"
                    type="number"
                    min={0}
                    value={stagnationNoProgress}
                    disabled={saving}
                    onChange={(e) => setStagnationNoProgress(e.target.value)}
                  />
                  <p className="text-muted-foreground text-[11px]">{t("0 = default (45 min)")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="agents-stag-hard-exit">{t("Hard exit threshold (min)")}</Label>
                  <Input
                    id="agents-stag-hard-exit"
                    type="number"
                    min={0}
                    value={stagnationHardExit}
                    disabled={saving}
                    onChange={(e) => setStagnationHardExit(e.target.value)}
                  />
                  <p className="text-muted-foreground text-[11px]">{t("0 = default (120 min)")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="agents-stag-nudge">{t("Nudge interval (min)")}</Label>
                  <Input
                    id="agents-stag-nudge"
                    type="number"
                    min={0}
                    value={stagnationNudge}
                    disabled={saving}
                    onChange={(e) => setStagnationNudge(e.target.value)}
                  />
                  <p className="text-muted-foreground text-[11px]">{t("0 = default (10 min)")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="agents-sandbox-timeouts">{t("Sandbox stall timeouts")}</Label>
                  <Input
                    id="agents-sandbox-timeouts"
                    type="number"
                    min={0}
                    value={sandboxStallTimeouts}
                    disabled={saving}
                    onChange={(e) => setSandboxStallTimeouts(e.target.value)}
                  />
                  <p className="text-muted-foreground text-[11px]">{t("0 = default (6)")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="agents-sandbox-window">{t("Sandbox stall window (min)")}</Label>
                  <Input
                    id="agents-sandbox-window"
                    type="number"
                    min={0}
                    value={sandboxStallWindow}
                    disabled={saving}
                    onChange={(e) => setSandboxStallWindow(e.target.value)}
                  />
                  <p className="text-muted-foreground text-[11px]">{t("0 = default (30 min)")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="agents-sandbox-burst">{t("Sandbox error burst")}</Label>
                  <Input
                    id="agents-sandbox-burst"
                    type="number"
                    min={0}
                    value={sandboxErrorBurst}
                    disabled={saving}
                    onChange={(e) => setSandboxErrorBurst(e.target.value)}
                  />
                  <p className="text-muted-foreground text-[11px]">{t("0 = default (8)")}</p>
                </div>
              </div>
            </div>

            <div className="grid gap-2.5">
              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="agents-knowledge" className="cursor-pointer text-sm">
                    {t("Cross-bot knowledge retrieval")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t("Let Bots search every Bot's long-term memory and merged findings before re-investigating.")}
                  </p>
                </div>
                <Switch
                  id="agents-knowledge"
                  checked={knowledgeRetrieval}
                  disabled={saving}
                  onCheckedChange={setKnowledgeRetrieval}
                />
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="agents-auto-model" className="cursor-pointer text-sm">
                    {t("Auto-select model by history")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "Pick the best-performing model profile from each Bot's call history instead of the static default.",
                    )}
                  </p>
                </div>
                <Switch
                  id="agents-auto-model"
                  checked={autoModelSelect}
                  disabled={saving}
                  onCheckedChange={setAutoModelSelect}
                />
              </div>
            </div>

            {/* Soul overrides + non-overridable safety floor */}
            <div className="grid min-w-0 gap-3 lg:grid-cols-3">
              <div className="grid min-w-0 gap-1.5 lg:col-span-2">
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
                  <li>
                    {t(
                      "Discovered target credentials are shown in full plaintext in UI and Bot chats; only platform LLM channel API keys show a hint.",
                    )}
                  </li>
                  <li>
                    {t(
                      "Platform enforces full auto (full_auto) with no approval cards; only non-disableable compliance blocklist and sandbox isolation remain.",
                    )}
                  </li>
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
