"use client";

import * as React from "react";

import Link from "next/link";

import { CpuIcon, RefreshCwIcon, SlidersHorizontalIcon } from "lucide-react";
import { toast } from "sonner";

import { DispatchRepairPanel } from "@/components/dispatch-repair";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import {
  type DispatchDraft,
  type DispatchSection,
  dispatchDraft,
  dispatchFieldValidity,
  dispatchPatch,
  dispatchReceiptMatches,
  isDispatchSnapshot,
  maxTaskConcurrency,
} from "@/lib/dispatch-settings";

// Keep the form separate from the other settings. A response to an unrelated
// settings write must not replace the reviewed version or the user's draft.
export function useDispatchEditor(section: DispatchSection, active: boolean) {
  const [draft, setDraft] = React.useState<DispatchDraft>();
  const [issue, setIssue] = React.useState<"changed" | "unknown">();
  const [saving, setSaving] = React.useState(false);
  const write = React.useRef(false);
  const snapshot = useSnapshot(
    "dispatch:" + section + ":" + active,
    async (signal) => {
      if (!active) return null;
      const value = await api.dispatchSettings(signal);
      if (!isDispatchSnapshot(value)) throw new Error(t("Unavailable"));
      return value;
    },
    0,
  );
  const saved = snapshot.value;
  const form = draft ?? (saved ? dispatchDraft(saved) : undefined);
  const changed = issue === "changed" || !!(draft && saved && draft.revision !== saved.dispatch_revision);
  const busy = saving || snapshot.refreshing;
  const locked = busy || !saved || changed || !!issue || !!snapshot.error;
  const patch = draft && saved ? dispatchPatch(section, draft, saved) : undefined;
  function edit(update: Partial<Omit<DispatchDraft, "revision">>) {
    if (!locked && form) setDraft({ ...form, ...update });
  }
  function discard() {
    setDraft(undefined);
    setIssue(undefined);
  }
  async function refresh() {
    if (busy || write.current) return;
    await snapshot.refresh(true);
    if (issue === "unknown") setIssue(undefined);
  }
  async function save() {
    if (!saved || !patch || locked || write.current) return false;
    if (
      patch.task_concurrency_enabled === false &&
      !window.confirm(t("Disable the task limit? Queued tasks may start as soon as the change is saved."))
    )
      return false;
    write.current = true;
    setSaving(true);
    try {
      const response = await api.setSettings(patch);
      if (!dispatchReceiptMatches(saved, patch, response)) throw new Error();
      discard();
      toast.success(t("Saved"));
      await snapshot.refresh(true);
      return true;
    } catch (error) {
      if (error instanceof ApiError && [412, 428].includes(error.status)) {
        setIssue("changed");
        await snapshot.refresh(true);
      } else {
        setIssue("unknown");
      }
      return false;
    } finally {
      write.current = false;
      setSaving(false);
    }
  }
  return {
    section,
    saved,
    form,
    edit,
    save,
    discard,
    refresh,
    busy,
    locked,
    saving,
    canSave: !!patch && !locked,
    dirty: !!draft,
    changed,
    unknown: issue === "unknown",
    failed: !!snapshot.error,
    status: snapshotLabel(snapshot),
  };
}
type Editor = ReturnType<typeof useDispatchEditor>;

function ReviewStatus({ model: m }: { model: Editor }) {
  const s = m.saved;
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p role="status" className="text-xs text-muted-foreground">
          {m.status}
        </p>
        <Button size="sm" variant="outline" disabled={m.busy} onClick={() => void m.refresh()}>
          <RefreshCwIcon className="size-3.5" />
          {t("Refresh")}
        </Button>
      </div>
      {m.failed && (
        <p role="alert" className="text-xs text-destructive">
          {t("Settings unavailable. Refresh to try again.")}
          {m.section === "tasks" && (
            <Link className="mt-1 block underline underline-offset-2" href="/system/settings#runtime">
              {t("Check concurrency settings")}
            </Link>
          )}
        </p>
      )}
      {m.unknown && (
        <p role="alert" className="text-xs text-destructive">
          {t("Save unconfirmed. Refresh and check the stored settings.")}
        </p>
      )}
      {m.changed && (
        <p role="alert" className="text-xs text-destructive">
          {t("Settings have changed. Your draft is preserved. Discard it to use the saved values.")}
        </p>
      )}
      {s && m.dirty && (
        <div className="grid gap-1 rounded-md bg-muted p-3 text-xs">
          <strong className="font-medium">
            {m.unknown || m.failed ? t("Last known settings") : t("Saved settings")}
          </strong>
          <p>
            {t("Task concurrency limit")} · {s.task_concurrency_enabled ? s.task_concurrency_limit : t("Disabled")}
          </p>
          <p>
            {s.worker_scale_mode === "fixed"
              ? t("Fixed workers per task {count}", { count: s.workers })
              : t("Automatic range {min}–{max} · CPU {cpu}% · Memory {memory}%", {
                  min: s.worker_auto_min,
                  max: s.worker_auto_max,
                  cpu: s.worker_auto_cpu_high,
                  memory: s.worker_auto_mem_high,
                })}
          </p>
        </div>
      )}
    </>
  );
}
function EditButtons({ model: m, close }: { model: Editor; close?: () => void }) {
  return (
    <div className="flex flex-wrap justify-end gap-2">
      {close && (
        <Button variant="outline" disabled={m.saving} onClick={close}>
          {t("Cancel")}
        </Button>
      )}
      {m.dirty && (
        <Button
          className="h-auto max-w-full whitespace-normal py-2"
          variant="outline"
          disabled={m.busy || m.unknown || m.failed}
          onClick={m.discard}
        >
          {t("Discard draft")}
        </Button>
      )}
      <Button
        disabled={!m.canSave}
        onClick={async () => {
          if (await m.save()) close?.();
        }}
      >
        {t("Save")}
      </Button>
    </div>
  );
}

type NumericField = "limit" | "workers" | "min" | "max" | "cpu" | "memory";
function LimitField({
  model: m,
  field,
  id,
  label,
  min,
  max,
}: {
  model: Editor;
  field: NumericField;
  id: string;
  label: string;
  min: number;
  max: number;
}) {
  const d = m.form;
  if (!d) return null;
  const valid = dispatchFieldValidity(d)[field];
  function fieldHint() {
    if (field === "max" && !valid) return t("Max workers must be an integer between min workers and 128");
    if (field === "limit" && valid) return t("Positive whole number");
    return t("Whole number from {min} to {max}", { min, max });
  }
  return (
    <div className="grid min-w-0 content-start gap-1.5">
      <Label className="text-xs" htmlFor={id}>
        {label}
      </Label>
      <Input
        id={id}
        type="text"
        inputMode="numeric"
        autoComplete="off"
        className="min-w-0 tabular-nums"
        value={d[field]}
        disabled={m.locked}
        aria-invalid={!valid}
        aria-describedby={id + "-hint"}
        onChange={(e) => m.edit({ [field]: e.target.value })}
      />
      <span
        id={id + "-hint"}
        className={valid ? "text-xs text-muted-foreground" : "text-xs text-destructive"}
        role={valid ? undefined : "alert"}
      >
        {fieldHint()}
      </span>
    </div>
  );
}

export function ConcurrencySettingsDialog() {
  const [open, setOpen] = React.useState(false);
  const m = useDispatchEditor("tasks", open);
  const form = m.form;
  function changeOpen(next: boolean) {
    if (m.saving) return;
    if (!next) m.discard();
    setOpen(next);
  }
  return (
    <Dialog open={open} onOpenChange={changeOpen}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="ml-auto" aria-label={t("Task concurrency settings")}>
          <SlidersHorizontalIcon /> {t("Concurrency")}
        </Button>
      </DialogTrigger>
      <DialogContent className="max-h-[90dvh] overflow-y-auto [overflow-wrap:anywhere] sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("Task concurrency limit")}</DialogTitle>
          <DialogDescription>
            {t(
              "When the limit is reached, additional tasks wait in the queue. Lowering it does not stop tasks already running.",
            )}
          </DialogDescription>
        </DialogHeader>
        <div className="grid min-w-0 gap-3" aria-busy={m.busy}>
          <ReviewStatus model={m} />
          {form && (
            <>
              <div className="flex items-center justify-between gap-4 pe-3">
                <Label htmlFor="task-concurrency-enabled">{t("Enable task concurrency limit")}</Label>
                <Switch
                  id="task-concurrency-enabled"
                  checked={form.enabled}
                  disabled={m.locked}
                  onCheckedChange={(enabled) =>
                    m.edit({
                      enabled,
                      limit: enabled ? form.limit : String(m.saved?.task_concurrency_limit ?? form.limit),
                    })
                  }
                />
              </div>
              {form.enabled && (
                <LimitField
                  model={m}
                  field="limit"
                  id="task-concurrency-limit"
                  label={t("Max concurrent tasks")}
                  min={1}
                  max={maxTaskConcurrency}
                />
              )}
            </>
          )}
        </div>
        <DialogFooter>
          <EditButtons model={m} close={() => changeOpen(false)} />
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function WorkerSettingsCard({ model: m }: { model: Editor }) {
  const [checking, setChecking] = React.useState(false);
  const form = m.form;
  if (checking)
    return (
      <Card className="min-w-0 [overflow-wrap:anywhere]">
        <CardContent className="grid min-w-0 grid-cols-1">
          <DispatchRepairPanel
            close={() => {
              setChecking(false);
              void m.refresh();
            }}
          />
        </CardContent>
      </Card>
    );
  return (
    <Card className="min-w-0 gap-3 [overflow-wrap:anywhere]">
      <CardHeader className="grid-cols-1">
        <CardTitle className="flex items-center gap-2 text-base">
          <CpuIcon className="size-4 shrink-0" />
          {t("Work concurrency · worker agent scaling")}
        </CardTitle>
      </CardHeader>
      <CardContent className="grid min-w-0 grid-cols-1 gap-3" aria-busy={m.busy}>
        <ReviewStatus model={m} />
        {m.failed && (
          <Button
            className="h-auto min-h-10 max-w-full justify-self-start whitespace-normal py-2 sm:min-h-9"
            disabled={m.busy}
            variant="outline"
            onClick={() => setChecking(true)}
          >
            {t("Check concurrency settings")}
          </Button>
        )}
        <p className="text-xs text-muted-foreground">
          {t("These limits apply per task. Critical host pressure can pause new work in either mode.")}
        </p>
        {form && (
          <>
            <div className="grid min-w-0 gap-1.5">
              <Label className="text-xs" htmlFor="worker-scale-mode">
                {t("Scaling mode")}
              </Label>
              <Select
                value={form.mode}
                disabled={m.locked}
                onValueChange={(mode) => {
                  if (mode === "auto" || mode === "fixed") m.edit({ mode });
                }}
              >
                <SelectTrigger
                  id="worker-scale-mode"
                  className="h-auto min-h-9 w-full min-w-0 whitespace-normal text-left [&_span]:line-clamp-none [&_span]:whitespace-normal"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent position="popper" className="max-w-[calc(100vw-2rem)]">
                  <SelectItem className="whitespace-normal" value="auto">
                    {t("Auto (LLM rate-limit & server status)")}
                  </SelectItem>
                  <SelectItem value="fixed">{t("Fixed count")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            {form.mode === "fixed" ? (
              <LimitField
                model={m}
                field="workers"
                id="worker-fixed-count"
                label={t("Workers per task")}
                min={1}
                max={128}
              />
            ) : (
              <div className="grid min-w-0 grid-cols-2 gap-3 lg:grid-cols-4">
                <LimitField model={m} field="min" id="worker-auto-min" label={t("Min workers")} min={1} max={128} />
                <LimitField model={m} field="max" id="worker-auto-max" label={t("Max workers")} min={1} max={128} />
                <LimitField model={m} field="cpu" id="worker-auto-cpu" label={t("CPU high (%)")} min={40} max={98} />
                <LimitField
                  model={m}
                  field="memory"
                  id="worker-auto-mem"
                  label={t("Memory high (%)")}
                  min={40}
                  max={98}
                />
              </div>
            )}
            <EditButtons model={m} />
          </>
        )}
      </CardContent>
    </Card>
  );
}
