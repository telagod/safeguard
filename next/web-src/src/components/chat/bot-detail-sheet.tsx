"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertCircleIcon,
  ArrowRightIcon,
  BrainIcon,
  ExternalLinkIcon,
  Loader2Icon,
  MailIcon,
  PlayCircleIcon,
  PlusIcon,
  SaveIcon,
  Settings2Icon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { botRoleBadgeClass, botRoleIcon, botRoleIconColorClass, botRoleLabel } from "@/components/chat/bot-meta";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { AgentMemory, BotInfo, BotMail, LLMProfile, Run } from "@/lib/types";
import { cn } from "@/lib/utils";

export function BotDetailSheet({
  open,
  onOpenChange,
  bot,
  bots,
  profiles,
  refreshNonce,
  onBotUpdated,
  onBotDeleted,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bot: BotInfo | null;
  bots: BotInfo[];
  profiles: LLMProfile[];
  refreshNonce: number;
  onBotUpdated: (updated: BotInfo) => void;
  onBotDeleted: (deletedId: string) => void;
}) {
  const [tab, setTab] = React.useState("settings");
  const [loading, setLoading] = React.useState(false);

  // Settings form state
  const [title, setTitle] = React.useState("");
  const [modelProfileId, setModelProfileId] = React.useState("0");
  const [autonomy, setAutonomy] = React.useState("bounded");
  const [maxConcurrentRuns, setMaxConcurrentRuns] = React.useState("0");
  const [dailyTokenBudget, setDailyTokenBudget] = React.useState("0");
  const [launchTokenCap, setLaunchTokenCap] = React.useState("0");
  const [publicApproval, setPublicApproval] = React.useState(true);
  const [soul, setSoul] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [saveError, setSaveError] = React.useState("");

  // Delete dialog state
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);

  // Memories / Mails / Runs state
  const [memories, setMemories] = React.useState<AgentMemory[]>([]);
  const [newFact, setNewFact] = React.useState("");
  const [addingMemory, setAddingMemory] = React.useState(false);
  const [deletingMemoryId, setDeletingMemoryId] = React.useState<number | null>(null);

  const [mails, setMails] = React.useState<BotMail[]>([]);
  const [runs, setRuns] = React.useState<Run[]>([]);

  const botId = bot?.id ?? null;

  const botNameMap = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const b of bots) {
      map.set(b.id, `${b.title} (@${b.name})`);
      map.set(b.name, `${b.title} (@${b.name})`);
    }
    return map;
  }, [bots]);

  const syncForm = React.useCallback((b: BotInfo) => {
    setTitle(b.title);
    setModelProfileId(String(b.model_profile_id));
    setAutonomy(b.autonomy || "bounded");
    setMaxConcurrentRuns(String(b.max_concurrent_runs));
    setDailyTokenBudget(String(b.daily_token_budget));
    setLaunchTokenCap(String(b.launch_token_cap));
    setPublicApproval(Boolean(b.public_launch_requires_approval));
    setSoul(b.soul);
    setSaveError("");
  }, []);

  const loadDetail = React.useCallback(
    async (id: string, signal?: AbortSignal) => {
      setLoading(true);
      try {
        const [detailRes, mailsRes] = await Promise.all([
          api.botDetail(id, signal),
          api.botMails(id, signal).catch(() => ({ items: [] })),
        ]);
        if (signal?.aborted) return;
        syncForm(detailRes.bot);
        setMemories(detailRes.memories ?? []);
        setRuns(detailRes.runs ?? []);
        setMails(mailsRes.items ?? []);
      } catch (err) {
        if (!signal?.aborted) toast.error((err as Error).message);
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [syncForm],
  );

  React.useEffect(() => {
    if (botId) setTab("settings");
  }, [botId]);

  React.useEffect(() => {
    if (!open || !botId || refreshNonce < 0) return;
    const ac = new AbortController();
    void loadDetail(botId, ac.signal);
    return () => ac.abort();
  }, [open, botId, refreshNonce, loadDetail]);

  async function handleSaveSettings(e: React.FormEvent) {
    e.preventDefault();
    if (!bot) return;
    const trimmedTitle = title.trim();
    if (!trimmedTitle) {
      setSaveError(t("Display title is required."));
      return;
    }
    setSaving(true);
    setSaveError("");
    try {
      const updated = await api.updateBot(bot.id, {
        title: trimmedTitle,
        model_profile_id: Number(modelProfileId) || 0,
        autonomy,
        max_concurrent_runs: Math.max(0, Math.trunc(Number(maxConcurrentRuns) || 0)),
        daily_token_budget: Math.max(0, Math.trunc(Number(dailyTokenBudget) || 0)),
        launch_token_cap: Math.max(0, Math.trunc(Number(launchTokenCap) || 0)),
        public_launch_requires_approval: publicApproval,
        soul,
      });
      toast.success(t("Saved settings for {title}", { title: updated.title }));
      syncForm(updated);
      onBotUpdated(updated);
    } catch (err) {
      const msg = (err as Error).message;
      setSaveError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  async function handleDeleteBot() {
    if (!bot) return;
    setDeleting(true);
    try {
      await api.deleteBot(bot.id);
      toast.success(t("Deleted Bot {title}", { title: bot.title }));
      setDeleteOpen(false);
      onOpenChange(false);
      onBotDeleted(bot.id);
    } catch (err) {
      toast.error((err as Error).message);
      setDeleteOpen(false);
    } finally {
      setDeleting(false);
    }
  }

  async function handleAddMemory(e: React.FormEvent) {
    e.preventDefault();
    if (!bot) return;
    const fact = newFact.trim();
    if (!fact) {
      toast.error(t("Enter a memory fact first"));
      return;
    }
    setAddingMemory(true);
    try {
      await api.addBotMemory(bot.id, fact);
      setNewFact("");
      toast.success(t("Memory added"));
      const memRes = await api.botMemories(bot.id);
      setMemories(memRes.items);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setAddingMemory(false);
    }
  }

  async function handleDeleteMemory(memoryId: number) {
    if (!bot) return;
    setDeletingMemoryId(memoryId);
    try {
      await api.deleteBotMemory(bot.id, memoryId);
      setMemories((prev) => prev.filter((m) => m.id !== memoryId));
      toast.success(t("Memory deleted"));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setDeletingMemoryId(null);
    }
  }

  const RoleIcon = botRoleIcon(bot?.role_template ?? "custom");

  return (
    <>
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent side="right" className="flex w-full flex-col p-0 sm:max-w-lg">
          <SheetHeader className="border-b px-4 py-3">
            <div className="flex items-center gap-2 pr-6">
              <div className="bg-muted flex size-8 shrink-0 items-center justify-center rounded-md border">
                <RoleIcon className={cn("size-4", botRoleIconColorClass(bot?.role_template ?? "custom"))} />
              </div>
              <div className="min-w-0 flex-1">
                <SheetTitle className="flex items-center gap-2 truncate text-sm">
                  <span className="truncate">{bot ? bot.title : t("Bot details & settings")}</span>
                  {bot && (
                    <Badge
                      variant="outline"
                      className={cn("shrink-0 text-[10px]", botRoleBadgeClass(bot.role_template))}
                    >
                      {botRoleLabel(bot.role_template)}
                    </Badge>
                  )}
                </SheetTitle>
                <SheetDescription className="truncate font-mono text-xs">
                  {bot ? `@${bot.name} · ${t("{count} turns", { count: bot.turns_total })}` : ""}
                </SheetDescription>
              </div>
            </div>
          </SheetHeader>

          {!bot ? null : (
            <Tabs value={tab} onValueChange={setTab} className="flex min-h-0 flex-1 flex-col">
              <div className="border-b px-4 pt-2 pb-2">
                <TabsList className="grid w-full grid-cols-4">
                  <TabsTrigger value="settings" className="gap-1 text-xs">
                    <Settings2Icon className="size-3 shrink-0" />
                    <span className="truncate">{t("Basic settings")}</span>
                  </TabsTrigger>
                  <TabsTrigger value="memory" className="gap-1 text-xs">
                    <BrainIcon className="size-3 shrink-0" />
                    <span className="truncate">{t("Bot memory")}</span>
                  </TabsTrigger>
                  <TabsTrigger value="mails" className="gap-1 text-xs">
                    <MailIcon className="size-3 shrink-0" />
                    <span className="truncate">{t("Collaboration mail")}</span>
                  </TabsTrigger>
                  <TabsTrigger value="runs" className="gap-1 text-xs">
                    <PlayCircleIcon className="size-3 shrink-0" />
                    <span className="truncate">{t("Related runs")}</span>
                  </TabsTrigger>
                </TabsList>
              </div>

              <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
                {loading && (
                  <div className="text-muted-foreground mb-3 flex items-center gap-1.5 text-xs">
                    <Loader2Icon className="size-3.5 animate-spin" />
                    <span>{t("Syncing Bot details…")}</span>
                  </div>
                )}

                {/* Tab 1: Basic Settings */}
                <TabsContent value="settings" className="mt-0 space-y-4">
                  <form onSubmit={(e) => void handleSaveSettings(e)} className="grid gap-3.5">
                    {saveError && (
                      <Alert variant="destructive">
                        <AlertCircleIcon />
                        <AlertDescription>{saveError}</AlertDescription>
                      </Alert>
                    )}

                    <div className="grid gap-1.5">
                      <Label htmlFor="bot-detail-title">{t("Display name")}</Label>
                      <Input
                        id="bot-detail-title"
                        value={title}
                        disabled={saving}
                        onChange={(e) => setTitle(e.target.value)}
                      />
                    </div>

                    <div className="grid gap-3 sm:grid-cols-2">
                      <div className="grid gap-1.5">
                        <Label htmlFor="bot-detail-model">{t("Model profile")}</Label>
                        <Select value={modelProfileId} disabled={saving} onValueChange={setModelProfileId}>
                          <SelectTrigger id="bot-detail-model" className="w-full">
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
                        <Label htmlFor="bot-detail-autonomy">{t("Autonomy mode")}</Label>
                        <Select value={autonomy} disabled={saving} onValueChange={setAutonomy}>
                          <SelectTrigger id="bot-detail-autonomy" className="w-full">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            <SelectItem value="bounded">{t("Bounded (auto within quotas)")}</SelectItem>
                            <SelectItem value="supervised">{t("Supervised (approve every run)")}</SelectItem>
                          </SelectContent>
                        </Select>
                      </div>
                    </div>

                    <div className="grid gap-3 sm:grid-cols-3">
                      <div className="grid gap-1.5">
                        <Label htmlFor="bot-detail-conc">{t("Max concurrent runs")}</Label>
                        <Input
                          id="bot-detail-conc"
                          type="number"
                          min={0}
                          max={32}
                          value={maxConcurrentRuns}
                          disabled={saving}
                          onChange={(e) => setMaxConcurrentRuns(e.target.value)}
                        />
                      </div>
                      <div className="grid gap-1.5">
                        <Label htmlFor="bot-detail-daily">{t("Daily token budget")}</Label>
                        <Input
                          id="bot-detail-daily"
                          type="number"
                          min={0}
                          value={dailyTokenBudget}
                          disabled={saving}
                          onChange={(e) => setDailyTokenBudget(e.target.value)}
                        />
                      </div>
                      <div className="grid gap-1.5">
                        <Label htmlFor="bot-detail-cap">{t("Launch token cap")}</Label>
                        <Input
                          id="bot-detail-cap"
                          type="number"
                          min={0}
                          value={launchTokenCap}
                          disabled={saving}
                          onChange={(e) => setLaunchTokenCap(e.target.value)}
                        />
                      </div>
                    </div>

                    <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                      <div className="grid gap-0.5">
                        <Label htmlFor="bot-detail-public-approval" className="cursor-pointer text-xs font-medium">
                          {t("Require approval for public egress runs")}
                        </Label>
                        <p className="text-muted-foreground text-[11px]">
                          {t("Always request owner approval before starting public egress runs.")}
                        </p>
                      </div>
                      <Switch
                        id="bot-detail-public-approval"
                        checked={publicApproval}
                        disabled={saving}
                        onCheckedChange={setPublicApproval}
                      />
                    </div>

                    <div className="grid gap-1.5">
                      <Label htmlFor="bot-detail-soul">{t("Role persona (Soul)")}</Label>
                      <Textarea
                        id="bot-detail-soul"
                        rows={7}
                        value={soul}
                        disabled={saving}
                        onChange={(e) => setSoul(e.target.value)}
                        className="text-xs leading-relaxed"
                      />
                      <p className="text-muted-foreground text-[11px]">
                        {t(
                          "Platform safety floor is enforced in code; customize role style and workflow preferences here.",
                        )}
                      </p>
                    </div>

                    <div className="flex items-center gap-2 pt-1">
                      <Button type="submit" size="sm" disabled={saving}>
                        {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                        {saving ? t("Saving…") : t("Save")}
                      </Button>
                    </div>
                  </form>

                  {!bot.is_chief && (
                    <>
                      <Separator />
                      <div className="rounded-lg border border-red-500/30 bg-red-500/5 p-3">
                        <div className="flex items-center justify-between gap-3">
                          <div className="grid gap-0.5">
                            <p className="text-xs font-semibold text-red-700 dark:text-red-400">{t("Danger zone")}</p>
                            <p className="text-muted-foreground text-[11px]">
                              {t("Deleting a Bot removes its configuration and memory. Active runs must finish first.")}
                            </p>
                          </div>
                          <Button type="button" size="xs" variant="destructive" onClick={() => setDeleteOpen(true)}>
                            <Trash2Icon className="size-3.5" />
                            {t("Delete this Bot")}
                          </Button>
                        </div>
                      </div>
                    </>
                  )}
                </TabsContent>

                {/* Tab 2: Memory */}
                <TabsContent value="memory" className="mt-0 space-y-3">
                  <form onSubmit={(e) => void handleAddMemory(e)} className="flex items-center gap-2">
                    <Input
                      value={newFact}
                      disabled={addingMemory}
                      onChange={(e) => setNewFact(e.target.value)}
                      placeholder={t("Add a long-term fact (no secrets)…")}
                      className="min-w-0 flex-1 text-xs"
                    />
                    <Button type="submit" size="sm" disabled={addingMemory || !newFact.trim()}>
                      {addingMemory ? (
                        <Loader2Icon className="size-3.5 animate-spin" />
                      ) : (
                        <PlusIcon className="size-3.5" />
                      )}
                      {t("Add memory")}
                    </Button>
                  </form>

                  {memories.length === 0 ? (
                    <div className="text-muted-foreground rounded-lg border border-dashed py-8 text-center text-xs">
                      {t("No memories stored for this Bot yet.")}
                    </div>
                  ) : (
                    <div className="space-y-2">
                      {memories.map((mem) => (
                        <div
                          key={mem.id}
                          className="bg-card flex items-start justify-between gap-2 rounded-lg border p-2.5 text-xs"
                        >
                          <div className="min-w-0 flex-1 space-y-1">
                            <p className="leading-relaxed break-words">{mem.fact}</p>
                            <div className="text-muted-foreground flex flex-wrap items-center gap-2 font-mono text-[10px]">
                              {mem.source && <span>{mem.source}</span>}
                              <span>{formatRelativeTime(mem.created_at)}</span>
                            </div>
                          </div>
                          <Button
                            type="button"
                            size="icon-xs"
                            variant="ghost"
                            disabled={deletingMemoryId === mem.id}
                            aria-label={t("Delete memory")}
                            onClick={() => void handleDeleteMemory(mem.id)}
                            className="text-muted-foreground hover:text-destructive shrink-0"
                          >
                            {deletingMemoryId === mem.id ? (
                              <Loader2Icon className="size-3.5 animate-spin" />
                            ) : (
                              <Trash2Icon className="size-3.5" />
                            )}
                          </Button>
                        </div>
                      ))}
                    </div>
                  )}
                </TabsContent>

                {/* Tab 3: Collaboration Mail */}
                <TabsContent value="mails" className="mt-0 space-y-2.5">
                  {mails.length === 0 ? (
                    <div className="text-muted-foreground rounded-lg border border-dashed py-8 text-center text-xs">
                      {t("No collaboration mail exchanged yet.")}
                    </div>
                  ) : (
                    mails.map((mail) => (
                      <div key={mail.id} className="bg-card space-y-1.5 rounded-lg border p-3 text-xs">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-medium">{botNameMap.get(mail.from_bot) ?? mail.from_bot}</span>
                          <ArrowRightIcon className="text-muted-foreground size-3 shrink-0" aria-hidden="true" />
                          <span className="font-medium">{botNameMap.get(mail.to_bot) ?? mail.to_bot}</span>
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant="secondary" className="font-mono text-[10px]">
                            {mail.kind}
                          </Badge>
                          <Badge variant="outline" className="font-mono text-[10px]">
                            {mail.status}
                          </Badge>
                          {mail.requires_action && (
                            <Badge
                              variant="outline"
                              className="border-amber-500/40 bg-amber-500/10 text-[10px] text-amber-800 dark:text-amber-300"
                            >
                              {t("Action needed")}
                            </Badge>
                          )}
                          {mail.item_id && (
                            <Badge variant="outline" className="font-mono text-[10px]">
                              {mail.item_id}
                            </Badge>
                          )}
                          <span className="text-muted-foreground ml-auto font-mono text-[10px]">
                            {formatShortDateTime(mail.created_at, { seconds: false })}
                          </span>
                        </div>
                        <p className="text-muted-foreground leading-relaxed whitespace-pre-wrap">{mail.body}</p>
                      </div>
                    ))
                  )}
                </TabsContent>

                {/* Tab 4: Related Runs */}
                <TabsContent value="runs" className="mt-0 space-y-2">
                  {runs.length === 0 ? (
                    <div className="text-muted-foreground rounded-lg border border-dashed py-8 text-center text-xs">
                      {t("No runs owned by this Bot yet.")}
                    </div>
                  ) : (
                    runs.map((run) => (
                      <Link
                        key={run.id}
                        prefetch={false}
                        href={`/runs/detail?id=${encodeURIComponent(run.id)}`}
                        className="bg-card hover:bg-muted/40 block space-y-1.5 rounded-lg border p-3 text-xs transition-colors"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <div className="flex min-w-0 items-center gap-1.5">
                            <StatusBadge domain="task" value={run.status} dot />
                            <span className="truncate font-mono font-medium">{run.target}</span>
                            <span className="text-muted-foreground shrink-0 font-mono text-[11px]">#{run.run_seq}</span>
                          </div>
                          <ExternalLinkIcon className="text-muted-foreground size-3.5 shrink-0" aria-hidden="true" />
                        </div>
                        {(run.summary || run.objective) && (
                          <p className="text-muted-foreground line-clamp-2 leading-snug">
                            {run.summary || run.objective}
                          </p>
                        )}
                        <div className="text-muted-foreground flex items-center justify-between font-mono text-[10px]">
                          <span>{run.id.slice(0, 18)}</span>
                          <span>{formatRelativeTime(run.created_at)}</span>
                        </div>
                      </Link>
                    ))
                  )}
                </TabsContent>
              </div>
            </Tabs>
          )}
        </SheetContent>
      </Sheet>

      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete Bot?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {bot
                ? t("This will permanently remove Bot {title} (@{name}) and its memories.", {
                    title: bot.title,
                    name: bot.name,
                  })
                : ""}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void handleDeleteBot();
              }}
            >
              {deleting ? t("Deleting…") : t("Delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
