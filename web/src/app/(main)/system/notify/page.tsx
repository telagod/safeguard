"use client";

import * as React from "react";

import { BellIcon, PlusIcon, SendIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { useQueryState } from "@/hooks/use-query-state";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import type { NotificationChannel, NotificationFilter } from "@/lib/types";

import {
  CHANNEL_FIELDS,
  type ChannelForm,
  emptyForm,
  KIND_LABEL,
  parseIDs,
  parseKeywords,
  parseKV,
  SEVERITY_OPTIONS,
} from "./_components/channel-fields";
import { ConfigField, FilterSummary } from "./_components/channel-form";
import { DeliveryList } from "./_components/delivery-list";
import { formatBacklog, StatTile } from "./_components/stat-tile";
import { initNotifyPageState, notifyPageReducer, validDecimal, validGlobalLimits } from "./_state/notify-page.reducer";

// This page only orchestrates: loading data, holding form state, calling the API.
// Field definitions and parsing live in _components/channel-fields.ts, controls and the filter summary in
// _components/channel-form.tsx, and the delivery log in _components/delivery-list.tsx —
// they are split out because each stays readable on its own, whereas crammed into one file this page neared 1100 lines.
export default function NotifyPage() {
  const [state, dispatch] = React.useReducer(notifyPageReducer, emptyForm("dingtalk"), initNotifyPageState);
  const { meta, channels } = state;
  const [tab, setTab] = useQueryState("tab", "channels", ["channels", "deliveries"]);

  const { open, editing, form } = state.editor;
  const saving = state.requests.save.pending;
  const taskIDs = parseIDs(form.taskIDsText);
  const assetIDs = parseIDs(form.assetIDsText);
  const idHint = t("Use distinct positive integer IDs separated by commas or spaces.");
  const testing = state.requests.test.pending;
  const editorBusy = saving || testing;
  const latestChannel = editing && channels.find((item) => item.id === editing.id);
  const channelStale =
    !!editing && (state.editor.invalidated || !latestChannel || latestChannel.updated_at !== editing.updated_at);
  const rateValid = form.ratePerMin === "" || validDecimal(form.ratePerMin, 0, 2147483647);
  const channelRead = React.useRef(0);
  const channelNotice = React.useRef<HTMLParagraphElement>(null);
  React.useEffect(() => {
    if (open && channelStale) channelNotice.current?.focus();
  }, [open, channelStale]);

  const globalSaving = state.requests.globalSave.pending;
  const { baseURL, digestMin, summaryMax, assetsMax } = state.globals;
  const globalRead = React.useRef(0);
  const globalWrite = React.useRef(false);
  const [globalIssue, setGlobalIssue] = React.useState<"unconfirmed" | "unavailable" | null>(null);
  const globalStale = !!state.draftRevision && state.draftRevision !== meta?.settings_revision;
  const globalLocked = globalSaving || !meta?.settings_revision || !!globalIssue;
  const globalValid = validGlobalLimits(state.globals);
  const canSave = !globalLocked && !globalStale && !!state.draftRevision && Object.values(globalValid).every(Boolean);

  const [reviewChannel, setReviewChannel] = React.useState<{ channel?: number; sequence: number }>();
  const reviewTarget = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (!reviewChannel || tab !== "deliveries") return;
    reviewTarget.current?.focus({ preventScroll: true });
    reviewTarget.current?.scrollIntoView({ block: "start" });
  }, [reviewChannel, tab]);
  const loadChannels = React.useCallback(() => {
    const read = ++channelRead.current;
    api
      .notifyChannels()
      .then((channels) => {
        if (read === channelRead.current) dispatch({ type: "channelsLoaded", channels });
      })
      .catch((e) => {
        if (read === channelRead.current)
          toast.error(t("Failed to load channels: {error}", { error: (e as Error).message }));
      });
  }, []);
  function reviewHeld(channel?: number) {
    setReviewChannel((prev) => ({ channel, sequence: (prev?.sequence ?? 0) + 1 }));
    setTab("deliveries");
  }
  const loadMeta = React.useCallback(async (accepted?: "save" | "toggle") => {
    if (globalWrite.current && !accepted) return;
    const read = ++globalRead.current;
    try {
      const meta = await api.notifyMeta();
      if (read !== globalRead.current) return;
      if (
        !meta.settings_revision ||
        !Number.isInteger(meta.summary_max_runes) ||
        !Number.isInteger(meta.assets_max_shown)
      )
        throw new Error(t("Unavailable"));
      dispatch({ type: "metaLoaded", meta, accepted });
      setGlobalIssue(null);
    } catch (e) {
      if (read !== globalRead.current) return;
      setGlobalIssue("unavailable");
      toast.error(t("Failed to load notification settings: {error}", { error: (e as Error).message }));
    }
  }, []);
  const load = React.useCallback(() => {
    void loadMeta();
    loadChannels();
  }, [loadChannels, loadMeta]);
  React.useEffect(() => {
    load();
  }, [load]);

  function setF(patch: Partial<ChannelForm>) {
    dispatch({ type: "formFieldChanged", patch });
  }

  // buildConfig turns form state into the channel config.
  //
  // One rule, two kinds of values:
  //   - masked values ("__masked__...") are sent back verbatim → the backend reads this as "field unchanged, keep the stored value"
  //   - everything else is submitted as user input, where an empty string means "clear this field"
  //
  // Credential fields get no special treatment (no "skip when empty") because that would make it **impossible** to clear
  // a mis-set key — no action in the UI could express "I want this gone". Under the current rule,
  // emptying the input equals clearing the field: one unambiguous, user-controlled semantic.
  // Masked values never appear in inputs (see ConfigField), so "text in the box" always means
  // "the user typed it".
  function buildConfig(): Record<string, unknown> {
    const defs = CHANNEL_FIELDS[form.kind] ?? [];
    const out: Record<string, unknown> = {};
    for (const d of defs) {
      const raw = form.config[d.key];
      if (d.kind === "switch") {
        out[d.key] = raw === true;
        continue;
      }
      if (typeof raw === "string" && raw.startsWith("__masked__")) {
        out[d.key] = raw;
        continue;
      }
      if (d.kind === "number") {
        const n = Number(raw);
        out[d.key] = Number.isFinite(n) && n > 0 ? n : 0;
        continue;
      }
      if (d.kind === "kv") {
        out[d.key] = parseKV(String(raw ?? ""));
        continue;
      }
      if (d.kind === "list") {
        out[d.key] = String(raw ?? "")
          .split(/[\s,]+/)
          .map((s) => s.trim())
          .filter(Boolean);
        continue;
      }
      out[d.key] = String(raw ?? "").trim();
    }
    return out;
  }

  function buildFilter(taskIDs: number[], assetIDs: number[]): NotificationFilter {
    return {
      min_severity: form.minSeverity,
      vulnclass_include: parseKeywords(form.includeText),
      vulnclass_exclude: parseKeywords(form.excludeText),
      task_ids: taskIDs,
      asset_ids: assetIDs,
      on_status_change: form.onStatusChange,
    };
  }

  function refreshChangedChannel(error: unknown, reviewed?: NotificationChannel | null) {
    if (error instanceof ApiError && [404, 409, 412, 428].includes(error.status)) {
      if (reviewed && error.status !== 409) dispatch({ type: "invalidateChannel", channel: reviewed });
      loadChannels();
    }
  }

  async function saveForm() {
    if (editorBusy || channelStale || !rateValid) return;
    if (!taskIDs || !assetIDs) {
      toast.error(idHint);
      return;
    }
    if (!form.name.trim()) {
      toast.error(t("Please fill in a channel name"));
      return;
    }
    dispatch({ type: "request/started", key: "save" });
    try {
      const payload = {
        name: form.name.trim(),
        kind: form.kind,
        mode: form.mode,
        enabled: form.enabled,
        config: buildConfig(),
        filter: buildFilter(taskIDs, assetIDs),
        rate_per_min: form.ratePerMin.trim() === "" ? undefined : Number(form.ratePerMin),
      };
      if (editing) {
        await api.notifyUpdateChannel(editing.id, payload, editing.updated_at);
        toast.success(t("Saved"));
        dispatch({ type: "editorOpenChanged", open: false });
      } else {
        await api.notifyCreateChannel(payload);
        toast.success(t("Channel added"));
        dispatch({ type: "editorOpenChanged", open: false });
      }
      load();
    } catch (e) {
      refreshChangedChannel(e, editing);
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "save" });
    }
  }

  async function testChannel() {
    if (!editing || editorBusy || channelStale) return;
    dispatch({ type: "request/started", key: "test" });
    try {
      const r = await api.notifyTestChannel(editing.id, editing.updated_at);
      toast.success(t("Test message sent ({ms} ms); check the group to confirm", { ms: r.latency_ms }));
    } catch (e) {
      refreshChangedChannel(e, editing);
      toast.error(t("Test failed: {error}", { error: (e as Error).message }), { duration: 12000 });
    } finally {
      dispatch({ type: "request/finished", key: "test" });
    }
  }

  async function removeChannel(ch: NotificationChannel) {
    if (ch.held_count) {
      dispatch({ type: "editorOpenChanged", open: false });
      reviewHeld(ch.id);
      toast.info(t("Resolve held deliveries before deleting this channel."));
      return;
    }
    if (!window.confirm(t("Delete {name} and its delivery history?", { name: ch.name }))) return;
    try {
      await api.notifyDeleteChannel(ch.id, ch.updated_at);
      toast.success(t("Deleted: {name}", { name: ch.name }));
      load();
    } catch (e) {
      refreshChangedChannel(e);
      toast.error(t("Delete failed: {error}", { error: (e as Error).message }));
    }
  }

  async function toggleEnabled(ch: NotificationChannel) {
    try {
      await api.notifyUpdateChannel(ch.id, { enabled: !ch.enabled }, ch.updated_at);
      load();
    } catch (e) {
      refreshChangedChannel(e);
      toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
    }
  }

  async function updateGlobal(on?: boolean) {
    if (globalLocked || globalWrite.current || !meta || (on === undefined && !canSave)) return;
    globalWrite.current = true;
    ++globalRead.current;
    dispatch({ type: "request/started", key: "globalSave" });
    try {
      await api.setSettings(
        on === undefined
          ? {
              notify_revision: state.draftRevision,
              notify_public_base_url: baseURL.trim(),
              notify_digest_interval_min: Number(digestMin),
              notify_summary_max_runes: Number(summaryMax),
              notify_assets_max_shown: Number(assetsMax),
            }
          : { notify_revision: meta.settings_revision, notify_enabled: on },
      );
      if (on === undefined) toast.success(t("Saved"));
      else toast.success(on ? t("Push enabled") : t("Push paused"));
      await loadMeta(on === undefined ? "save" : "toggle");
    } catch (e) {
      if (e instanceof ApiError && e.status === 412) {
        globalWrite.current = false;
        await loadMeta();
      } else if (!(e instanceof ApiError) || e.status >= 500 || e.status < 400) {
        setGlobalIssue("unconfirmed");
      }
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      globalWrite.current = false;
      dispatch({ type: "request/finished", key: "globalSave" });
    }
  }

  const fields = CHANNEL_FIELDS[form.kind] ?? [];
  const secretKeys = new Set(meta?.kinds.find((k) => k.kind === form.kind)?.secret_keys ?? []);
  const defaultRate = meta?.kinds.find((k) => k.kind === form.kind)?.default_rate_per_min ?? 0;

  function rateLimitHelp() {
    if (!rateValid) return t("Enter a whole number from 0 to 2147483647.");
    if (editing) return t("Leave blank to keep the saved limit. Zero removes the limit.");
    return t(
      "Leave empty to use the channel default; 0 means no limit. Going over the limit never drops messages, only delays them.",
    );
  }

  return (
    <div className="flex min-w-0 flex-1 flex-col gap-4 [overflow-wrap:anywhere] md:gap-6">
      <div className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:gap-4">
        <div className="min-w-0">
          <h1 className="font-semibold text-xl tracking-tight">{t("Notifications")}</h1>
          <p className="text-muted-foreground text-sm">
            {t(
              "Push findings to DingTalk / Feishu / WeCom and other channels · each channel has its own delivery timing and filter rules",
            )}
          </p>
        </div>
        {meta && (
          // A div, not a label: the Switch carries its own aria-label, and wrapping it in a label
          // would associate it with no native control while making the text look like it should toggle.
          <div className="flex shrink-0 items-center gap-3 py-1 pe-3 text-sm">
            <span className="text-muted-foreground">{t("Master switch")}</span>
            <Switch
              checked={meta.enabled}
              disabled={globalLocked}
              onCheckedChange={(on) => void updateGlobal(on)}
              aria-label={t("Push master switch")}
            />
          </div>
        )}
      </div>

      {meta && (
        <div className="grid min-w-0 grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-6">
          <StatTile
            label={t("Channels")}
            value={`${meta.stats.channels_on} / ${meta.stats.channels}`}
            hint={t("On / total")}
          />
          <StatTile label={t("Sent today")} value={String(meta.stats.sent_today)} />
          <StatTile label={t("Pending")} value={String(meta.stats.pending)} />
          <StatTile
            label={t("Failed")}
            value={String(meta.stats.failed)}
            tone={meta.stats.failed > 0 ? "red" : undefined}
          />
          <StatTile
            label={t("Pending review")}
            value={globalIssue ? "—" : String(meta.stats.pending_review ?? "—")}
            tone={!globalIssue && meta.stats.pending_review ? "amber" : undefined}
            action={() => reviewHeld()}
          />
          <StatTile
            label={t("Oldest backlog")}
            value={formatBacklog(meta.stats.backlog_age_ms)}
            // Backlog age is far more useful than backlog count: 3 backlogged items could mean 3 seconds or 3 hours.
            hint={meta.stats.backlog_age_ms > 5 * 60_000 ? t("Push may be stuck") : undefined}
            tone={meta.stats.backlog_age_ms > 5 * 60_000 ? "red" : undefined}
          />
        </div>
      )}

      <Card className="gap-3">
        <CardHeader className="grid-cols-1 gap-2">
          <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-base">{t("Global settings")}</CardTitle>
            <Button size="sm" variant="outline" disabled={globalSaving} onClick={() => void loadMeta()}>
              {t("Refresh")}
            </Button>
          </div>
          {globalIssue && (
            <p role="alert" className="text-destructive text-sm">
              {globalIssue === "unconfirmed"
                ? t("Save unconfirmed. Refresh and check the stored settings.")
                : t("Settings unavailable. Refresh to try again.")}
            </p>
          )}
          {globalStale && (
            <p role="alert" className="text-destructive text-sm">
              {t("Settings have changed. Your draft is preserved. Discard it to use the saved values.")}
            </p>
          )}
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="n-base">{t("Link-back URL")}</Label>
            <Input
              id="n-base"
              disabled={globalLocked || globalStale}
              placeholder="https://safeguard.example.com"
              value={baseURL}
              onChange={(e) => dispatch({ type: "globalsChanged", patch: { baseURL: e.target.value } })}
            />
            <p className="text-muted-foreground text-xs">
              {t('The address the "View details" button in messages points to. Leave empty to omit the button.')}
            </p>
          </div>
          <div className="grid gap-2">
            <Label htmlFor="n-digest">{t("Digest interval (minutes)")}</Label>
            <Input
              id="n-digest"
              type="text"
              inputMode="numeric"
              disabled={globalLocked || globalStale}
              aria-invalid={!!meta && !globalValid.digestMin}
              aria-describedby="n-digest-help"
              placeholder="30"
              value={digestMin}
              onChange={(e) => dispatch({ type: "globalsChanged", patch: { digestMin: e.target.value } })}
            />
            <p id="n-digest-help" className="text-muted-foreground text-xs">
              {t('Only applies to channels in "digest" mode.')} {t("Enter a whole number from 1 to 1440.")}
            </p>
          </div>
          <div className="grid gap-2">
            <Label htmlFor="n-summary-max">{t("Summary length (characters)")}</Label>
            <Input
              id="n-summary-max"
              type="text"
              inputMode="numeric"
              disabled={globalLocked || globalStale}
              aria-describedby="n-summary-help"
              placeholder="120"
              value={summaryMax}
              onChange={(e) => dispatch({ type: "globalsChanged", patch: { summaryMax: e.target.value } })}
              aria-invalid={!!meta && !globalValid.summaryMax}
            />
            <p id="n-summary-help" className="text-muted-foreground text-xs">
              {t("Longest finding summary shown in a message, 0–{max}. 0 = no truncation.", { max: 4000 })}
            </p>
          </div>
          <div className="grid gap-2">
            <Label htmlFor="n-assets-max">{t("Assets listed per finding")}</Label>
            <Input
              id="n-assets-max"
              type="text"
              inputMode="numeric"
              disabled={globalLocked || globalStale}
              aria-describedby="n-assets-help"
              placeholder="3"
              value={assetsMax}
              onChange={(e) => dispatch({ type: "globalsChanged", patch: { assetsMax: e.target.value } })}
              aria-invalid={!!meta && !globalValid.assetsMax}
            />
            <p id="n-assets-help" className="text-muted-foreground text-xs">
              {t("Most asset names listed for a finding, 0–{max}. 0 = no truncation (all assets listed).", {
                max: 50,
              })}
            </p>
          </div>
          {globalStale && meta && (
            <div className="grid gap-1 rounded-md bg-muted p-3 text-xs sm:col-span-2">
              <strong>{globalIssue ? t("Last known settings") : t("Saved settings")}</strong>
              <div>
                {t("Link-back URL")} · <bdi>{meta.public_base_url || "—"}</bdi>
              </div>
              <div>
                {t("Digest interval (minutes)")} · {meta.digest_interval_min}
              </div>
              <div>
                {t("Summary length (characters)")} · {meta.summary_max_runes}
              </div>
              <div>
                {t("Assets listed per finding")} · {meta.assets_max_shown}
              </div>
            </div>
          )}
          <div className="flex flex-wrap gap-2 sm:col-span-2">
            <Button
              className="h-auto max-w-full whitespace-normal py-2"
              onClick={() => void updateGlobal()}
              disabled={!canSave}
            >
              {t("Save global settings")}
            </Button>
            {state.draftRevision && (
              <Button
                variant="outline"
                className="h-auto max-w-full whitespace-normal py-2"
                disabled={globalLocked}
                onClick={() => dispatch({ type: "resetGlobals" })}
              >
                {t("Discard draft")}
              </Button>
            )}
          </div>
        </CardContent>
      </Card>

      <Tabs
        value={tab}
        onValueChange={(value) => {
          setReviewChannel(undefined);
          setTab(value);
        }}
        className="flex flex-col gap-4"
      >
        <TabsList
          variant="line"
          className="max-w-full border-border/70 border-b pb-px group-data-horizontal/tabs:h-auto"
        >
          <TabsTrigger
            className="min-h-8 min-w-0 flex-auto whitespace-normal px-3 pb-1.5 text-[12.5px]"
            value="channels"
          >
            {t("Channels")}
          </TabsTrigger>
          <TabsTrigger
            className="min-h-8 min-w-0 flex-auto whitespace-normal px-3 pb-1.5 text-[12.5px]"
            value="deliveries"
          >
            {t("Delivery log")}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="channels">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <button
              type="button"
              onClick={() =>
                dispatch({ type: "newChannelOpened", form: emptyForm(meta?.kinds[0]?.kind ?? "dingtalk") })
              }
              className="flex min-h-[130px] flex-col items-center justify-center gap-2 rounded-xl border border-foreground/70 border-dashed text-foreground/70 transition hover:bg-muted/60 hover:shadow-sm"
            >
              <PlusIcon className="size-6" />
              <span className="text-sm">{t("Add channel")}</span>
            </button>

            {channels.map((ch) => (
              <Card
                key={ch.id}
                onClick={() => dispatch({ type: "editChannelOpened", channel: ch })}
                className="cursor-pointer gap-3 transition hover:border-primary/60 hover:shadow-sm"
              >
                <CardHeader className="grid-cols-1">
                  <div className="flex min-w-0 items-center gap-2">
                    <BellIcon className="size-4 shrink-0 text-muted-foreground" />
                    <CardTitle className="min-w-0 truncate text-base">
                      <button
                        type="button"
                        className="max-w-full truncate text-left"
                        onClick={(e) => {
                          e.stopPropagation();
                          dispatch({ type: "editChannelOpened", channel: ch });
                        }}
                      >
                        {ch.name}
                      </button>
                    </CardTitle>
                    {/* The whole card is clickable (opens the editor), so these two controls must each swallow the bubbling click,
                        otherwise toggling/deleting would also trigger editing. stopPropagation hangs off the controls themselves
                        rather than a wrapping div: a div wrapper would create a static element that "looks interactive but has no
                        role", tripping a11y warnings and making no semantic sense either. */}
                    <div className="ms-auto flex shrink-0 items-center gap-3 ps-1">
                      <Switch
                        checked={ch.enabled}
                        onCheckedChange={() => toggleEnabled(ch)}
                        onClick={(e) => e.stopPropagation()}
                        aria-label={t("Enable")}
                      />
                      <Button
                        size="icon"
                        variant="outline"
                        aria-label={t("Delete")}
                        onClick={(e) => {
                          e.stopPropagation();
                          // void explicitly discards the Promise: removeChannel catches and toasts on its own,
                          // so no await is needed here (onClick is not async).
                          void removeChannel(ch);
                        }}
                      >
                        <Trash2Icon className="text-destructive" />
                      </Button>
                    </div>
                  </div>
                </CardHeader>
                <CardContent className="grid gap-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant="outline">{KIND_LABEL[ch.kind] ?? ch.kind}</Badge>
                    <Badge variant="outline">{ch.mode === "digest" ? t("Digest") : t("Realtime")}</Badge>
                    {!ch.enabled && <Badge variant="outline">{t("Disabled")}</Badge>}
                  </div>
                  <FilterSummary filter={ch.filter} />
                  <p className="text-xs">
                    {t("Pending")} {ch.pending_count ?? "—"} · {t("Held")} {ch.held_count ?? "—"}
                  </p>
                  {!!ch.held_count && (
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-auto w-fit max-w-full whitespace-normal py-2"
                      onClick={(e) => {
                        e.stopPropagation();
                        reviewHeld(ch.id);
                      }}
                    >
                      {t("Review held deliveries")}
                    </Button>
                  )}
                </CardContent>
              </Card>
            ))}
          </div>
        </TabsContent>

        <TabsContent value="deliveries" ref={reviewTarget} className="min-w-0 scroll-mt-24">
          <DeliveryList
            key={reviewChannel?.sequence ?? "all"}
            channels={channels}
            initialReviewChannel={reviewChannel ? (reviewChannel.channel ?? "all") : undefined}
            onChange={load}
          />
        </TabsContent>
      </Tabs>

      <Sheet
        open={open}
        onOpenChange={(next) => {
          if (!editorBusy) dispatch({ type: "editorOpenChanged", open: next });
        }}
      >
        <SheetContent
          side="right"
          className="overflow-y-auto [overflow-wrap:anywhere] data-[side=right]:w-full data-[side=right]:sm:max-w-lg [&_[data-slot=select-trigger]]:h-auto [&_[data-slot=select-trigger]]:min-h-9 [&_[data-slot=select-trigger]]:max-w-full [&_[data-slot=select-trigger]]:whitespace-normal [&_[data-slot=select-value]]:whitespace-normal"
        >
          <SheetHeader className="shrink-0">
            <SheetTitle className="pe-9">{editing ? editing.name : t("Add notification channel")}</SheetTitle>
            <SheetDescription>
              {KIND_LABEL[form.kind] ?? form.kind}
              {" · "}
              {defaultRate > 0 ? t("default rate limit {rate}/min", { rate: defaultRate }) : t("no rate limit")}
            </SheetDescription>
            {editing && (
              <div className="rounded-md border p-2 text-sm" role="status">
                <strong>
                  {t("Pending")} {editing.pending_count ?? "—"} · {t("Held")} {editing.held_count ?? "—"}
                </strong>
                <p>
                  {t(
                    "Changing the recipient or scope can place queued deliveries on hold. Check the delivery log after saving.",
                  )}
                </p>
              </div>
            )}
            {channelStale && (
              <p role="alert" className="text-destructive text-sm" ref={channelNotice} tabIndex={-1}>
                {t("Channel changed. Your draft is still here. Reopen the channel to review its current settings.")}
              </p>
            )}
          </SheetHeader>

          <div className="flex min-w-0 shrink-0 flex-col px-4" aria-busy={editorBusy}>
            <div className="grid min-w-0 grid-cols-1 gap-4 py-4 [&_.grid]:min-w-0 [&_.grid]:grid-cols-1" inert={saving}>
              <div className="grid gap-2">
                <Label>{t("Channel type")}</Label>
                <Select
                  value={form.kind}
                  onValueChange={(v) => {
                    // Switching type means switching to a different set of credential fields; the old config cannot be merged in.
                    setF({ kind: v, config: {} });
                  }}
                  disabled={!!editing}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(meta?.kinds ?? []).map((k) => (
                      <SelectItem key={k.kind} value={k.kind}>
                        {KIND_LABEL[k.kind] ?? k.kind}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {editing && (
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "The channel type cannot be changed — a different type means a different set of credentials; create a new channel instead.",
                    )}
                  </p>
                )}
              </div>

              <div className="grid gap-2">
                <Label htmlFor="n-name">{t("Channel name")}</Label>
                <Input
                  id="n-name"
                  placeholder={t("Incident response group / Daily broadcast group")}
                  value={form.name}
                  onChange={(e) => setF({ name: e.target.value })}
                />
              </div>

              {fields.length === 0 ? (
                <p className="text-muted-foreground text-sm">
                  {t(
                    "The form for this channel type is not defined yet (the frontend is missing a CHANNEL_FIELDS entry); add it and retry.",
                  )}
                </p>
              ) : (
                fields.map((d) => (
                  <ConfigField
                    key={d.key}
                    def={d}
                    value={form.config[d.key]}
                    isSecret={secretKeys.has(d.key)}
                    onChange={(v) => dispatch({ type: "formConfigChanged", key: d.key, value: v })}
                  />
                ))
              )}

              <div className="grid gap-2">
                <Label>{t("Delivery timing")}</Label>
                <Select value={form.mode} onValueChange={(v) => setF({ mode: v as "realtime" | "digest" })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="realtime">{t("Realtime · one message per finding")}</SelectItem>
                    <SelectItem value="digest">{t("Digest · merged into one message per interval")}</SelectItem>
                  </SelectContent>
                </Select>
                <p className="text-muted-foreground text-xs">
                  {t(
                    'For "realtime for High, digest for the rest", create two channels: one realtime with a High threshold, one digest with no severity limit.',
                  )}
                </p>
              </div>

              <div className="grid gap-2">
                <Label htmlFor="n-rate">{t("Rate limit (messages/min)")}</Label>
                <Input
                  id="n-rate"
                  type="text"
                  inputMode="numeric"
                  aria-invalid={!rateValid}
                  aria-describedby="n-rate-help"
                  placeholder={defaultRate > 0 ? String(defaultRate) : t("0 = unlimited")}
                  value={form.ratePerMin}
                  onChange={(e) => setF({ ratePerMin: e.target.value })}
                />
                <p
                  id="n-rate-help"
                  className={rateValid ? "text-muted-foreground text-xs" : "text-destructive text-xs"}
                >
                  {rateLimitHelp()}
                </p>
              </div>

              <div className="border-t pt-4">
                <p className="mb-3 font-medium text-sm">{t("Filter rules (empty = no filtering)")}</p>
                <div className="grid gap-4">
                  <div className="grid gap-2">
                    <Label>{t("Minimum severity")}</Label>
                    <Select
                      value={form.minSeverity || "all"}
                      onValueChange={(v) => setF({ minSeverity: v === "all" ? "" : v })}
                    >
                      <SelectTrigger>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {SEVERITY_OPTIONS.map((o) => (
                          <SelectItem key={o.value || "all"} value={o.value || "all"}>
                            {o.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-inc">{t("Only these weakness types")}</Label>
                    <Textarea
                      id="n-inc"
                      placeholder={"SQL injection\ncommand execution"}
                      value={form.includeText}
                      onChange={(e) => setF({ includeText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      {t("One keyword per line, matched case-insensitively as a substring. Leave empty for all types.")}
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-exc">{t("Exclude these weakness types")}</Label>
                    <Textarea
                      id="n-exc"
                      placeholder={"Information disclosure"}
                      value={form.excludeText}
                      onChange={(e) => setF({ excludeText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      {t("Exclusion beats inclusion: an item matching both is excluded.")}
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-tasks">{t("Restrict to task IDs")}</Label>
                    <Input
                      id="n-tasks"
                      aria-invalid={taskIDs === null}
                      aria-describedby={taskIDs === null ? "n-tasks-warn" : undefined}
                      placeholder="1, 2, 3"
                      value={form.taskIDsText}
                      onChange={(e) => setF({ taskIDsText: e.target.value })}
                    />
                    {taskIDs === null && (
                      <p role="alert" id="n-tasks-warn" className="text-destructive text-xs">
                        {idHint}
                      </p>
                    )}
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-assets">{t("Restrict to asset IDs")}</Label>
                    <Input
                      id="n-assets"
                      aria-invalid={assetIDs === null}
                      aria-describedby={assetIDs === null ? "n-assets-warn" : undefined}
                      placeholder="10, 11"
                      value={form.assetIDsText}
                      onChange={(e) => setF({ assetIDsText: e.target.value })}
                    />
                    {assetIDs === null && (
                      <p role="alert" id="n-assets-warn" className="text-destructive text-xs">
                        {idHint}
                      </p>
                    )}
                    <p className="text-muted-foreground text-xs">
                      {t("Empty task/asset = no restriction; when filled, the finding must intersect them.")}
                    </p>
                  </div>
                  <div className="flex items-center gap-2 text-sm">
                    <Switch
                      checked={form.onStatusChange}
                      onCheckedChange={(v) => setF({ onStatusChange: v })}
                      aria-label={t("Include status changes")}
                    />
                    {t("Also push when a finding's status changes (realtime mode only)")}
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-2 text-sm">
                <Switch checked={form.enabled} onCheckedChange={(v) => setF({ enabled: v })} aria-label={t("Enable")} />
                {t("Enable this channel")}
              </div>
            </div>

            {editing && !channelStale && (
              <p className="text-muted-foreground text-xs">
                {t("Test messages use the saved recipient. Unsaved edits do not apply.")}
              </p>
            )}
            <div className="flex flex-wrap gap-2 pt-2 pb-6">
              <Button
                onClick={saveForm}
                disabled={editorBusy || channelStale || !rateValid || !taskIDs || !assetIDs || fields.length === 0}
              >
                {editing ? t("Save") : t("Add")}
              </Button>
              {editing && (
                <Button variant="outline" onClick={testChannel} disabled={editorBusy || channelStale}>
                  <SendIcon /> {t("Send test message")}
                </Button>
              )}
            </div>
          </div>
        </SheetContent>
      </Sheet>
    </div>
  );
}
