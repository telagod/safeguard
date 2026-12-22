"use client";

import * as React from "react";

import { SparklesIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Operation, OperationPlanResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

import { riskLabel } from "./operation-ui";

const EXAMPLES = [
  "Archive all conversations older than 30 days that have no findings",
  "Pause all running tasks in the current company",
  "Move all pending high findings to confirmed",
  "Trash all conversations about example.com that are idle",
];

export function AiPlanDialog({
  open,
  onOpenChange,
  onCreated,
  context,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (op: Operation) => void;
  context?: Record<string, unknown>;
}) {
  const [utterance, setUtterance] = React.useState("");
  const [planning, setPlanning] = React.useState(false);
  const [executing, setExecuting] = React.useState(false);
  const [result, setResult] = React.useState<OperationPlanResponse | null>(null);
  const [error, setError] = React.useState("");

  React.useEffect(() => {
    if (!open) {
      setUtterance("");
      setResult(null);
      setError("");
    }
  }, [open]);

  async function plan() {
    const text = utterance.trim();
    if (!text || planning) return;
    setPlanning(true);
    setError("");
    setResult(null);
    try {
      const res = await api.planOperation({ utterance: text, context });
      setResult(res);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setPlanning(false);
    }
  }

  async function execute() {
    if (!result || executing) return;
    setExecuting(true);
    try {
      const key =
        typeof crypto !== "undefined" && "randomUUID" in crypto
          ? crypto.randomUUID()
          : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
      const op = await api.executePlan({ plan_token: result.token, idempotency_key: key });
      toast.success(t("Operation #{id} queued", { id: op.id }));
      onCreated?.(op);
      onOpenChange(false);
    } catch (e) {
      toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
    } finally {
      setExecuting(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[88vh] w-[min(44rem,calc(100vw-1.5rem))] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <SparklesIcon className="size-4 text-primary" /> {t("Ask AI to batch")}
          </DialogTitle>
          <DialogDescription>
            {t("Describe what you want to do in plain language. The plan is shown for review before anything runs.")}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-2">
          <Textarea
            value={utterance}
            onChange={(e) => setUtterance(e.target.value)}
            rows={3}
            placeholder={t("e.g. archive stale conversations that have no findings")}
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                e.preventDefault();
                void plan();
              }
            }}
          />
          <div className="flex flex-wrap gap-1.5">
            {EXAMPLES.map((ex) => (
              <button
                key={ex}
                type="button"
                className="rounded-full border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted"
                onClick={() => setUtterance(ex)}
              >
                {ex}
              </button>
            ))}
          </div>
        </div>

        {error && <p className="rounded-md border border-destructive/40 px-3 py-2 text-destructive text-sm">{error}</p>}

        {result && (
          <div className="space-y-2 rounded-lg border bg-muted/30 p-3 text-sm">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="secondary" className="font-mono">
                {result.entity}.{result.action}
              </Badge>
              <Badge
                variant="outline"
                className={cn(
                  "text-[10px]",
                  result.risk === "high"
                    ? "border-destructive/50 text-destructive"
                    : result.risk === "medium"
                      ? "border-amber-500/50 text-amber-700 dark:text-amber-300"
                      : "border-emerald-500/40 text-emerald-700 dark:text-emerald-300",
                )}
              >
                {riskLabel(result.risk)}
              </Badge>
              <span className="text-muted-foreground text-xs tabular-nums">
                {t("{count} matched · {eligible} eligible", {
                  count: result.preview.matched,
                  eligible: result.preview.eligible,
                })}
              </span>
            </div>
            {result.explanation && <p className="text-xs leading-relaxed">{result.explanation}</p>}
            {result.preview.skipped.length > 0 && (
              <p className="text-muted-foreground text-xs">
                {t("{count} items will be skipped", { count: result.preview.skipped.length })}
              </p>
            )}
            {result.preview.sample.length > 0 && (
              <div className="max-h-32 space-y-1 overflow-y-auto rounded-md border bg-background px-2 py-1.5 text-xs">
                {result.preview.sample.map((s) => (
                  <div key={s.id} className="flex min-w-0 items-baseline gap-2">
                    <span className="shrink-0 font-mono text-muted-foreground">#{s.id}</span>
                    <span className="min-w-0 flex-1 truncate">{s.label}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={planning || executing}>
            {t("Cancel")}
          </Button>
          {!result ? (
            <Button onClick={() => void plan()} disabled={planning || !utterance.trim()}>
              {planning ? <Spinner /> : <SparklesIcon />}
              {t("Plan")}
            </Button>
          ) : (
            <Button
              variant={result.preview.destructive ? "destructive" : "default"}
              onClick={() => void execute()}
              disabled={executing || result.preview.eligible === 0}
            >
              {executing ? <Spinner /> : null}
              {result.preview.destructive ? t("Confirm permanent action") : t("Run operation")}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
