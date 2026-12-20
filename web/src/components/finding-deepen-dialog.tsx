"use client";

import { useEffect, useRef, useState } from "react";

import { useRouter } from "next/navigation";

import { CompassIcon, FlaskConicalIcon, Loader2Icon, RocketIcon, ShieldAlertIcon, WaypointsIcon } from "lucide-react";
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
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import {
  DEEPEN_PLAYBOOKS,
  type DeepenPlaybook,
  findingCategoryMeta,
  vulnClassLabel,
} from "@/lib/finding-taxonomy-meta";
import type { FindingDeepenResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

export interface FindingDeepenTarget {
  finding_id: string;
  task_id?: string;
  name?: string;
  vulnclass?: string;
  finding_category?: string;
  severity?: string;
  summary?: string;
}

export interface FindingDeepenDialogProps {
  open: boolean;
  finding: FindingDeepenTarget | null;
  onOpenChange: (open: boolean) => void;
  onSuccess?: (res: FindingDeepenResponse) => void;
}

function defaultPlaybookForCategory(cat?: string): DeepenPlaybook {
  if (cat === "ai_llm_keys" || cat === "cloud_iam_vcs" || cat === "secrets_config_leak") {
    return "boundary";
  }
  return "escalate";
}

function playbookIcon(key: DeepenPlaybook) {
  switch (key) {
    case "boundary":
      return <CompassIcon className="size-4 text-sky-500" />;
    case "escalate":
      return <ShieldAlertIcon className="size-4 text-rose-500" />;
    case "lateral":
      return <WaypointsIcon className="size-4 text-amber-500" />;
    case "crystallize":
      return <FlaskConicalIcon className="size-4 text-emerald-500" />;
  }
}

function findingIdOf(finding: { finding_id?: string | null } | null) {
  return finding?.finding_id ?? "";
}

export function FindingDeepenDialog({ open, finding, onOpenChange, onSuccess }: FindingDeepenDialogProps) {
  const router = useRouter();
  const [playbook, setPlaybook] = useState<DeepenPlaybook>("escalate");
  const [launchMode, setLaunchMode] = useState<"auto" | "standalone_task">("auto");
  const [description, setDescription] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const initializedForIdRef = useRef<string | null>(null);
  const findingId = findingIdOf(finding);
  const findingCategory = finding?.finding_category ?? "";
  const findingTaskId = finding?.task_id ?? "";
  const hasOriginTask = Boolean(findingTaskId);

  useEffect(() => {
    if (!open || !findingId) {
      initializedForIdRef.current = null;
      return;
    }
    if (initializedForIdRef.current === findingId) {
      return;
    }
    initializedForIdRef.current = findingId;
    setPlaybook(defaultPlaybookForCategory(findingCategory));
    setLaunchMode(findingTaskId ? "auto" : "standalone_task");
    setDescription("");
  }, [open, findingId, findingCategory, findingTaskId]);

  async function handleSubmit() {
    if (!finding?.finding_id || submitting) return;
    setSubmitting(true);
    try {
      const trimmed = description.trim();
      const res = await api.deepenFinding(finding.finding_id, {
        playbook,
        launch_mode: launchMode,
        ...(trimmed ? { description: trimmed } : {}),
      });
      onOpenChange(false);
      const taskHref = `/function/tasks/detail?id=${encodeURIComponent(res.task_id)}`;
      const msg = res.standalone
        ? t("Standalone deep-dive task #{task} launched", { task: res.task_id })
        : t("Deep-dive intent #{intent} queued on task #{task}", { intent: res.intent_id, task: res.task_id });
      toast.success(msg, {
        action: {
          label: t("Open task"),
          onClick: () => router.push(taskHref),
        },
      });
      onSuccess?.(res);
    } catch (e) {
      const msg = e instanceof Error ? e.message : t("Request failed");
      toast.error(t("Failed to launch deep dive: {error}", { error: msg }));
    } finally {
      setSubmitting(false);
    }
  }

  const catMeta = findingCategoryMeta(finding?.finding_category);

  return (
    <Dialog open={open} onOpenChange={(next) => !submitting && onOpenChange(next)}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <RocketIcon className="size-4 text-primary" />
            {t("Single-Finding Deep Dive")}
          </DialogTitle>
          <DialogDescription>
            {t(
              "Dispatch a focused verification & exploitation mission bundled with this finding's evidence capsule, proof traffic, and credential handles.",
            )}
          </DialogDescription>
        </DialogHeader>

        {finding && (
          <div className="rounded-md border bg-muted/30 p-3 text-xs">
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge variant="outline" className="font-mono text-[10px]">
                #{finding.finding_id}
              </Badge>
              <Badge variant="outline" className={cn("text-[10px]", catMeta.badgeClass)}>
                {catMeta.label}
              </Badge>
              {finding.vulnclass && (
                <Badge variant="secondary" className="text-[10px]">
                  {vulnClassLabel(finding.vulnclass)}
                </Badge>
              )}
              <span className="font-medium text-foreground">
                {finding.name?.trim() ? finding.name : vulnClassLabel(finding.vulnclass)}
              </span>
            </div>
            {finding.summary && <p className="mt-1.5 line-clamp-2 text-muted-foreground">{finding.summary}</p>}
          </div>
        )}

        <div className="space-y-4">
          <div className="space-y-2">
            <Label>{t("Deep-Dive Playbook")}</Label>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {DEEPEN_PLAYBOOKS.map((item) => {
                const selected = playbook === item.key;
                return (
                  <button
                    key={item.key}
                    type="button"
                    onClick={() => setPlaybook(item.key)}
                    className={cn(
                      "flex flex-col items-start gap-1 rounded-md border p-3 text-left transition-colors",
                      selected ? "border-primary bg-primary/5 ring-1 ring-primary" : "hover:bg-muted/50",
                    )}
                  >
                    <div className="flex items-center gap-1.5 text-xs font-semibold">
                      {playbookIcon(item.key)}
                      <span>{item.label}</span>
                    </div>
                    <p className="text-[11px] leading-relaxed text-muted-foreground">{item.description}</p>
                    <span className="text-[10px] text-muted-foreground/80">{item.hint}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="space-y-2">
            <Label>{t("Execution Mode")}</Label>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <button
                type="button"
                onClick={() => setLaunchMode("auto")}
                className={cn(
                  "flex flex-col items-start gap-0.5 rounded-md border p-2.5 text-left transition-colors",
                  launchMode === "auto" ? "border-primary bg-primary/5 ring-1 ring-primary" : "hover:bg-muted/50",
                )}
              >
                <span className="text-xs font-medium">{t("Smart Auto (Origin or Standalone)")}</span>
                <span className="text-[11px] text-muted-foreground">
                  {hasOriginTask
                    ? t(
                        "Attach to origin task #{task} with context capsule; falls back to standalone if unavailable.",
                        {
                          task: finding?.task_id ?? "",
                        },
                      )
                    : t("Origin task absent — automatically spawns a dedicated standalone deep-dive task.")}
                </span>
              </button>
              <button
                type="button"
                onClick={() => setLaunchMode("standalone_task")}
                className={cn(
                  "flex flex-col items-start gap-0.5 rounded-md border p-2.5 text-left transition-colors",
                  launchMode === "standalone_task"
                    ? "border-primary bg-primary/5 ring-1 ring-primary"
                    : "hover:bg-muted/50",
                )}
              >
                <span className="text-xs font-medium">{t("Isolated Standalone Deep-Dive Task")}</span>
                <span className="text-[11px] text-muted-foreground">
                  {t("Always create a clean dedicated deep-dive task locked on this finding with auto-scoped targets.")}
                </span>
              </button>
            </div>
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="deepen-custom-hypothesis">{t("Extra Focus / Custom Hypothesis (Optional)")}</Label>
            <Textarea
              id="deepen-custom-hypothesis"
              rows={3}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t(
                "Optional: add extra hypothesis, target paths, roles, or stop criteria beyond the selected playbook...",
              )}
              maxLength={4000}
            />
          </div>
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={submitting}>
            {t("Cancel")}
          </Button>
          <Button onClick={handleSubmit} disabled={submitting || !finding?.finding_id}>
            {submitting && <Loader2Icon className="size-4 animate-spin" />}
            {t("Launch Deep Dive")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
