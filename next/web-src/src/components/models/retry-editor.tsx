"use client";

import * as React from "react";

import { AlertCircleIcon, Loader2Icon, PlusIcon, RotateCcwIcon, SaveIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { ErrorRule, RetryOverride, RetryPolicy, RetryRule } from "@/lib/types";

export const ZERO_RULE: RetryRule = { attempts: 0, interval_ms: 0 };

export const ZERO_OVERRIDE: RetryOverride = {
  connect: { ...ZERO_RULE },
  empty: { ...ZERO_RULE },
  stream: { ...ZERO_RULE },
  error_rules: [],
};

export const ZERO_POLICY: RetryPolicy = {
  connect: { ...ZERO_RULE },
  empty: { ...ZERO_RULE },
  stream: { ...ZERO_RULE },
  breaker: { ...ZERO_RULE },
  intent: { ...ZERO_RULE },
  error_rules: [],
};

export function hasCustomRetry(override: RetryOverride | undefined | null): boolean {
  if (!override) return false;
  const layers = [override.connect, override.empty, override.stream];
  if (layers.some((r) => r && (r.attempts !== 0 || r.interval_ms !== 0))) return true;
  return Boolean(override.error_rules && override.error_rules.length > 0);
}

type LayerKey = "connect" | "empty" | "stream" | "breaker" | "intent";

function layerMeta(key: LayerKey): { title: string; description: string } {
  switch (key) {
    case "connect":
      return {
        title: t("Connect retry"),
        description: t("SDK-level transport and initial connection retries before any token arrives."),
      };
    case "empty":
      return {
        title: t("Empty response retry"),
        description: t("Retries when the upstream completes with an empty body or zero tokens."),
      };
    case "stream":
      return {
        title: t("Stream interruption retry"),
        description: t("Same-provider safe-window retries when an active stream breaks mid-response."),
      };
    case "breaker":
      return {
        title: t("Pool breaker retry"),
        description: t("Global only. Retries across failover pool profiles before declaring the pool exhausted."),
      };
    case "intent":
      return {
        title: t("Run / intent retry"),
        description: t("Global only. Outermost recovery when an entire agent round needs to be re-attempted."),
      };
  }
}

function parseIntField(raw: string, fallback = 0): number {
  const trimmed = raw.trim();
  if (!trimmed) return fallback;
  const n = Number(trimmed);
  return Number.isFinite(n) ? Math.trunc(n) : fallback;
}

export function RetryRuleFields({
  layer,
  idPrefix,
  value,
  onChange,
  compact = false,
  disabled = false,
}: {
  layer: LayerKey;
  idPrefix: string;
  value: RetryRule;
  onChange: (next: RetryRule) => void;
  compact?: boolean;
  disabled?: boolean;
}) {
  const meta = layerMeta(layer);
  const attemptsId = `${idPrefix}-${layer}-attempts`;
  const intervalId = `${idPrefix}-${layer}-interval`;

  return (
    <div className={compact ? "grid gap-2" : "bg-card grid gap-3 rounded-lg border p-3.5"}>
      <div className="grid gap-0.5">
        <span className="text-sm font-medium">{meta.title}</span>
        <p className="text-muted-foreground text-xs">{meta.description}</p>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="grid gap-1">
          <Label htmlFor={attemptsId} className="text-xs">
            {t("Attempts")}
          </Label>
          <Input
            id={attemptsId}
            type="number"
            min={-1}
            max={20}
            value={value.attempts}
            disabled={disabled}
            onChange={(e) => onChange({ ...value, attempts: parseIntField(e.target.value, 0) })}
          />
          <p className="text-muted-foreground text-[11px]">
            {compact ? t("-1 = disable layer, 0 = follow global") : t("-1 = disable, 0 = built-in default")}
          </p>
        </div>
        <div className="grid gap-1">
          <Label htmlFor={intervalId} className="text-xs">
            {t("Interval (ms)")}
          </Label>
          <Input
            id={intervalId}
            type="number"
            min={0}
            max={600000}
            value={value.interval_ms}
            disabled={disabled}
            onChange={(e) => onChange({ ...value, interval_ms: Math.max(0, parseIntField(e.target.value, 0)) })}
          />
          <p className="text-muted-foreground text-[11px]">{t("0 = exponential backoff; >0 = fixed delay")}</p>
        </div>
      </div>
    </div>
  );
}

interface KeyedErrorRule {
  key: string;
  rule: ErrorRule;
}

export function validateErrorRules(rules: ErrorRule[] | undefined): string | null {
  if (!rules || rules.length === 0) return null;
  if (rules.length > 32) return t("At most 32 error rules are allowed");
  for (const r of rules) {
    const status = r.status.trim();
    if (!status) return t("Each error rule requires a status pattern (e.g. 429 or 5xx)");
    if (status === "413" && r.action !== "reject") {
      return t("HTTP 413 error rules can only use the reject action");
    }
  }
  return null;
}

export function ErrorRulesEditor({
  value,
  onChange,
  idPrefix = "err",
  disabled = false,
}: {
  value?: ErrorRule[];
  onChange: (next: ErrorRule[]) => void;
  idPrefix?: string;
  disabled?: boolean;
}) {
  const nextIdRef = React.useRef(1);
  const [rows, setRows] = React.useState<KeyedErrorRule[]>(() =>
    (value ?? []).map((rule) => ({ key: `${idPrefix}-${nextIdRef.current++}`, rule })),
  );
  const lastPropRef = React.useRef(value);

  React.useEffect(() => {
    if (value === lastPropRef.current) return;
    lastPropRef.current = value;
    setRows((value ?? []).map((rule) => ({ key: `${idPrefix}-${nextIdRef.current++}`, rule })));
  }, [value, idPrefix]);

  function commit(nextRows: KeyedErrorRule[]) {
    const nextValue = nextRows.map((r) => r.rule);
    lastPropRef.current = nextValue;
    setRows(nextRows);
    onChange(nextValue);
  }

  function addRule() {
    if (rows.length >= 32) {
      toast.error(t("At most 32 error rules are allowed"));
      return;
    }
    commit([
      ...rows,
      {
        key: `${idPrefix}-${nextIdRef.current++}`,
        rule: { status: "429", action: "failover", hard_failure: false },
      },
    ]);
  }

  function updateRule(index: number, patch: Partial<ErrorRule>) {
    commit(
      rows.map((row, idx) => {
        if (idx !== index) return row;
        const merged: ErrorRule = { ...row.rule, ...patch };
        if (merged.status.trim() === "413") merged.action = "reject";
        return { ...row, rule: merged };
      }),
    );
  }

  function removeRule(index: number) {
    commit(rows.filter((_, idx) => idx !== index));
  }

  return (
    <div className="grid gap-2.5 rounded-lg border p-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="grid gap-0.5">
          <span className="text-sm font-medium">{t("HTTP error rules")}</span>
          <p className="text-muted-foreground text-xs">
            {t("Match exact codes (e.g. 429) or classes (e.g. 5xx). HTTP 413 can only reject; up to 32 rules.")}
          </p>
        </div>
        <Button type="button" size="sm" variant="outline" disabled={disabled || rows.length >= 32} onClick={addRule}>
          <PlusIcon className="size-3.5" aria-hidden="true" />
          {t("Add rule")}
        </Button>
      </div>

      {rows.length === 0 ? (
        <p className="text-muted-foreground text-xs">{t("No custom error rules.")}</p>
      ) : (
        <div className="grid gap-2">
          {rows.map(({ key, rule }, idx) => {
            const is413 = rule.status.trim() === "413";
            const statusId = `${key}-status`;
            const actionId = `${key}-action`;
            const hardId = `${key}-hard`;
            return (
              <div
                key={key}
                className="bg-muted/20 grid items-end gap-2 rounded-md border p-2.5 sm:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)_auto_auto]"
              >
                <div className="grid gap-1">
                  <Label htmlFor={statusId} className="text-xs">
                    {t("Status")}
                  </Label>
                  <Input
                    id={statusId}
                    value={rule.status}
                    placeholder="429 / 5xx"
                    disabled={disabled}
                    onChange={(e) => updateRule(idx, { status: e.target.value })}
                    className="font-mono text-xs"
                  />
                </div>
                <div className="grid gap-1">
                  <Label htmlFor={actionId} className="text-xs">
                    {t("Action")}
                  </Label>
                  <Select
                    value={is413 ? "reject" : rule.action}
                    disabled={disabled}
                    onValueChange={(v) => updateRule(idx, { action: v as ErrorRule["action"] })}
                  >
                    <SelectTrigger id={actionId} className="w-full text-xs">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="retry_same" disabled={is413}>
                        {t("Retry same profile")}
                      </SelectItem>
                      <SelectItem value="failover" disabled={is413}>
                        {t("Failover to next profile")}
                      </SelectItem>
                      <SelectItem value="reject">{t("Reject immediately")}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="flex items-center gap-2 pb-1.5">
                  <Switch
                    id={hardId}
                    checked={Boolean(rule.hard_failure)}
                    disabled={disabled}
                    onCheckedChange={(checked) => updateRule(idx, { hard_failure: checked })}
                  />
                  <Label htmlFor={hardId} className="cursor-pointer text-xs whitespace-nowrap">
                    {t("Hard failure")}
                  </Label>
                </div>
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  disabled={disabled}
                  onClick={() => removeRule(idx)}
                  aria-label={t("Remove rule")}
                  className="text-muted-foreground hover:text-destructive"
                >
                  <Trash2Icon className="size-3.5" />
                </Button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

export function ProfileRetryOverrideEditor({
  value,
  onChange,
  disabled = false,
}: {
  value: RetryOverride;
  onChange: (next: RetryOverride) => void;
  disabled?: boolean;
}) {
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground text-xs">
        {t(
          "Overrides global defaults for this profile only. Leave 0 to inherit global policy, set attempts to -1 to disable a layer. Breaker and intent layers are global only.",
        )}
      </p>
      {(["connect", "empty", "stream"] as const).map((layer) => (
        <div key={layer} className="rounded-lg border p-3">
          <RetryRuleFields
            compact
            layer={layer}
            idPrefix="profile-retry"
            value={value[layer] ?? ZERO_RULE}
            disabled={disabled}
            onChange={(rule) => onChange({ ...value, [layer]: rule })}
          />
        </div>
      ))}
      <ErrorRulesEditor
        idPrefix="profile-err"
        value={value.error_rules}
        disabled={disabled}
        onChange={(error_rules) => onChange({ ...value, error_rules })}
      />
    </div>
  );
}

export function RetryPolicyTab() {
  const [policy, setPolicy] = React.useState<RetryPolicy>(ZERO_POLICY);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");

  const load = React.useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const data = await api.retryPolicy();
      setPolicy({
        connect: data.connect,
        empty: data.empty,
        stream: data.stream,
        breaker: data.breaker,
        intent: data.intent,
        error_rules: data.error_rules ?? [],
      });
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(t("Failed to load retry policy: {error}", { error: msg }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  async function handleSave() {
    const ruleErr = validateErrorRules(policy.error_rules);
    if (ruleErr) {
      setError(ruleErr);
      return;
    }
    setSaving(true);
    setError("");
    try {
      const saved = await api.saveRetryPolicy({
        ...policy,
        error_rules: (policy.error_rules ?? []).map((r) => ({
          status: r.status.trim(),
          action: r.status.trim() === "413" ? "reject" : r.action,
          ...(r.hard_failure ? { hard_failure: true } : {}),
        })),
      });
      setPolicy({
        connect: saved.connect,
        empty: saved.empty,
        stream: saved.stream,
        breaker: saved.breaker,
        intent: saved.intent,
        error_rules: saved.error_rules ?? [],
      });
      toast.success(t("Retry policy saved"));
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(t("Save failed: {error}", { error: msg }));
    } finally {
      setSaving(false);
    }
  }

  if (loading) {
    return (
      <div className="grid gap-4">
        <Skeleton className="h-20 w-full rounded-xl" />
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          <Skeleton className="h-36 w-full rounded-xl" />
          <Skeleton className="h-36 w-full rounded-xl" />
          <Skeleton className="h-36 w-full rounded-xl" />
        </div>
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      <Card>
        <CardHeader>
          <CardTitle>{t("Five-layer retry policy")}</CardTitle>
          <CardDescription>
            {t(
              "Failed calls move outward through connect, empty response, stream interruption, pool breaker, and run retry. The first three layers can be overridden per model profile; breaker and intent apply globally only.",
            )}
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4">
          {error && (
            <Alert variant="destructive">
              <AlertCircleIcon />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
            {(["connect", "empty", "stream", "breaker", "intent"] as const).map((layer) => (
              <RetryRuleFields
                key={layer}
                layer={layer}
                idPrefix="global-retry"
                value={policy[layer]}
                disabled={saving}
                onChange={(rule) => setPolicy((prev) => ({ ...prev, [layer]: rule }))}
              />
            ))}
          </div>

          <ErrorRulesEditor
            idPrefix="global-err"
            value={policy.error_rules}
            disabled={saving}
            onChange={(error_rules) => setPolicy((prev) => ({ ...prev, error_rules }))}
          />

          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" onClick={() => void handleSave()} disabled={saving}>
              {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
              {saving ? t("Saving…") : t("Save retry policy")}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={saving}
              onClick={() => setPolicy({ ...ZERO_POLICY, error_rules: [] })}
            >
              <RotateCcwIcon />
              {t("Reset to defaults")}
            </Button>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
