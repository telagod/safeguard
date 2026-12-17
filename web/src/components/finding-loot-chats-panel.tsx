"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter } from "next/navigation";

import {
  ArrowUpRightIcon,
  BotIcon,
  EyeIcon,
  EyeOffIcon,
  GaugeIcon,
  KeyRoundIcon,
  Loader2Icon,
  MessageSquareIcon,
  MessageSquarePlusIcon,
  ShieldCheckIcon,
  TerminalIcon,
  WalletIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { priorityTierClass } from "@/lib/finding-taxonomy-meta";
import { lootLivenessBadge, lootOriginBadge, normalizeLootTier } from "@/lib/loot-meta";
import { lootProviderMeta } from "@/lib/loot-providers";
import type { Conversation, LootFunnelItem } from "@/lib/types";
import { cn } from "@/lib/utils";

export function FindingLootChatsPanel({
  findingId,
  readOnly = false,
  onUpdated,
}: {
  findingId: string;
  readOnly?: boolean;
  onUpdated?: () => void;
}) {
  const router = useRouter();
  const numericFindingId = Number(findingId) || 0;
  const [lootItems, setLootItems] = React.useState<LootFunnelItem[]>([]);
  const [chats, setChats] = React.useState<Conversation[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [pendingKeys, setPendingKeys] = React.useState<Set<string>>(() => new Set());
  const [chattingKey, setChattingKey] = React.useState<string | null>(null);
  const [creatingThread, setCreatingThread] = React.useState(false);
  const [revealedKeys, setRevealedKeys] = React.useState<Set<string>>(() => new Set());

  const wasActiveRef = React.useRef(false);

  const load = React.useCallback(
    async (silent = false) => {
      if (!numericFindingId) {
        setLootItems([]);
        setChats([]);
        setLoading(false);
        return;
      }
      if (!silent) setLoading(true);
      try {
        const [funnelRes, chatsRes] = await Promise.all([
          api.lootFunnel({ finding_id: numericFindingId, stage: "all" }).catch(() => null),
          api.findingChats(numericFindingId).catch(() => [] as Conversation[]),
        ]);
        const nextItems = funnelRes?.items ?? [];
        setLootItems(nextItems);
        setChats(chatsRes);
        const nowActive = nextItems.some((it) => it.verifying) || chatsRes.some((c) => c.running);
        if (wasActiveRef.current && !nowActive) {
          onUpdated?.();
        }
        wasActiveRef.current = nowActive;
      } finally {
        if (!silent) setLoading(false);
      }
    },
    [numericFindingId, onUpdated],
  );

  React.useEffect(() => {
    wasActiveRef.current = false;
    void load(false);
  }, [load]);

  const hasActiveWork = pendingKeys.size > 0 || lootItems.some((it) => it.verifying) || chats.some((c) => c.running);

  React.useEffect(() => {
    if (!hasActiveWork) return;
    const timer = setInterval(() => {
      void load(true);
    }, 3500);
    return () => clearInterval(timer);
  }, [hasActiveWork, load]);

  function toggleReveal(key: string) {
    setRevealedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  async function verifyLoot(it: LootFunnelItem) {
    if (!numericFindingId || readOnly) return;
    setPendingKeys((prev) => {
      const next = new Set(prev);
      next.add(it.dedup_key);
      return next;
    });
    try {
      const res = await api.verifyLootItem({
        finding_id: numericFindingId,
        secret_sha16: it.secret_sha16 ? it.secret_sha16 : undefined,
        dedup_key: it.dedup_key,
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
      void load(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setPendingKeys((prev) => {
        const next = new Set(prev);
        next.delete(it.dedup_key);
        return next;
      });
    }
  }

  async function openLootChat(it: LootFunnelItem) {
    if (!numericFindingId) return;
    setChattingKey(it.dedup_key);
    try {
      const res = await api.startFindingChat(numericFindingId, {
        secret_sha16: it.secret_sha16 ? it.secret_sha16 : undefined,
        dedup_key: it.dedup_key,
      });
      router.push(`/chat?c=${res.conversation.id}`);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setChattingKey((prev) => (prev === it.dedup_key ? null : prev));
    }
  }

  async function createNewThread() {
    if (!numericFindingId || creatingThread) return;
    setCreatingThread(true);
    try {
      const res = await api.startFindingChat(numericFindingId, { force_new: true });
      router.push(`/chat?c=${res.conversation.id}`);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setCreatingThread(false);
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <ShieldCheckIcon className="size-4 text-emerald-500" />
                {t("Loot & Credential Verification")}
                {lootItems.length > 0 && (
                  <Badge variant="secondary" className="font-mono text-[10px]">
                    {lootItems.length}
                  </Badge>
                )}
              </CardTitle>
              <CardDescription>
                {t("Per-key liveness, billing tier, concurrency, and verification sessions linked to this finding.")}
              </CardDescription>
            </div>
            <Button asChild size="sm" variant="outline" className="h-7 gap-1 text-xs">
              <Link href={`/function/briefings?finding_id=${encodeURIComponent(findingId)}&stage=all`}>
                {t("View in briefings")}
                <ArrowUpRightIcon className="size-3" />
              </Link>
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-2.5">
          {loading && <p className="text-muted-foreground text-xs">{t("Loading…")}</p>}
          {!loading && lootItems.length === 0 && (
            <p className="text-muted-foreground text-xs">{t("No loot items extracted for this finding.")}</p>
          )}
          {!loading &&
            lootItems.map((it) => {
              const lv = lootLivenessBadge(it.liveness);
              const pmeta = lootProviderMeta(it.provider, it.category);
              const isSecret = Boolean(it.secret_plain);
              const revealed = revealedKeys.has(it.dedup_key);
              let displayValue = it.target || it.finding_name;
              if (it.secret_plain) {
                displayValue = revealed ? it.secret_plain : it.secret_masked || it.secret_plain;
              }
              const isVerifying = Boolean(it.verifying) || pendingKeys.has(it.dedup_key);
              const billingText = it.billing_tier || it.metric;
              return (
                <div key={it.dedup_key} className="space-y-2 rounded-lg border p-3 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                      <Badge
                        variant="outline"
                        className={cn("font-mono text-[10px]", priorityTierClass(normalizeLootTier(it.value_tier)))}
                      >
                        {normalizeLootTier(it.value_tier)}
                      </Badge>
                      <Badge variant="outline" className={cn("text-[10px]", lv.badgeClass)}>
                        {lv.label()}
                      </Badge>
                      <Badge variant="outline" className={cn("text-[10px]", pmeta.badgeClass)}>
                        {pmeta.label}
                      </Badge>
                      {it.origin &&
                        (() => {
                          const om = lootOriginBadge(it.origin);
                          return (
                            <Badge
                              variant="outline"
                              className={cn("text-[10px]", om.badgeClass)}
                              title={t("Key origin")}
                            >
                              {om.label()}
                            </Badge>
                          );
                        })()}
                      {it.agent_conv_id && it.agent_conv_id > 0 && (
                        <Link
                          href={`/chat?c=${it.agent_conv_id}`}
                          className="inline-flex items-center gap-1 rounded border border-violet-500/35 bg-violet-500/10 px-1.5 py-0.5 font-medium text-[10px] text-violet-600 hover:underline dark:text-violet-300"
                          title={t("View verification session")}
                        >
                          {isVerifying ? (
                            <Loader2Icon className="size-2.5 animate-spin" />
                          ) : (
                            <BotIcon className="size-2.5" />
                          )}
                          Agent
                        </Link>
                      )}
                      {(!it.agent_conv_id || it.agent_conv_id <= 0) && it.verified_by === "agent" && (
                        <Badge
                          variant="outline"
                          className="gap-1 border-violet-500/35 bg-violet-500/10 text-[10px] text-violet-600 dark:text-violet-300"
                        >
                          <BotIcon className="size-2.5" />
                          Agent
                        </Badge>
                      )}
                      <div className="flex min-w-0 items-center gap-1">
                        <code className="max-w-xs select-all truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]">
                          {displayValue}
                        </code>
                        {isSecret && (
                          <Button
                            type="button"
                            size="icon-sm"
                            variant="ghost"
                            className="size-6 shrink-0"
                            onClick={() => toggleReveal(it.dedup_key)}
                            title={revealed ? t("Mask") : t("Reveal")}
                          >
                            {revealed ? <EyeOffIcon className="size-3" /> : <EyeIcon className="size-3" />}
                          </Button>
                        )}
                        <CopyButton
                          text={it.secret_plain || it.target || it.finding_name}
                          label=""
                          size="sm"
                          variant="ghost"
                          className="h-6 px-1.5"
                        />
                      </div>
                    </div>

                    <div className="flex shrink-0 flex-wrap items-center gap-1">
                      {it.verify_cmd && (
                        <CopyButton
                          text={it.verify_cmd}
                          label={t("Verify Cmd")}
                          size="sm"
                          variant="outline"
                          className="h-6 px-2 text-[11px]"
                        />
                      )}
                      {!readOnly && (
                        <Button
                          size="sm"
                          variant="secondary"
                          className="h-6 px-2 text-[11px]"
                          disabled={isVerifying}
                          onClick={() => void verifyLoot(it)}
                        >
                          {isVerifying ? (
                            <Loader2Icon className="size-3 animate-spin" />
                          ) : (
                            <BotIcon className="size-3" />
                          )}
                          {isVerifying ? t("Verifying...") : t("Agent Verify")}
                        </Button>
                      )}
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-6 px-2 text-[11px]"
                        disabled={chattingKey === it.dedup_key}
                        onClick={() => void openLootChat(it)}
                      >
                        {chattingKey === it.dedup_key ? (
                          <Loader2Icon className="size-3 animate-spin" />
                        ) : (
                          <MessageSquareIcon className="size-3" />
                        )}
                        {t("Chat")}
                      </Button>
                    </div>
                  </div>

                  {(billingText || it.actual_concurrency || it.actual_request) && (
                    <div className="grid gap-1.5 rounded-md bg-muted/30 px-2.5 py-1.5 text-[11px] sm:grid-cols-3">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <WalletIcon className="size-3 shrink-0 text-amber-500" />
                        <span className="truncate font-medium" title={billingText || undefined}>
                          {billingText || "—"}
                        </span>
                      </div>
                      <div className="flex min-w-0 items-center gap-1.5">
                        <GaugeIcon className="size-3 shrink-0 text-sky-500" />
                        <span className="truncate font-mono" title={it.actual_concurrency || undefined}>
                          {it.actual_concurrency || "—"}
                        </span>
                      </div>
                      <div className="flex min-w-0 items-center gap-1.5">
                        <TerminalIcon className="size-3 shrink-0 text-emerald-500" />
                        <span className="truncate font-mono" title={it.actual_request || undefined}>
                          {it.actual_request || "—"}
                        </span>
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2 text-base">
                <MessageSquareIcon className="size-4" />
                {t("Linked Conversations")}
                {chats.length > 0 && (
                  <Badge variant="secondary" className="font-mono text-[10px]">
                    {chats.length}
                  </Badge>
                )}
              </CardTitle>
              <CardDescription>
                {t("Interactive discussions and automated loot/retest verification threads for this finding.")}
              </CardDescription>
            </div>
            <Button
              size="sm"
              variant="outline"
              className="h-7 gap-1 text-xs"
              disabled={creatingThread || !numericFindingId}
              onClick={() => void createNewThread()}
            >
              {creatingThread ? (
                <Loader2Icon className="size-3 animate-spin" />
              ) : (
                <MessageSquarePlusIcon className="size-3" />
              )}
              {t("New thread")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-2">
          {loading && <p className="text-muted-foreground text-xs">{t("Loading…")}</p>}
          {!loading && chats.length === 0 && (
            <p className="text-muted-foreground text-xs">{t("No linked conversations yet.")}</p>
          )}
          {!loading &&
            chats.map((c) => (
              <Link
                key={c.id}
                href={`/chat?c=${c.id}`}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs transition-colors hover:bg-muted/40"
              >
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                  <Badge variant="outline" className="font-mono text-[10px]">
                    {c.agent_key}
                  </Badge>
                  {c.running && <Loader2Icon className="size-3 animate-spin text-sky-500" />}
                  <span className="max-w-md truncate font-medium text-foreground">{c.title}</span>
                  {c.finding_context_key && (
                    <Badge variant="secondary" className="gap-1 font-mono text-[10px]">
                      <KeyRoundIcon className="size-2.5" />
                      {c.finding_context_key}
                    </Badge>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                  <span className="tabular-nums">{new Date(c.updated_at).toLocaleString(intlLocale)}</span>
                  <ArrowUpRightIcon className="size-3" />
                </div>
              </Link>
            ))}
        </CardContent>
      </Card>
    </div>
  );
}
