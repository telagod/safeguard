"use client";

import * as React from "react";

import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import {
  type DispatchKey,
  type DispatchRepair,
  dispatchKeys,
  dispatchRanges,
  dispatchRepairCandidate,
  dispatchRepairMatches,
  isDispatchRepair,
  type RepairDraft,
} from "@/lib/dispatch-settings";

function label(key: DispatchKey) {
  switch (key) {
    case "task_concurrency_enabled":
      return t("Enable task concurrency limit");
    case "task_concurrency_limit":
      return t("Max concurrent tasks");
    case "worker_scale_mode":
      return t("Scaling mode");
    case "workers":
      return t("Fixed workers per task");
    case "worker_auto_min":
      return t("Min workers");
    case "worker_auto_max":
      return t("Max workers");
    case "worker_auto_cpu_high":
      return t("CPU high (%)");
    case "worker_auto_mem_high":
      return t("Memory high (%)");
  }
}
function display(value: string | boolean | number) {
  if (value === "true" || value === true) return t("Enabled");
  if (value === "false" || value === false) return t("Disabled");
  if (value === "fixed") return t("Fixed count");
  if (value === "auto") return t("Auto");
  return String(value);
}

function Field({
  name,
  value,
  invalid,
  savedMax,
  disabled,
  onChange,
}: {
  name: DispatchKey;
  value: string;
  invalid: boolean;
  savedMax: number | null;
  disabled: boolean;
  onChange: (v: string) => void;
}) {
  const id = "dispatch-repair-" + name;
  const choice = name === "worker_scale_mode" || name === "task_concurrency_enabled";
  const opts = name === "worker_scale_mode" ? ["auto", "fixed"] : ["true", "false"];
  function fieldHint() {
    if (choice) return t("Choose a value");
    if (name === "worker_auto_max" && value && invalid)
      return t("Max workers must be an integer between min workers and 128");
    if (name === "task_concurrency_limit" && (!value || !invalid)) return t("Positive whole number");
    return t("Whole number from {min} to {max}", {
      min: dispatchRanges[name][0],
      max: name === "worker_auto_min" && savedMax ? savedMax : dispatchRanges[name][1],
    });
  }
  const hint = fieldHint();
  return (
    <div className="grid min-w-0 gap-1.5">
      <Label className="text-xs" htmlFor={id}>
        {label(name)}
      </Label>
      {choice ? (
        <Select value={value} disabled={disabled} onValueChange={onChange}>
          <SelectTrigger
            id={id}
            aria-required
            aria-invalid={invalid}
            className="h-auto min-h-9 w-full min-w-0 whitespace-normal text-left"
          >
            <SelectValue placeholder={hint} />
          </SelectTrigger>
          <SelectContent>
            {opts.map((opt) => (
              <SelectItem key={opt} value={opt}>
                {display(opt)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      ) : (
        <>
          <Input
            id={id}
            type="text"
            inputMode="numeric"
            autoComplete="off"
            required
            value={value}
            disabled={disabled}
            aria-invalid={invalid}
            aria-describedby={id + "-hint"}
            onChange={(e) => onChange(e.target.value)}
          />
          <p id={id + "-hint"} className={invalid ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
            {hint}
          </p>
        </>
      )}
    </div>
  );
}

export function DispatchRepairPanel({ close }: { close: () => void }) {
  const read = useSnapshot(
    "dispatch-repair",
    async (signal) => {
      try {
        const review = await api.inspectDispatch(signal);
        if (!isDispatchRepair(review)) throw new Error(t("Unavailable"));
        return review;
      } catch (e) {
        if (e instanceof ApiError && e.status === 409) return null;
        throw e;
      }
    },
    0,
  );
  // Bind inputs to the first snapshot a person edited. A subsequent read cannot
  // silently make those inputs replace new values from another window.
  const title = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => {
    title.current?.focus();
  }, []);
  const [edit, setEdit] = React.useState<{ review: DispatchRepair; draft: RepairDraft }>();
  const [confirmed, setConfirmed] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const write = React.useRef(false);
  const [issue, setIssue] = React.useState<"changed" | "unknown">();
  const review = edit?.review ?? read.value;
  const draft = edit?.draft ?? {};
  const changed = issue === "changed" || (!!edit && read.value?.repair_revision !== edit.review.repair_revision);
  const result = review && dispatchRepairCandidate(review, draft);
  const busy = read.refreshing || saving;
  const locked = busy || !!read.error || changed || !!issue;
  const ready = !locked && confirmed && result?.values;
  async function refresh() {
    if (busy || write.current) return;
    setConfirmed(false);
    await read.refresh(true);
    if (issue === "unknown") setIssue(undefined);
  }
  async function save() {
    if (!ready || !review || write.current) return;
    write.current = true;
    setSaving(true);
    try {
      const response = await api.repairDispatch(review.repair_revision, ready);
      if (!dispatchRepairMatches(ready, response)) throw new Error();
      toast.success(t("Saved"));
      close();
    } catch (e) {
      setConfirmed(false);
      setIssue(e instanceof ApiError && [412, 428].includes(e.status) ? "changed" : "unknown");
    } finally {
      write.current = false;
      setSaving(false);
    }
  }
  return (
    <section aria-busy={busy} className="grid min-w-0 gap-3" aria-labelledby="repair-title">
      <h3 id="repair-title" className="font-medium text-sm" tabIndex={-1} ref={title}>
        {t("Check concurrency settings")}
      </h3>
      <p role="status" className="text-xs text-muted-foreground">
        {snapshotLabel(read)}
      </p>
      {read.error ? (
        <p role="alert" className="text-xs text-destructive">
          {t("Settings unavailable. Refresh to try again.")}
        </p>
      ) : (
        read.value === null && (
          <p role="status" className="text-sm">
            {t("The stored limits are valid. Return to settings to review them.")}
          </p>
        )
      )}
      {issue === "unknown" && (
        <p role="alert" className="text-xs text-destructive">
          {t("Save unconfirmed. Refresh and check the stored settings.")}
        </p>
      )}
      {changed && (
        <p role="alert" className="text-xs text-destructive">
          {t("Settings have changed. Your draft is preserved. Discard it to use the saved values.")}
        </p>
      )}
      {review && result && (
        <>
          {!changed && !issue && !read.error && (
            <p className="text-sm">{t("Fill in missing or invalid limits. Other values will stay unchanged.")}</p>
          )}
          <div className="grid min-w-0 grid-cols-1 items-start gap-3 md:grid-cols-2">
            {dispatchKeys
              .filter((key) => review.fields[key] === null)
              .map((key) => (
                <Field
                  key={key}
                  name={key}
                  savedMax={review.fields.worker_auto_max}
                  invalid={result.invalid.has(key)}
                  value={draft[key] ?? ""}
                  disabled={locked}
                  onChange={(value) => {
                    if (locked) return;
                    setEdit({ review, draft: { ...draft, [key]: value } });
                    setConfirmed(false);
                  }}
                />
              ))}
          </div>
          {review.invalid.length < dispatchKeys.length && (
            <dl className="grid gap-1.5 rounded-md bg-muted p-3 text-xs">
              {dispatchKeys.map((key) => {
                const value = review.fields[key];
                if (value === null) return null;
                return (
                  <div key={key} className="flex flex-wrap justify-between gap-x-3 gap-y-1">
                    <dt className="text-muted-foreground">{label(key)}</dt>
                    <dd className="tabular-nums font-medium">{display(value)}</dd>
                  </div>
                );
              })}
            </dl>
          )}
          <div className="flex items-start gap-2">
            <Checkbox
              id="confirm-repair"
              disabled={locked || !result.values}
              checked={confirmed}
              onCheckedChange={(v) => setConfirmed(v === true)}
            />
            <Label htmlFor="confirm-repair" className="text-xs leading-4">
              {t("I checked these limits. Saving may start queued work.")}
            </Label>
          </div>
        </>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button
          className="h-auto min-h-10 max-w-full whitespace-normal py-2 sm:min-h-9"
          variant="outline"
          disabled={saving}
          onClick={close}
        >
          {edit ? t("Discard draft") : t("Back")}
        </Button>
        <Button disabled={busy} variant="outline" onClick={() => void refresh()}>
          {t("Refresh")}
        </Button>
        {review && (
          <Button disabled={!ready} onClick={() => void save()}>
            {t("Save")}
          </Button>
        )}
      </div>
    </section>
  );
}
