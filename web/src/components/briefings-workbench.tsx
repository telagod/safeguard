"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ArrowUpRightIcon,
  BotIcon,
  ChevronDownIcon,
  ChevronUpIcon,
  DownloadIcon,
  EyeIcon,
  EyeOffIcon,
  FlaskConicalIcon,
  Loader2Icon,
  MessageSquareIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
  SparklesIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { FindingDeepenDialog, type FindingDeepenTarget } from "@/components/finding-deepen-dialog";
import { PlaintextNotice } from "@/components/plaintext-notice";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { BriefingCard, BriefingCardResponse, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

const KIND_ORDER = [
  "credential",
  "api_key",
  "token",
  "exposed_data",
  "admin_access",
  "service_exposure",
  "vulnerability",
  "info_leak",
  "other",
];

const KIND_META: Record<string, { label: () => string; badgeClass: string }> = {
  credential: {
    label: () => t("Credential"),
    badgeClass: "border-rose-500/35 bg-rose-500/10 text-rose-600 dark:text-rose-300",
  },
  api_key: {
    label: () => t("API Key"),
    badgeClass: "border-orange-500/35 bg-orange-500/10 text-orange-600 dark:text-orange-300",
  },
  token: {
    label: () => t("Token"),
    badgeClass: "border-amber-500/35 bg-amber-500/10 text-amber-600 dark:text-amber-300",
  },
  exposed_data: {
    label: () => t("Exposed Data"),
    badgeClass: "border-sky-500/35 bg-sky-500/10 text-sky-600 dark:text-sky-300",
  },
  admin_access: {
    label: () => t("Admin Access"),
    badgeClass: "border-violet-500/35 bg-violet-500/10 text-violet-600 dark:text-violet-300",
  },
  service_exposure: {
    label: () => t("Service Exposure"),
    badgeClass: "border-cyan-500/35 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300",
  },
  vulnerability: {
    label: () => t("Vulnerability"),
    badgeClass: "border-red-500/35 bg-red-500/10 text-red-600 dark:text-red-300",
  },
  info_leak: {
    label: () => t("Info Leak"),
    badgeClass: "border-slate-500/35 bg-slate-500/10 text-slate-600 dark:text-slate-300",
  },
  other: {
    label: () => t("Other"),
    badgeClass: "border-border bg-muted text-muted-foreground",
  },
};

const VERDICT_META: Record<string, { label: () => string; badgeClass: string }> = {
  confirmed: {
    label: () => t("Confirmed"),
    badgeClass: "border-emerald-500/40 bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
  },
  limited: {
    label: () => t("Limited"),
    badgeClass: "border-amber-500/40 bg-amber-500/12 text-amber-600 dark:text-amber-300",
  },
};

const VALUE_META: Record<string, { label: () => string; badgeClass: string }> = {
  high: {
    label: () => t("High value"),
    badgeClass: "border-rose-500/40 bg-rose-500/12 text-rose-600 dark:text-rose-300",
  },
  medium: {
    label: () => t("Medium value"),
    badgeClass: "border-amber-500/40 bg-amber-500/12 text-amber-600 dark:text-amber-300",
  },
  low: {
    label: () => t("Low value"),
    badgeClass: "border-border bg-muted text-muted-foreground",
  },
};

function kindMeta(kind: string) {
  return KIND_META[kind] ?? KIND_META.other;
}

function verdictMeta(verdict: string) {
  return VERDICT_META[verdict] ?? VERDICT_META.confirmed;
}

function valueMeta(value: string) {
  return VALUE_META[value] ?? VALUE_META.low;
}

function confidenceLabel(level: string): string {
  if (level === "high") return t("high");
  if (level === "medium") return t("medium");
  return t("low");
}

function maskSecret(secret: string): string {
  if (!secret) return "";
  if (secret.length <= 8) return "••••••••";
  return `${secret.slice(0, 4)}••••••••${secret.slice(-4)}`;
}

function triggerFileDownload(filename: string, content: string, mime: string) {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export function BriefingsWorkbench() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const rawFindingParam = searchParams.get("finding_id") ?? "";
  const rawTaskParam = searchParams.get("task_id") ?? "";
  const rawKindParam = searchParams.get("kind") ?? "";
  const rawValueParam = searchParams.get("value") ?? "";
  const rawVerdictParam = searchParams.get("verdict") ?? "";
  const rawQueryParam = searchParams.get("q") ?? "";
  const initFindingId = /^\d+$/.test(rawFindingParam) && Number(rawFindingParam) > 0 ? rawFindingParam : "";
  const initTaskId = /^\d+$/.test(rawTaskParam) ? rawTaskParam : "all";

  const [data, setData] = React.useState<BriefingCardResponse | null>(null);
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [findingIdFilter, setFindingIdFilter] = React.useState<string>(initFindingId);
  const [taskIdFilter, setTaskIdFilter] = React.useState<string>(initTaskId);
  const [kindFilter, setKindFilter] = React.useState<string>(rawKindParam || "all");
  const [valueFilter, setValueFilter] = React.useState<string>(rawValueParam || "all");
  const [verdictFilter, setVerdictFilter] = React.useState<string>(rawVerdictParam || "all");
  const [searchInput, setSearchInput] = React.useState(rawQueryParam);
  const [debouncedQuery, setDebouncedQuery] = React.useState(rawQueryParam.trim());
  const [loading, setLoading] = React.useState(true);
  const [curating, setCurating] = React.useState(false);
  const [chattingKey, setChattingKey] = React.useState<string | null>(null);
  const [pendingKeys, setPendingKeys] = React.useState<Set<string>>(() => new Set());
  const [revealedKeys, setRevealedKeys] = React.useState<Set<string>>(() => new Set());
  const [expandedEvidence, setExpandedEvidence] = React.useState<Set<string>>(() => new Set());
  const [deepenTarget, setDeepenTarget] = React.useState<FindingDeepenTarget | null>(null);

  const searchKey = searchParams.toString();
  const prevSearchKeyRef = React.useRef(searchKey);

  React.useEffect(() => {
    if (prevSearchKeyRef.current === searchKey) return;
    prevSearchKeyRef.current = searchKey;
    const fRaw = searchParams.get("finding_id") ?? "";
    setFindingIdFilter(/^\d+$/.test(fRaw) && Number(fRaw) > 0 ? fRaw : "");
    const tRaw = searchParams.get("task_id") ?? "";
    setTaskIdFilter(/^\d+$/.test(tRaw) ? tRaw : "all");
    setKindFilter(searchParams.get("kind") || "all");
    setValueFilter(searchParams.get("value") || "all");
    setVerdictFilter(searchParams.get("verdict") || "all");
    const qRaw = searchParams.get("q") ?? "";
    setSearchInput(qRaw);
    setDebouncedQuery(qRaw.trim());
  }, [searchKey, searchParams]);

  React.useEffect(() => {
    const id = setTimeout(() => setDebouncedQuery(searchInput.trim()), 250);
    return () => clearTimeout(id);
  }, [searchInput]);

  React.useEffect(() => {
    api
      .tasks()
      .then((r) => setTasks(r.tasks ?? []))
      .catch(() => setTasks([]));
  }, []);

  const load = React.useCallback(
    (silent = false) => {
      if (!silent) setLoading(true);
      api
        .briefingCards({
          task_id: taskIdFilter !== "all" ? Number(taskIdFilter) : undefined,
          finding_id: findingIdFilter ? Number(findingIdFilter) : undefined,
          kind: kindFilter !== "all" ? kindFilter : undefined,
          value: valueFilter !== "all" ? valueFilter : undefined,
          verdict: verdictFilter !== "all" ? verdictFilter : undefined,
          q: debouncedQuery || undefined,
        })
        .then((res) => setData(res))
        .catch((e) => toast.error((e as Error).message))
        .finally(() => {
          if (!silent) setLoading(false);
        });
    },
    [taskIdFilter, findingIdFilter, kindFilter, valueFilter, verdictFilter, debouncedQuery],
  );

  React.useEffect(() => {
    load(false);
  }, [load]);

  const queueRunning = Boolean(data?.queue?.running);
  React.useEffect(() => {
    if (!curating && !queueRunning) return;
    const timer = setInterval(() => load(true), 3000);
    return () => clearInterval(timer);
  }, [curating, queueRunning, load]);

  React.useEffect(() => {
    if (curating && data && !data.queue?.running) {
      setCurating(false);
      load(true);
    }
  }, [curating, data, load]);

  async function runCurate() {
    setCurating(true);
    try {
      const res = await api.curateBriefings({
        task_id: taskIdFilter !== "all" ? Number(taskIdFilter) : undefined,
        finding_id: findingIdFilter ? Number(findingIdFilter) : undefined,
      });
      toast.success(t("AI curation started"));
      if (res.queue && !res.queue.running) setCurating(false);
      load(true);
    } catch (e) {
      setCurating(false);
      toast.error((e as Error).message);
    }
  }

  async function verifyWithAgent(card: BriefingCard) {
    setPendingKeys((prev) => {
      const next = new Set(prev);
      next.add(card.dedup_key);
      return next;
    });
    try {
      const res = await api.verifyLootItem({
        finding_id: card.finding_id,
        secret_sha16: card.secret_sha16 ? card.secret_sha16 : undefined,
        dedup_key: card.dedup_key,
        mode: "agent",
      });
      toast.success(
        t("Agent verification {status}", { status: res.status || "queued" }),
        res.conversation_id
          ? {
              action: {
                label: t("View session"),
                onClick: () => router.push(`/chat?c=${res.conversation_id}`),
              },
            }
          : undefined,
      );
      load(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setPendingKeys((prev) => {
        const next = new Set(prev);
        next.delete(card.dedup_key);
        return next;
      });
    }
  }

  async function openFindingChat(card: BriefingCard) {
    setChattingKey(card.dedup_key);
    try {
      const res = await api.startFindingChat(card.finding_id, {
        secret_sha16: card.secret_sha16 ? card.secret_sha16 : undefined,
        dedup_key: card.dedup_key,
      });
      router.push(`/chat?c=${res.conversation.id}`);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setChattingKey((prev) => (prev === card.dedup_key ? null : prev));
    }
  }

  function toggleReveal(key: string) {
    setRevealedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  function toggleEvidence(key: string) {
    setExpandedEvidence((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  const cards = data?.cards ?? [];
  const summary = data?.summary;

  const kindTabs = React.useMemo(() => {
    const byKind = summary?.by_kind ?? {};
    const present = KIND_ORDER.filter((k) => (byKind[k] ?? 0) > 0);
    for (const k of Object.keys(byKind)) {
      if ((byKind[k] ?? 0) > 0 && !present.includes(k)) present.push(k);
    }
    return present;
  }, [summary]);

  function exportCards(format: "txt" | "json") {
    if (cards.length === 0) {
      toast.info(t("Nothing to export in the current view"));
      return;
    }
    const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-");
    if (format === "json") {
      const payload = cards.map((c) => ({
        finding_id: c.finding_id,
        verdict: c.verdict,
        kind: c.kind,
        category: c.category || undefined,
        provider: c.provider || undefined,
        title: c.title,
        what: c.what,
        capability: c.capability,
        evidence: c.evidence,
        target: c.target || undefined,
        secret: c.secret_plain || undefined,
        verify_cmd: c.verify_cmd || undefined,
        value: c.value,
        value_reason: c.value_reason || undefined,
        confidence: c.confidence,
        next_step: c.next_step || undefined,
      }));
      triggerFileDownload(`briefing-cards-${stamp}.json`, JSON.stringify(payload, null, 2), "application/json");
      return;
    }
    const lines: string[] = [];
    for (const c of cards) {
      lines.push(
        `[${verdictMeta(c.verdict).label()} · ${kindMeta(c.kind).label()} · ${valueMeta(c.value).label()}] ${c.title}`,
      );
      if (c.what) lines.push(`  ${t("What it is")}: ${c.what}`);
      if (c.capability) lines.push(`  ${t("What it can do")}: ${c.capability}`);
      if (c.evidence) lines.push(`  ${t("Evidence")}: ${c.evidence}`);
      if (c.target) lines.push(`  ${t("Target")}: ${c.target}`);
      if (c.secret_plain) lines.push(`  ${t("Secret")}: ${c.secret_plain}`);
      if (c.verify_cmd) lines.push(`  ${t("Verify command")}: ${c.verify_cmd}`);
      if (c.next_step) lines.push(`  ${t("Next step")}: ${c.next_step}`);
      lines.push(`  #${c.finding_id}`);
      lines.push("");
    }
    triggerFileDownload(`briefing-cards-${stamp}.txt`, lines.join("\n"), "text/plain;charset=utf-8");
  }

  function renderCards() {
    if (loading && !data) {
      return (
        <Card className="p-8 text-center text-muted-foreground text-sm">
          <Loader2Icon className="mx-auto mb-2 size-5 animate-spin" />
          {t("Loading briefing cards...")}
        </Card>
      );
    }
    if (cards.length === 0) {
      return (
        <Card className="p-8 text-center text-muted-foreground text-sm">
          {t("No confirmed results yet. Click AI Curate to review findings.")}
        </Card>
      );
    }
    return (
      <div className="space-y-3">
        {cards.map((card) => {
          const vm = verdictMeta(card.verdict);
          const km = kindMeta(card.kind);
          const vam = valueMeta(card.value);
          const isSecret = Boolean(card.secret_plain);
          const revealed = revealedKeys.has(card.dedup_key);
          const evidenceExpanded = expandedEvidence.has(card.dedup_key);
          const evidenceLong = card.evidence.length > 320;
          const isVerifying = Boolean(pendingKeys.has(card.dedup_key));
          return (
            <Card key={card.dedup_key} className="overflow-hidden">
              <div className="flex flex-wrap items-start justify-between gap-2 border-b bg-muted/20 px-4 py-3">
                <div className="min-w-0 flex-1 space-y-1.5">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge variant="outline" className={cn("shrink-0 text-[10px]", vm.badgeClass)}>
                      {vm.label()}
                    </Badge>
                    <Badge variant="outline" className={cn("shrink-0 text-[10px]", km.badgeClass)}>
                      {km.label()}
                    </Badge>
                    <Badge variant="outline" className={cn("shrink-0 text-[10px]", vam.badgeClass)}>
                      {vam.label()}
                    </Badge>
                    {card.provider && (
                      <span className="font-mono text-[11px] text-muted-foreground">{card.provider}</span>
                    )}
                    {card.confidence && (
                      <span className="text-[10px] text-muted-foreground">
                        {t("Confidence")}: {confidenceLabel(card.confidence)}
                      </span>
                    )}
                  </div>
                  <h3 className="font-semibold text-sm leading-snug [overflow-wrap:anywhere]">{card.title}</h3>
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <Link
                    href={`/function/findings/detail?id=${card.finding_id}`}
                    className="inline-flex items-center gap-0.5 rounded border border-border/60 bg-muted/40 px-1.5 py-0.5 font-mono text-[10px] text-primary hover:underline"
                  >
                    #{card.finding_id}
                    <ArrowUpRightIcon className="size-2.5" />
                  </Link>
                  <CopyButton
                    text={card.secret_plain || card.target || card.title}
                    label=""
                    size="sm"
                    variant="ghost"
                    className="h-6 px-1.5"
                  />
                </div>
              </div>

              <div className="space-y-3 px-4 py-3 text-xs">
                <div className="grid gap-2 sm:grid-cols-2">
                  <div className="min-w-0">
                    <div className="mb-0.5 font-medium text-[10px] text-muted-foreground uppercase tracking-wide">
                      {t("What it is")}
                    </div>
                    <p className="leading-relaxed [overflow-wrap:anywhere]">{card.what || "—"}</p>
                  </div>
                  <div className="min-w-0">
                    <div className="mb-0.5 font-medium text-[10px] text-muted-foreground uppercase tracking-wide">
                      {t("What it can do")}
                    </div>
                    <p className="leading-relaxed [overflow-wrap:anywhere]">{card.capability || "—"}</p>
                  </div>
                </div>

                <div className="space-y-2 rounded-md border bg-muted/25 px-3 py-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-[10px] text-muted-foreground uppercase tracking-wide">
                      {t("Evidence")}
                    </span>
                    {evidenceLong && (
                      <button
                        type="button"
                        onClick={() => toggleEvidence(card.dedup_key)}
                        className="inline-flex items-center gap-0.5 text-[10px] text-primary hover:underline"
                      >
                        {evidenceExpanded ? t("Collapse") : t("Expand")}
                        {evidenceExpanded ? (
                          <ChevronUpIcon className="size-2.5" />
                        ) : (
                          <ChevronDownIcon className="size-2.5" />
                        )}
                      </button>
                    )}
                  </div>
                  <p
                    className={cn(
                      "whitespace-pre-wrap break-words font-mono text-[11px] text-muted-foreground leading-relaxed",
                      !evidenceExpanded && evidenceLong && "line-clamp-4",
                    )}
                  >
                    {card.evidence || "—"}
                  </p>

                  {card.target && (
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span className="shrink-0 text-[10px] text-muted-foreground">{t("Target")}:</span>
                      <code className="min-w-0 flex-1 truncate rounded bg-background/70 px-1.5 py-0.5 font-mono text-[11px]">
                        {card.target}
                      </code>
                      <CopyButton text={card.target} label="" size="sm" variant="ghost" className="h-6 px-1.5" />
                    </div>
                  )}
                  {isSecret && (
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span className="shrink-0 text-[10px] text-muted-foreground">{t("Secret")}:</span>
                      <code className="min-w-0 flex-1 select-all truncate rounded bg-background/70 px-1.5 py-0.5 font-mono text-[11px]">
                        {revealed ? card.secret_plain : maskSecret(card.secret_plain ?? "")}
                      </code>
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="ghost"
                        className="size-6 shrink-0"
                        onClick={() => toggleReveal(card.dedup_key)}
                        title={revealed ? t("Mask") : t("Reveal")}
                      >
                        {revealed ? <EyeOffIcon className="size-3" /> : <EyeIcon className="size-3" />}
                      </Button>
                      <CopyButton
                        text={card.secret_plain ?? ""}
                        label=""
                        size="sm"
                        variant="ghost"
                        className="h-6 px-1.5"
                      />
                    </div>
                  )}
                  {card.verify_cmd && (
                    <div className="flex min-w-0 items-center gap-1.5">
                      <span className="shrink-0 text-[10px] text-muted-foreground">{t("Verify command")}:</span>
                      <code className="min-w-0 flex-1 truncate rounded bg-background/70 px-1.5 py-0.5 font-mono text-[11px]">
                        {card.verify_cmd}
                      </code>
                      <CopyButton text={card.verify_cmd} label="" size="sm" variant="ghost" className="h-6 px-1.5" />
                    </div>
                  )}
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                    {card.value_reason && (
                      <span className="min-w-0 [overflow-wrap:anywhere]">
                        <span className="font-medium">{t("Value reason")}:</span> {card.value_reason}
                      </span>
                    )}
                    {card.next_step && (
                      <span className="min-w-0 [overflow-wrap:anywhere]">
                        <span className="font-medium">{t("Next step")}:</span> {card.next_step}
                      </span>
                    )}
                  </div>
                  <div className="flex shrink-0 flex-wrap items-center gap-1">
                    <Button
                      size="sm"
                      variant="secondary"
                      className="h-6 px-2 text-[11px]"
                      disabled={isVerifying}
                      onClick={() => verifyWithAgent(card)}
                    >
                      {isVerifying ? <Loader2Icon className="size-3 animate-spin" /> : <BotIcon className="size-3" />}
                      {isVerifying ? t("Verifying...") : t("Agent Verify")}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 px-2 text-[11px]"
                      disabled={chattingKey === card.dedup_key}
                      onClick={() => openFindingChat(card)}
                    >
                      {chattingKey === card.dedup_key ? (
                        <Loader2Icon className="size-3 animate-spin" />
                      ) : (
                        <MessageSquareIcon className="size-3" />
                      )}
                      {t("Chat")}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 px-2 text-[11px]"
                      onClick={() =>
                        setDeepenTarget({
                          finding_id: String(card.finding_id),
                          task_id: card.task_id ? String(card.task_id) : undefined,
                          name: card.finding_name || card.title,
                          vulnclass: card.category || "",
                          finding_category: card.category,
                        })
                      }
                    >
                      <FlaskConicalIcon className="size-3" />
                      {t("Deepen")}
                    </Button>
                  </div>
                </div>
              </div>
            </Card>
          );
        })}
      </div>
    );
  }

  return (
    <div className="space-y-4 pb-8">
      <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="flex items-center gap-2 font-semibold text-xl">
              <ShieldCheckIcon className="size-5 text-emerald-500" />
              {t("Action Briefings")}
            </h1>
            {(curating || queueRunning) && (
              <Badge
                variant="outline"
                className="gap-1.5 border-sky-500/40 bg-sky-500/10 text-sky-600 text-xs dark:text-sky-300"
              >
                <Loader2Icon className="size-3 animate-spin" />
                {t("AI curating… {curated} done · {remaining} left", {
                  curated: data?.queue?.curated ?? 0,
                  remaining: data?.queue?.remaining ?? summary?.pending_curation ?? 0,
                })}
              </Badge>
            )}
          </div>
          <p className="mt-0.5 text-muted-foreground text-xs">
            {t("AI-curated confirmed results only. Unverified items are excluded.")}
          </p>
          {summary && (
            <p className="mt-0.5 text-[11px] text-muted-foreground">
              {t("{confirmed} confirmed · {limited} limited · {pending} pending curation", {
                confirmed: summary.confirmed,
                limited: summary.limited,
                pending: summary.pending_curation,
              })}
            </p>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {findingIdFilter && (
            <Badge variant="secondary" className="h-8 gap-1.5 px-2.5 text-xs">
              <span>{t("Finding #{id}", { id: findingIdFilter })}</span>
              <button
                type="button"
                onClick={() => setFindingIdFilter("")}
                className="rounded-sm opacity-70 hover:opacity-100"
                aria-label={t("Clear finding filter")}
              >
                <XIcon className="size-3" />
              </button>
            </Badge>
          )}
          <div className="relative w-52">
            <SearchIcon className="pointer-events-none absolute top-2.5 left-2.5 size-3.5 text-muted-foreground" />
            <Input
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder={t("Filter title, target, provider, #id...")}
              className="h-8 pl-8 text-xs"
            />
          </div>

          <Select value={taskIdFilter} onValueChange={setTaskIdFilter}>
            <SelectTrigger className="h-8 w-44 text-xs">
              <SelectValue placeholder={t("All tasks")} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All tasks")}</SelectItem>
              {tasks.map((tk) => (
                <SelectItem key={tk.id} value={String(tk.id)}>
                  #{tk.id} {tk.name || tk.description}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <Button size="sm" onClick={runCurate} disabled={curating || queueRunning}>
            {curating || queueRunning ? (
              <Loader2Icon className="size-3.5 animate-spin" />
            ) : (
              <SparklesIcon className="size-3.5" />
            )}
            {t("AI Curate")}
          </Button>

          <Button size="sm" variant="outline" onClick={() => exportCards("txt")}>
            <DownloadIcon className="size-3.5" />
            TXT
          </Button>
          <Button size="sm" variant="outline" onClick={() => exportCards("json")}>
            <DownloadIcon className="size-3.5" />
            JSON
          </Button>

          <Button size="sm" variant="ghost" onClick={() => load(false)} disabled={loading} title={t("Refresh")}>
            <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} />
          </Button>
        </div>
      </div>

      <PlaintextNotice />

      {/* Semantic filters: AI kind + value + verdict (no mechanical funnel layers) */}
      <div className="flex flex-wrap items-center gap-1.5">
        <button
          type="button"
          onClick={() => setKindFilter("all")}
          className={cn(
            "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 font-medium text-xs transition-colors",
            kindFilter === "all"
              ? "border-primary bg-primary text-primary-foreground"
              : "border-border bg-card text-muted-foreground hover:bg-muted/60",
          )}
        >
          {t("All kinds")}
          <span className="font-mono text-[11px] opacity-80">
            {(summary?.confirmed ?? 0) + (summary?.limited ?? 0)}
          </span>
        </button>
        {kindTabs.map((kind) => {
          const meta = kindMeta(kind);
          const active = kindFilter === kind;
          return (
            <button
              key={kind}
              type="button"
              onClick={() => setKindFilter(kind)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 font-medium text-xs transition-colors",
                active ? `${meta.badgeClass} ring-1 ring-current/30` : "border-border bg-card hover:bg-muted/60",
              )}
            >
              <span>{meta.label()}</span>
              <span className="font-mono text-[11px] opacity-80">{summary?.by_kind?.[kind] ?? 0}</span>
            </button>
          );
        })}
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        {(["all", "confirmed", "limited"] as const).map((v) => {
          const active = verdictFilter === v;
          const label = v === "all" ? t("All verdicts") : verdictMeta(v).label();
          return (
            <button
              key={v}
              type="button"
              onClick={() => setVerdictFilter(v)}
              className={cn(
                "rounded-md border px-2.5 py-1 font-medium text-xs transition-colors",
                active
                  ? "border-primary bg-primary text-primary-foreground"
                  : "border-border bg-card text-muted-foreground hover:bg-muted/60",
              )}
            >
              {label}
            </button>
          );
        })}
        <span className="mx-1 h-4 w-px bg-border" />
        {(["all", "high", "medium", "low"] as const).map((v) => {
          const active = valueFilter === v;
          const label = v === "all" ? t("All values") : valueMeta(v).label();
          return (
            <button
              key={v}
              type="button"
              onClick={() => setValueFilter(v)}
              className={cn(
                "rounded-md border px-2.5 py-1 font-medium text-xs transition-colors",
                active
                  ? "border-primary bg-primary text-primary-foreground"
                  : "border-border bg-card text-muted-foreground hover:bg-muted/60",
              )}
            >
              {label}
            </button>
          );
        })}
      </div>

      {renderCards()}

      <FindingDeepenDialog
        open={deepenTarget !== null}
        finding={deepenTarget}
        onOpenChange={(open) => {
          if (!open) setDeepenTarget(null);
        }}
        onSuccess={() => load(true)}
      />
    </div>
  );
}
