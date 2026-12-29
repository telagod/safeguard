"use client";

import * as React from "react";

import { AlertCircleIcon, ChevronDownIcon, Loader2Icon } from "lucide-react";
import { toast } from "sonner";

import { botRoleIcon, botRoleIconColorClass } from "@/components/chat/bot-meta";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { BotInfo, BotTemplate, LLMProfile } from "@/lib/types";
import { cn } from "@/lib/utils";

const BOT_NAME_RE = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;

function suggestHandle(roleTemplate: string, existingNames: Set<string>): string {
  const base = roleTemplate || "bot";
  for (let i = 1; i <= 99; i++) {
    const candidate = `${base}${i}`;
    if (!existingNames.has(candidate)) return candidate;
  }
  return `${base}_${Date.now().toString(36).slice(-4)}`;
}

export function CreateBotDialog({
  open,
  onOpenChange,
  existingBots,
  profiles,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  existingBots: BotInfo[];
  profiles: LLMProfile[];
  onCreated: (bot: BotInfo) => void;
}) {
  const [templates, setTemplates] = React.useState<BotTemplate[]>([]);
  const [loadingTemplates, setLoadingTemplates] = React.useState(false);

  const [roleTemplate, setRoleTemplate] = React.useState("recon");
  const [name, setName] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [soul, setSoul] = React.useState("");
  const [modelProfileId, setModelProfileId] = React.useState("0");
  const [autonomy, setAutonomy] = React.useState("bounded");
  const [maxConcurrentRuns, setMaxConcurrentRuns] = React.useState("2");
  const [dailyTokenBudget, setDailyTokenBudget] = React.useState("5000000");
  const [launchTokenCap, setLaunchTokenCap] = React.useState("5000000");
  const [publicApproval, setPublicApproval] = React.useState(true);
  const [soulOpen, setSoulOpen] = React.useState(false);
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState("");

  const existingNames = React.useMemo(() => new Set(existingBots.map((b) => b.name)), [existingBots]);

  const applyTemplate = React.useCallback(
    (tpl: BotTemplate) => {
      setRoleTemplate(tpl.role_template);
      setTitle(tpl.title);
      setName(suggestHandle(tpl.role_template, existingNames));
      setSoul(tpl.soul);
      setAutonomy(tpl.autonomy || "bounded");
      setMaxConcurrentRuns(String(tpl.max_concurrent_runs));
      setDailyTokenBudget(String(tpl.daily_token_budget));
      setLaunchTokenCap(String(tpl.launch_token_cap));
      setPublicApproval(tpl.public_launch_requires_approval);
      setError("");
    },
    [existingNames],
  );

  React.useEffect(() => {
    if (!open) return;
    const ac = new AbortController();
    setLoadingTemplates(true);
    setError("");
    setSoulOpen(false);
    setModelProfileId("0");
    void api
      .botTemplates(ac.signal)
      .then((res) => {
        if (ac.signal.aborted) return;
        const usable = (res.items ?? []).filter((tpl) => tpl.role_template !== "chief");
        setTemplates(usable);
        const initial = usable.find((tpl) => tpl.role_template === "recon") ?? usable[0];
        if (initial) applyTemplate(initial);
      })
      .catch((err) => {
        if (!ac.signal.aborted) setError((err as Error).message);
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoadingTemplates(false);
      });
    return () => ac.abort();
  }, [open, applyTemplate]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const trimmedName = name.trim();
    const trimmedTitle = title.trim();
    if (!trimmedName || !BOT_NAME_RE.test(trimmedName)) {
      setError(t("Handle must start with a letter and contain only letters, digits, _ or - (max 32 chars)."));
      return;
    }
    if (!trimmedTitle) {
      setError(t("Display title is required."));
      return;
    }

    setSubmitting(true);
    setError("");
    try {
      const created = await api.createBot({
        name: trimmedName,
        title: trimmedTitle,
        role_template: roleTemplate,
        soul: soul.trim() || undefined,
        model_profile_id: Number(modelProfileId) || 0,
        autonomy,
        max_concurrent_runs: Math.max(0, Math.trunc(Number(maxConcurrentRuns) || 0)),
        daily_token_budget: Math.max(0, Math.trunc(Number(dailyTokenBudget) || 0)),
        launch_token_cap: Math.max(0, Math.trunc(Number(launchTokenCap) || 0)),
        public_launch_requires_approval: publicApproval,
      });
      toast.success(t("Created Bot {title} (@{name})", { title: created.title, name: created.name }));
      onOpenChange(false);
      onCreated(created);
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("Create Bot")}</DialogTitle>
          <DialogDescription>
            {t("Pick a role template and customize its handle, model profile, and autonomous run quotas.")}
          </DialogDescription>
        </DialogHeader>

        <form id="create-bot-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-4">
          {error && (
            <Alert variant="destructive">
              <AlertCircleIcon />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}

          {/* Template cards */}
          <div className="grid gap-2">
            <Label>{t("Role template")}</Label>
            {loadingTemplates ? (
              <div className="text-muted-foreground flex items-center gap-2 py-2 text-xs">
                <Loader2Icon className="size-3.5 animate-spin" />
                <span>{t("Loading templates…")}</span>
              </div>
            ) : (
              <div className="grid gap-2 sm:grid-cols-2">
                {templates.map((tpl) => {
                  const Icon = botRoleIcon(tpl.role_template);
                  const selected = tpl.role_template === roleTemplate;
                  return (
                    <button
                      key={tpl.role_template}
                      type="button"
                      data-template={tpl.role_template}
                      disabled={submitting}
                      onClick={() => applyTemplate(tpl)}
                      className={cn(
                        "focus-visible:outline-ring flex flex-col gap-1 rounded-lg border p-2.5 text-left transition-colors focus-visible:outline-2",
                        selected ? "border-primary bg-primary/5 shadow-2xs" : "hover:bg-muted/50 border-border",
                      )}
                    >
                      <div className="flex items-center gap-1.5">
                        <Icon className={cn("size-3.5 shrink-0", botRoleIconColorClass(tpl.role_template))} />
                        <span className="text-xs font-semibold">{tpl.title}</span>
                        <span className="text-muted-foreground ml-auto font-mono text-[10px]">{tpl.role_template}</span>
                      </div>
                      <p className="text-muted-foreground line-clamp-2 text-[11px] leading-snug">{tpl.description}</p>
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          {/* Handle + Title */}
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-name">{t("Handle (@name)")}</Label>
              <Input
                id="create-bot-name"
                value={name}
                disabled={submitting}
                required
                placeholder="e.g. vuln_ui"
                onChange={(e) => setName(e.target.value)}
              />
              <p className="text-muted-foreground text-[11px]">
                {t("Letters, digits, _ or -, starting with a letter.")}
              </p>
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-title">{t("Display name")}</Label>
              <Input
                id="create-bot-title"
                value={title}
                disabled={submitting}
                required
                placeholder={t("e.g. Recon Bot 2")}
                onChange={(e) => setTitle(e.target.value)}
              />
            </div>
          </div>

          {/* Model profile + Autonomy */}
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-model">{t("Model profile")}</Label>
              <Select value={modelProfileId} disabled={submitting} onValueChange={setModelProfileId}>
                <SelectTrigger id="create-bot-model" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="0">{t("Default channel (0)")}</SelectItem>
                  {profiles.map((p) => (
                    <SelectItem key={p.id} value={String(p.id)}>
                      {`${p.name} · ${p.model}`}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-autonomy">{t("Autonomy mode")}</Label>
              <Select value={autonomy} disabled={submitting} onValueChange={setAutonomy}>
                <SelectTrigger id="create-bot-autonomy" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="bounded">{t("Bounded (auto within quotas)")}</SelectItem>
                  <SelectItem value="supervised">{t("Supervised (approve every run)")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          {/* Quotas */}
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-conc">{t("Max concurrent runs")}</Label>
              <Input
                id="create-bot-conc"
                type="number"
                min={0}
                max={32}
                value={maxConcurrentRuns}
                disabled={submitting}
                onChange={(e) => setMaxConcurrentRuns(e.target.value)}
              />
              <p className="text-muted-foreground text-[11px]">{t("0 = follow global")}</p>
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-daily">{t("Daily token budget")}</Label>
              <Input
                id="create-bot-daily"
                type="number"
                min={0}
                value={dailyTokenBudget}
                disabled={submitting}
                onChange={(e) => setDailyTokenBudget(e.target.value)}
              />
              <p className="text-muted-foreground text-[11px]">{t("0 = unlimited")}</p>
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="create-bot-cap">{t("Launch token cap")}</Label>
              <Input
                id="create-bot-cap"
                type="number"
                min={0}
                value={launchTokenCap}
                disabled={submitting}
                onChange={(e) => setLaunchTokenCap(e.target.value)}
              />
              <p className="text-muted-foreground text-[11px]">{t("Per-run auto-approve cap")}</p>
            </div>
          </div>

          {/* Public egress approval switch */}
          <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
            <div className="grid gap-0.5">
              <Label htmlFor="create-bot-public-approval" className="cursor-pointer text-xs font-medium">
                {t("Require approval for public egress runs")}
              </Label>
              <p className="text-muted-foreground text-[11px]">
                {t("Always create an approval card before launching a run with public egress enabled.")}
              </p>
            </div>
            <Switch
              id="create-bot-public-approval"
              checked={publicApproval}
              disabled={submitting}
              onCheckedChange={setPublicApproval}
            />
          </div>

          {/* Collapsible soul preview/editor */}
          <Collapsible open={soulOpen} onOpenChange={setSoulOpen}>
            <CollapsibleTrigger asChild>
              <button
                type="button"
                className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-xs font-medium"
              >
                <ChevronDownIcon className={cn("size-3.5 transition-transform", soulOpen && "rotate-180")} />
                <span>{t("Advanced: Role persona (Soul)")}</span>
              </button>
            </CollapsibleTrigger>
            <CollapsibleContent className="mt-2 grid gap-1.5">
              <Textarea
                rows={5}
                value={soul}
                disabled={submitting}
                onChange={(e) => setSoul(e.target.value)}
                className="text-xs"
              />
              <p className="text-muted-foreground text-[11px]">
                {t("Platform safety floor is enforced in code; customize role style and workflow preferences here.")}
              </p>
            </CollapsibleContent>
          </Collapsible>
        </form>

        <DialogFooter>
          <Button type="button" variant="outline" disabled={submitting} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="create-bot-form" disabled={submitting}>
            {submitting && <Loader2Icon className="animate-spin" />}
            {t("Create Bot")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
