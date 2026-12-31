"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  ExternalLinkIcon,
  KeyRoundIcon,
  Loader2Icon,
  PlusIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
  SparklesIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { PageHeader } from "@/components/shell/app-shell";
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
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { httpHref } from "@/lib/http-href";
import { formatRelativeTime } from "@/lib/time";
import type { CredentialItem, CredentialStatus, CredentialsResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

const STATUS_FILTERS = ["all", "live", "invalid", "unverified"] as const;
const PAGE_SIZE = 100;

function statusBadgeStyle(status: CredentialStatus): string {
  switch (status) {
    case "live":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "invalid":
      return "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300";
    case "error":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    default:
      return "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-300";
  }
}

function statusLabel(status: CredentialStatus): string {
  switch (status) {
    case "live":
      return t("Usable");
    case "invalid":
      return t("Invalid");
    case "error":
      return t("Probe error");
    default:
      return t("Unverified");
  }
}

const CLASS_META: Record<string, { label: string; tone: "green" | "lime" | "amber" | "orange" | "red" | "slate" | "blue" }> = {
  live_callable: { label: "可用·模型可调", tone: "green" },
  live: { label: "可用", tone: "green" },
  rate_limited: { label: "限流中 (429)", tone: "amber" },
  quota_limited: { label: "配额受限", tone: "amber" },
  billing_depleted: { label: "额度耗尽 (402)", tone: "orange" },
  permission_403: { label: "权限受限 (403)", tone: "orange" },
  region_blocked: { label: "区域受限 (400)", tone: "orange" },
  revoked: { label: "已失效/吊销", tone: "red" },
  network_error: { label: "网络错误", tone: "slate" },
  proxy_blocked: { label: "代理/合规拦截", tone: "slate" },
  server_error: { label: "服务端异常 (5xx)", tone: "blue" },
  unverified: { label: "未验证", tone: "slate" },
};

const CLASS_CHIP_ORDER = [
  "live_callable",
  "live",
  "rate_limited",
  "quota_limited",
  "permission_403",
  "region_blocked",
  "billing_depleted",
  "revoked",
  "server_error",
  "network_error",
  "proxy_blocked",
  "unverified",
];

function classToneStyle(tone?: string): string {
  switch (tone) {
    case "green":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "amber":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    case "orange":
      return "border-orange-500/30 bg-orange-500/10 text-orange-700 dark:text-orange-300";
    case "red":
      return "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300";
    case "blue":
      return "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300";
    default:
      return "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-300";
  }
}

function credBadge(cred: CredentialItem): { text: string; cls: string } {
  const meta = cred.status_class ? CLASS_META[cred.status_class] : undefined;
  if (meta) {
    const code = cred.http_status && cred.http_status > 0 ? ` · ${cred.http_status}` : "";
    const extra =
      (cred.status_class === "live_callable" || cred.status_class === "live") && cred.http_status === 200 ? "" : code;
    return { text: t(meta.label) + extra, cls: classToneStyle(meta.tone) };
  }
  const code = cred.http_status && cred.http_status > 0 ? ` (${cred.http_status})` : "";
  return { text: statusLabel(cred.status) + code, cls: statusBadgeStyle(cred.status) };
}

function sourceKindLabel(kind: string): string {
  switch (kind) {
    case "claim":
      return t("CLAIM extraction");
    case "auto_bash":
      return t("Command output");
    case "sandbox_file":
      return t("Sandbox file");
    case "notes":
      return t("Run notes");
    case "manual":
      return t("Manual entry");
    case "loot":
      return t("Finding loot");
    default:
      return kind || t("Unknown");
  }
}

export default function CredentialsPage() {
  const [statusFilter, setStatusFilter] = useQueryState("status", "all", STATUS_FILTERS);
  const [classFilter, setClassFilter] = React.useState<string>("all");
  const [searchInput, setSearchInput] = React.useState("");
  const [query, setQuery] = React.useState("");
  const [page, setPage] = React.useState(0);

  const [addOpen, setAddOpen] = React.useState(false);
  const [secretInput, setSecretInput] = React.useState("");
  const [providerInput, setProviderInput] = React.useState("");
  const [baseUrlInput, setBaseUrlInput] = React.useState("");
  const [sourceUrlInput, setSourceUrlInput] = React.useState("");
  const [adding, setAdding] = React.useState(false);

  const [probingId, setProbingId] = React.useState<number | null>(null);
  const [deleteTarget, setDeleteTarget] = React.useState<CredentialItem | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  const prevQueryRef = React.useRef("");
  React.useEffect(() => {
    const next = searchInput.trim();
    if (next === prevQueryRef.current) return;
    const tmr = setTimeout(() => {
      prevQueryRef.current = next;
      setQuery(next);
      setPage(0);
    }, 200);
    return () => clearTimeout(tmr);
  }, [searchInput]);

  const offset = page * PAGE_SIZE;
  const scope = `credentials:list:${statusFilter}:${classFilter}:${query}:${page}:${PAGE_SIZE}`;
  const snap = useSnapshot(
    scope,
    (signal) =>
      api.credentials(
        {
          status: statusFilter,
          statusClass: classFilter,
          q: query,
          limit: PAGE_SIZE,
          offset,
        },
        signal,
      ),
    15_000,
  );

  // Retain the previous page snapshot while searching/filtering/paginating to avoid skeleton flicker.
  const lastDataRef = React.useRef<CredentialsResponse | undefined>(undefined);
  if (snap.value !== undefined) {
    lastDataRef.current = snap.value;
  }
  const data = snap.value ?? lastDataRef.current;
  const items = data?.items ?? [];
  const filteredTotal = data?.total ?? items.length;
  const pageCount = Math.max(1, Math.ceil(filteredTotal / PAGE_SIZE));
  const rangeStart = filteredTotal === 0 ? 0 : offset + 1;
  const rangeEnd = filteredTotal === 0 ? 0 : Math.min(offset + items.length, filteredTotal);

  const counts = React.useMemo(() => {
    const c = data?.counts;
    if (c) {
      return {
        total: (c.live ?? 0) + (c.invalid ?? 0) + (c.unverified ?? 0) + (c.error ?? 0),
        live: c.live ?? 0,
        invalid: c.invalid ?? 0,
        unverified: c.unverified ?? 0,
      };
    }
    let live = 0;
    let invalid = 0;
    let unverified = 0;
    for (const cred of items) {
      if (cred.status === "live") live++;
      else if (cred.status === "invalid") invalid++;
      else if (cred.status === "unverified") unverified++;
    }
    return { total: data?.total ?? items.length, live, invalid, unverified };
  }, [items, data]);

  const classCounts = React.useMemo(() => {
    if (data?.class_counts !== undefined) {
      return data.class_counts;
    }
    const out: Record<string, number> = {};
    for (const c of items) {
      if (c.status_class) out[c.status_class] = (out[c.status_class] || 0) + 1;
    }
    return out;
  }, [items, data]);

  const hasActiveFilter = statusFilter !== "all" || classFilter !== "all" || Boolean(query);

  async function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    const secret = secretInput.trim();
    if (!secret) {
      toast.error(t("Credential secret is required"));
      return;
    }
    setAdding(true);
    try {
      await api.createCredential({
        secret,
        provider: providerInput.trim() || undefined,
        base_url: baseUrlInput.trim() || undefined,
        source_url: sourceUrlInput.trim() || undefined,
      });
      toast.success(t("Credential added"));
      setAddOpen(false);
      setSecretInput("");
      setProviderInput("");
      setBaseUrlInput("");
      setSourceUrlInput("");
      await snap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setAdding(false);
    }
  }

  async function handleProbe(cred: CredentialItem) {
    setProbingId(cred.id);
    try {
      const res = await api.probeCredential(cred.id);
      const latest = res.item;
      const label = statusLabel(latest.status);
      const detail = latest.status_detail ? `: ${latest.status_detail}` : "";
      if (latest.status === "live") {
        toast.success(`${label}${detail}`);
      } else if (latest.status === "invalid" || latest.status === "error") {
        toast.warning(`${label}${detail}`);
      } else {
        toast.info(`${label}${detail}`);
      }
      await snap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setProbingId(null);
    }
  }

  async function handleDelete() {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteCredential(deleteTarget.id);
      toast.success(t("Credential deleted"));
      setDeleteTarget(null);
      if (items.length <= 1 && page > 0) {
        setPage((p) => Math.max(0, p - 1));
      } else {
        await snap.refresh(true);
      }
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setDeleting(false);
    }
  }

  const kpis: { key: (typeof STATUS_FILTERS)[number]; label: string; count: number; accent?: string }[] = [
    { key: "all", label: t("All credentials"), count: counts.total },
    { key: "live", label: t("Live & usable"), count: counts.live, accent: "text-emerald-600 dark:text-emerald-400" },
    { key: "invalid", label: t("Invalid"), count: counts.invalid, accent: "text-red-600 dark:text-red-400" },
    { key: "unverified", label: t("Unverified"), count: counts.unverified, accent: "text-muted-foreground" },
  ];

  return (
    <div className="grid gap-5">
      <PageHeader
        title={t("Credentials")}
        description={t("Plaintext credentials collected and verified automatically, never masked, retained permanently.")}
        actions={
          <>
            <Button type="button" size="sm" onClick={() => setAddOpen(true)}>
              <PlusIcon />
              {t("Add credential")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void snap.refresh(true)}
              disabled={snap.refreshing}
            >
              <RefreshCwIcon className={cn(snap.refreshing && "animate-spin")} />
              {t("Refresh")}
            </Button>
          </>
        }
      />

      {snap.error && (
        <Alert variant="destructive">
          <AlertDescription>{snap.error.message}</AlertDescription>
        </Alert>
      )}

      {/* Top 4 KPI cards */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {kpis.map((kpi) => {
          const active = statusFilter === kpi.key;
          return (
            <button
              key={kpi.key}
              type="button"
              onClick={() => {
                setStatusFilter(kpi.key);
                setClassFilter("all");
                setPage(0);
              }}
              className={cn(
                "flex items-center justify-between rounded-lg border px-4 py-3 text-left transition-all",
                active
                  ? "border-primary bg-primary/5 ring-1 ring-primary/30"
                  : "hover:border-muted-foreground/30 hover:bg-muted/30",
              )}
            >
              <div>
                <p className="text-muted-foreground text-xs">{kpi.label}</p>
                <p className={cn("mt-0.5 text-2xl font-semibold tabular-nums", kpi.accent)}>{kpi.count}</p>
              </div>
              {kpi.key === "all" && <ShieldCheckIcon className="text-emerald-600/70 size-5 dark:text-emerald-400/70" />}
            </button>
          );
        })}
      </div>

      {/* Filter toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex flex-wrap items-center gap-1 rounded-lg border p-0.5">
          {STATUS_FILTERS.map((s) => (
            <button
              key={s}
              type="button"
              onClick={() => {
                setStatusFilter(s);
                setClassFilter("all");
                setPage(0);
              }}
              className={cn(
                "rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
                statusFilter === s
                  ? "bg-primary text-primary-foreground"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {s === "all" ? t("All") : statusLabel(s)}
            </button>
          ))}
        </div>
        <div className="relative min-w-56 flex-1">
          <SearchIcon className="text-muted-foreground absolute top-2.5 left-2.5 size-4" />
          <Input
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            placeholder={t("Search plaintext secret, provider, gateway, or source path…")}
            className="h-9 pl-8 text-xs"
          />
        </div>
      </div>

      {/* Fine-grained status class chips */}
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="text-muted-foreground mr-1 text-xs">{t("细分状态")}:</span>
        <button
          type="button"
          onClick={() => {
            setClassFilter("all");
            setPage(0);
          }}
          className={cn(
            "rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors",
            classFilter === "all" ? "border-primary bg-primary/10 text-foreground" : "text-muted-foreground hover:text-foreground",
          )}
        >
          {t("全部细分")}
        </button>
        {CLASS_CHIP_ORDER.map((k) => {
          const meta = CLASS_META[k];
          const n = classCounts[k] ?? 0;
          return (
            <button
              key={k}
              type="button"
              onClick={() => {
                setClassFilter(classFilter === k ? "all" : k);
                setPage(0);
              }}
              className={cn(
                "rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-all",
                classToneStyle(meta.tone),
                classFilter === k ? "ring-ring ring-2" : "opacity-80 hover:opacity-100",
              )}
            >
              {t(meta.label)} ({n})
            </button>
          );
        })}
      </div>

      {/* List */}
      {!data && snap.refreshing ? (
        <div className="grid gap-3">
          {[1, 2, 3].map((i) => (
            <Skeleton key={i} className="h-32 w-full rounded-xl" />
          ))}
        </div>
      ) : items.length === 0 && !hasActiveFilter ? (
        <Empty className="border py-14">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <KeyRoundIcon />
            </EmptyMedia>
            <EmptyTitle>{t("No credentials yet")}</EmptyTitle>
            <EmptyDescription>
              {t(
                "Credentials are automatically collected here from sandbox files, run outputs, and CLAIM records, always displayed in plaintext.",
              )}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : items.length === 0 ? (
        <Empty className="border py-12">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <SearchIcon />
            </EmptyMedia>
            <EmptyTitle>{t("No matching credentials")}</EmptyTitle>
            <EmptyDescription>{t("Try clearing the status filter or search query.")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="grid gap-3">
          {items.map((cred) => {
            const isProbing = probingId === cred.id;
            const safeSourceHref = httpHref(cred.source_url);
            return (
              <Card key={cred.id} size="sm" className="shadow-none">
                <CardContent className="grid gap-3 px-4 py-3.5">
                  {/* Row 1: status + provider/kind tags + actions */}
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant="outline" className={cn("text-[11px] font-medium", credBadge(cred).cls)}>
                        {credBadge(cred).text}
                      </Badge>
                      {cred.provider && (
                        <Badge variant="secondary" className="font-mono text-[11px]">
                          {cred.provider}
                        </Badge>
                      )}
                      {cred.kind && (
                        <Badge variant="outline" className="font-mono text-[11px]">
                          {cred.kind}
                        </Badge>
                      )}
                      {cred.model_callable && (
                        <Badge
                          variant="outline"
                          className="border-blue-500/30 bg-blue-500/10 text-[11px] text-blue-700 dark:text-blue-300"
                        >
                          <SparklesIcon className="mr-1 size-3" />
                          {t("Model callable")}
                        </Badge>
                      )}
                      {cred.spend_known && typeof cred.spend_usd === "number" && (
                        <Badge variant="outline" className="font-mono text-[11px]">
                          ${cred.spend_usd.toFixed(2)}
                        </Badge>
                      )}
                    </div>

                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button
                        type="button"
                        size="xs"
                        variant="outline"
                        disabled={isProbing}
                        onClick={() => void handleProbe(cred)}
                      >
                        {isProbing ? (
                          <Loader2Icon className="size-3.5 animate-spin" />
                        ) : (
                          <ActivityIcon className="size-3.5" />
                        )}
                        {isProbing ? t("Probing…") : t("Probe")}
                      </Button>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        className="text-muted-foreground hover:text-destructive"
                        onClick={() => setDeleteTarget(cred)}
                      >
                        <Trash2Icon className="size-3.5" />
                        {t("Delete")}
                      </Button>
                    </div>
                  </div>

                  {/* Row 2: Full plaintext secret + copy */}
                  <div className="grid gap-2">
                    <div className="flex items-start gap-2">
                      <code className="bg-muted/50 block min-w-0 flex-1 rounded px-2 py-1.5 font-mono text-sm break-all whitespace-pre-wrap select-all">
                        {cred.secret}
                      </code>
                      <CopyButton text={cred.secret} size="sm" />
                    </div>

                    {cred.base_url && (
                      <div className="flex flex-wrap items-center gap-1.5 text-xs">
                        <span className="text-muted-foreground shrink-0">{t("Gateway")}:</span>
                        <code
                          className="bg-muted/40 min-w-0 flex-1 truncate rounded px-1.5 py-0.5 font-mono"
                          title={cred.base_url}
                        >
                          {cred.base_url}
                        </code>
                        <CopyButton text={cred.base_url} size="xs" variant="ghost" />
                      </div>
                    )}
                  </div>

                  {/* Row 3: Metadata + probe detail */}
                  <div className="text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
                    <Badge variant="outline" className="text-[10px] font-normal">
                      {sourceKindLabel(cred.source_kind)}
                    </Badge>
                    {cred.source_path && (
                      <span className="max-w-xs truncate font-mono" title={cred.source_path}>
                        {cred.source_path}
                      </span>
                    )}
                    {cred.source_url &&
                      (safeSourceHref ? (
                        <a
                          href={safeSourceHref}
                          target="_blank"
                          rel="noreferrer"
                          className="text-primary inline-flex max-w-xs items-center gap-1 truncate font-mono hover:underline"
                          title={cred.source_url}
                        >
                          <span className="truncate">{cred.source_url}</span>
                          <ExternalLinkIcon className="size-3 shrink-0" />
                        </a>
                      ) : (
                        <span className="max-w-xs truncate font-mono" title={cred.source_url}>
                          {cred.source_url}
                        </span>
                      ))}
                    {cred.run_id && (
                      <Link
                        href={`/runs/detail?id=${encodeURIComponent(cred.run_id)}`}
                        className="text-primary inline-flex items-center gap-1 font-mono hover:underline"
                      >
                        {t("Run")} {cred.run_id.slice(0, 8)}
                        <ExternalLinkIcon className="size-3" />
                      </Link>
                    )}
                    {cred.last_checked_at && (
                      <span>
                        {t("Checked {time}", { time: formatRelativeTime(cred.last_checked_at) })}
                      </span>
                    )}
                  </div>

                  {cred.status_detail && (
                    <p className="text-muted-foreground border-t pt-2 font-mono text-xs break-all whitespace-pre-wrap">
                      {cred.status_detail}
                    </p>
                  )}
                </CardContent>
              </Card>
            );
          })}
          {filteredTotal > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
              <p className="text-muted-foreground text-xs tabular-nums">
                {t("Showing {from}–{to} of {total}", { from: rangeStart, to: rangeEnd, total: filteredTotal })}
              </p>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={page <= 0 || snap.refreshing}
                  onClick={() => setPage((p) => Math.max(0, p - 1))}
                >
                  {t("Previous")}
                </Button>
                <span className="text-muted-foreground font-mono text-xs tabular-nums">
                  {page + 1} / {pageCount}
                </span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={page + 1 >= pageCount || snap.refreshing}
                  onClick={() => setPage((p) => p + 1)}
                >
                  {t("Next")}
                </Button>
              </div>
            </div>
          )}
        </div>
      )}

      {/* Add Credential Dialog */}
      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("Add credential")}</DialogTitle>
            <DialogDescription>
              {t("Store a plaintext API key, token, or service account credential in L0 permanent storage.")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleAdd(e)} className="grid gap-3.5">
            <div className="grid gap-1.5">
              <Label htmlFor="cred-secret">{t("Plaintext secret")}</Label>
              <Textarea
                id="cred-secret"
                rows={4}
                required
                value={secretInput}
                disabled={adding}
                onChange={(e) => setSecretInput(e.target.value)}
                placeholder={t("Paste full API key, Bearer token, or JSON credential…")}
                className="font-mono text-xs"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="cred-provider">{t("Provider (optional)")}</Label>
              <Input
                id="cred-provider"
                value={providerInput}
                disabled={adding}
                onChange={(e) => setProviderInput(e.target.value)}
                placeholder="gemini / openai / litellm_gateway / cloud"
                className="font-mono text-xs"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="cred-base-url">{t("Custom gateway Base URL (optional)")}</Label>
              <Input
                id="cred-base-url"
                value={baseUrlInput}
                disabled={adding}
                onChange={(e) => setBaseUrlInput(e.target.value)}
                placeholder="https://api.example.com/v1"
                className="font-mono text-xs"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="cred-source-url">{t("Source / probe URL (optional)")}</Label>
              <Input
                id="cred-source-url"
                value={sourceUrlInput}
                disabled={adding}
                onChange={(e) => setSourceUrlInput(e.target.value)}
                placeholder="https://target.example.com/..."
                className="font-mono text-xs"
              />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" disabled={adding} onClick={() => setAddOpen(false)}>
                {t("Cancel")}
              </Button>
              <Button type="submit" disabled={adding}>
                {adding && <Loader2Icon className="animate-spin" />}
                {adding ? t("Adding…") : t("Add")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete confirmation */}
      <AlertDialog open={Boolean(deleteTarget)} onOpenChange={(open) => !open && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete this credential?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("This permanently removes the credential record from the vault. This action cannot be undone.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void handleDelete();
              }}
            >
              {deleting ? t("Deleting…") : t("Delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
