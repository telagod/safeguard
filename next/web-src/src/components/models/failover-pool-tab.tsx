"use client";

import * as React from "react";

import { AlertCircleIcon, Loader2Icon, RotateCcwIcon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { type ColumnDef, ResponsiveDataTable } from "@/components/data/responsive-data-table";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { FormGrid } from "@/components/ui/form-grid";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { toneClasses } from "@/lib/status";
import { formatCooldown, formatRelativeTime } from "@/lib/time";
import type { LLMPoolMember, LLMPoolStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

function PoolStateBadge({ member }: { member: LLMPoolMember }) {
  if (member.state === "tripped") {
    return (
      <span className={cn("inline-flex rounded-md border px-2 py-0.5 text-xs font-medium", toneClasses.red)}>
        {t("Tripped")}
      </span>
    );
  }
  if (member.state === "degraded") {
    return (
      <span className={cn("inline-flex rounded-md border px-2 py-0.5 text-xs font-medium", toneClasses.amber)}>
        {t("Degraded")}
      </span>
    );
  }
  return (
    <span className={cn("inline-flex rounded-md border px-2 py-0.5 text-xs font-medium", toneClasses.green)}>
      {t("OK")}
    </span>
  );
}

type IndexedPoolMember = LLMPoolMember & { _index: number };

export function FailoverPoolTab({ pool, onRefresh }: { pool?: LLMPoolStatus; onRefresh: () => Promise<void> }) {
  const [enabled, setEnabled] = React.useState(pool?.enabled ?? true);
  const [bindFallback, setBindFallback] = React.useState(pool?.bind_fallback ?? false);
  const [breakerAfter, setBreakerAfter] = React.useState(String(pool?.breaker_after ?? 3));
  const [cooldownSec, setCooldownSec] = React.useState(String(pool?.cooldown_sec ?? 0));
  const [dirty, setDirty] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");
  const [resettingId, setResettingId] = React.useState<number | "all" | null>(null);

  React.useEffect(() => {
    if (!pool || dirty) return;
    setEnabled(pool.enabled);
    setBindFallback(pool.bind_fallback);
    setBreakerAfter(String(pool.breaker_after));
    setCooldownSec(String(pool.cooldown_sec));
  }, [pool, dirty]);

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    const breaker = Math.trunc(Number(breakerAfter));
    const cooldown = Math.trunc(Number(cooldownSec));
    if (!Number.isFinite(breaker) || breaker < 1 || breaker > 20) {
      setError(t("Breaker threshold must be between 1 and 20"));
      return;
    }
    if (!Number.isFinite(cooldown) || cooldown < 0 || cooldown > 86400) {
      setError(t("Cooldown must be between 0 and 86400 seconds"));
      return;
    }
    setSaving(true);
    setError("");
    try {
      await api.putSettings({
        llm_pool: {
          enabled,
          bind_fallback: bindFallback,
          breaker_after: breaker,
          cooldown_sec: cooldown,
        },
      });
      setDirty(false);
      toast.success(t("Failover pool settings saved"));
      await onRefresh();
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  const handleReset = React.useCallback(
    async (id?: number) => {
      setResettingId(id ?? "all");
      try {
        await api.resetLLMPool(id);
        toast.success(id ? t("Profile breaker reset") : t("All breakers reset"));
        await onRefresh();
      } catch (err) {
        toast.error((err as Error).message);
      } finally {
        setResettingId(null);
      }
    },
    [onRefresh],
  );

  const indexedChain = React.useMemo<IndexedPoolMember[]>(
    () => (pool?.chain ?? []).map((m, idx) => ({ ...m, _index: idx + 1 })),
    [pool?.chain],
  );

  const columns = React.useMemo<ColumnDef<IndexedPoolMember>[]>(
    () => [
      {
        key: "index",
        header: "#",
        mobile: "hidden",
        className: "text-muted-foreground font-mono text-xs",
        render: (m) => m._index,
      },
      {
        key: "name",
        header: t("Name"),
        mobile: "primary",
        className: "font-medium",
        render: (m) => (
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span className="text-muted-foreground font-mono text-xs lg:hidden">#{m._index}</span>
            <span className="font-medium break-words">{m.name}</span>
            <PoolStateBadge member={m} />
          </div>
        ),
      },
      {
        key: "model",
        header: t("Model"),
        mobile: "secondary",
        className: "font-mono text-xs break-all",
        render: (m) => m.model,
      },
      {
        key: "format",
        header: t("Format"),
        mobile: "meta",
        render: (m) => (
          <Badge variant="secondary" className="font-mono text-[11px]">
            {m.format}
          </Badge>
        ),
      },
      {
        key: "priority",
        header: t("Priority"),
        mobile: "meta",
        className: "font-mono text-xs",
        render: (m) => m.priority,
      },
      {
        key: "status",
        header: t("Status"),
        mobile: "secondary",
        render: (m) => (
          <div className="flex flex-wrap gap-1">
            {m.active && <Badge variant="default">{t("Active")}</Badge>}
            {m.excluded && <Badge variant="outline">{t("Excluded")}</Badge>}
            {!m.enabled && <Badge variant="outline">{t("Disabled")}</Badge>}
            {!m.active && !m.excluded && m.enabled && <span className="text-muted-foreground text-xs">—</span>}
          </div>
        ),
      },
      {
        key: "state",
        header: t("State"),
        mobile: "hidden",
        render: (m) => <PoolStateBadge member={m} />,
      },
      {
        key: "fails",
        header: t("Fails / Trips"),
        mobile: "meta",
        className: "font-mono text-xs tabular-nums",
        render: (m) => `${m.fails} / ${m.trips}`,
      },
      {
        key: "error",
        header: t("Last error / Cooldown"),
        mobile: "secondary",
        className: "max-w-xs text-xs",
        render: (m) => (
          <div className="grid gap-0.5">
            {m.cooldown_secs > 0 && (
              <span className="text-destructive font-mono">
                {t("Cooldown: {cooldown}", { cooldown: formatCooldown(m.cooldown_secs) })}
              </span>
            )}
            {m.last_error && (
              <span className="text-muted-foreground truncate" title={m.last_error}>
                {m.last_error}
              </span>
            )}
            {m.last_at && <span className="text-muted-foreground text-[11px]">{formatRelativeTime(m.last_at)}</span>}
            {!m.cooldown_secs && !m.last_error && !m.last_at && <span className="text-muted-foreground">—</span>}
          </div>
        ),
      },
    ],
    [],
  );

  return (
    <div className="grid min-w-0 gap-4">
      <div className="bg-muted/30 text-muted-foreground rounded-lg border p-3.5 text-xs leading-relaxed">
        {t(
          "Chain order starts with the active profile, followed by enabled non-excluded profiles sorted by descending priority. Deterministic failures trip the circuit breaker immediately; transient failures trip after the threshold with stepped cooldowns (1m / 5m / 30m). Content refusals never trip the breaker. If every profile is cooling down, new runs wait in the queue.",
        )}
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{t("Pool settings")}</CardTitle>
          <CardDescription>
            {t("Control automatic failover and circuit breaker thresholds across model profiles.")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={(e) => void handleSave(e)} className="grid gap-4">
            {error && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}

            <FormGrid cols={2}>
              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid min-w-0 gap-0.5">
                  <Label htmlFor="pool-enabled" className="cursor-pointer">
                    {t("Enable failover pool")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t("Automatically switch to healthy backup profiles on upstream failures.")}
                  </p>
                </div>
                <Switch
                  id="pool-enabled"
                  checked={enabled}
                  disabled={saving}
                  onCheckedChange={(v) => {
                    setEnabled(v);
                    setDirty(true);
                  }}
                />
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid min-w-0 gap-0.5">
                  <Label htmlFor="pool-bind-fallback" className="cursor-pointer">
                    {t("Allow fallback for pinned runs")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t("When a run explicitly selects a profile, allow falling back to other pool members on failure.")}
                  </p>
                </div>
                <Switch
                  id="pool-bind-fallback"
                  checked={bindFallback}
                  disabled={saving}
                  onCheckedChange={(v) => {
                    setBindFallback(v);
                    setDirty(true);
                  }}
                />
              </div>
            </FormGrid>

            <FormGrid cols={2}>
              <div className="grid gap-1.5">
                <Label htmlFor="pool-breaker-after">{t("Breaker threshold (failures)")}</Label>
                <Input
                  id="pool-breaker-after"
                  type="number"
                  min={1}
                  max={20}
                  value={breakerAfter}
                  disabled={saving}
                  onChange={(e) => {
                    setBreakerAfter(e.target.value);
                    setDirty(true);
                  }}
                />
                <p className="text-muted-foreground text-xs">
                  {t("1–20 consecutive transient failures before tripping.")}
                </p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="pool-cooldown-sec">{t("Cooldown override (seconds)")}</Label>
                <Input
                  id="pool-cooldown-sec"
                  type="number"
                  min={0}
                  max={86400}
                  value={cooldownSec}
                  disabled={saving}
                  onChange={(e) => {
                    setCooldownSec(e.target.value);
                    setDirty(true);
                  }}
                />
                <p className="text-muted-foreground text-xs">
                  {t("0 = stepped cooldown (1m / 5m / 30m); max 86400s.")}
                </p>
              </div>
            </FormGrid>

            <div>
              <Button type="submit" disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {saving ? t("Saving…") : t("Save pool settings")}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      <Card className="min-w-0 overflow-hidden">
        <CardHeader>
          <CardTitle>{t("Failover chain")}</CardTitle>
          <CardDescription>{t("Live breaker health and cooldown status for each profile.")}</CardDescription>
          <CardAction>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={resettingId !== null || indexedChain.length === 0}
              onClick={() => void handleReset()}
            >
              {resettingId === "all" ? <Loader2Icon className="animate-spin" /> : <RotateCcwIcon />}
              {t("Reset all")}
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent className="max-lg:px-3 max-lg:pb-3 lg:px-0 lg:pb-0">
          <ResponsiveDataTable
            columns={columns}
            rows={indexedChain}
            getRowKey={(m) => String(m.profile_id)}
            minTableWidth="min-w-[820px]"
            empty={{
              title: t("No profiles in the failover pool yet."),
            }}
            rowActions={(m) => (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={resettingId !== null}
                onClick={() => void handleReset(m.profile_id)}
              >
                {resettingId === m.profile_id ? <Loader2Icon className="animate-spin" /> : <RotateCcwIcon />}
                {t("Reset")}
              </Button>
            )}
          />
        </CardContent>
      </Card>
    </div>
  );
}
