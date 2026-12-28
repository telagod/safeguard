"use client";

import * as React from "react";

import { CpuIcon, PlusIcon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { FailoverPoolTab } from "@/components/models/failover-pool-tab";
import { ProfileCard } from "@/components/models/profile-card";
import { ProfileSheet } from "@/components/models/profile-sheet";
import { RetryPolicyTab } from "@/components/models/retry-editor";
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
import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { LLMPoolMember, LLMProfile } from "@/lib/types";

const MODEL_TABS = ["profiles", "pool", "retry"] as const;

export default function ModelsPage() {
  const [tab, setTab] = useQueryState("tab", "profiles", MODEL_TABS);
  const [sheetOpen, setSheetOpen] = React.useState(false);
  const [sheetKey, setSheetKey] = React.useState(0);
  const [editingProfile, setEditingProfile] = React.useState<LLMProfile | null>(null);
  const [deletingProfile, setDeletingProfile] = React.useState<LLMProfile | null>(null);
  const [deleting, setDeleting] = React.useState(false);
  const [activatingId, setActivatingId] = React.useState<number | null>(null);
  const [testingId, setTestingId] = React.useState<number | null>(null);

  const snapshot = useSnapshot(
    "models:overview",
    async (signal) => {
      const [profilesRes, pool] = await Promise.all([api.llmProfiles(signal), api.llmPool(signal)]);
      return { profiles: profilesRes.profiles ?? profilesRes.items ?? [], pool };
    },
    10_000,
  );

  const profiles = snapshot.value?.profiles ?? [];
  const pool = snapshot.value?.pool;
  const poolById = React.useMemo(() => {
    const map = new Map<number, LLMPoolMember>();
    for (const m of pool?.chain ?? []) map.set(m.profile_id, m);
    return map;
  }, [pool]);

  function openCreate() {
    setEditingProfile(null);
    setSheetKey((k) => k + 1);
    setSheetOpen(true);
  }

  function openEdit(profile: LLMProfile) {
    setEditingProfile(profile);
    setSheetKey((k) => k + 1);
    setSheetOpen(true);
  }

  async function handleActivate(profile: LLMProfile) {
    setActivatingId(profile.id);
    try {
      await api.activateLLMProfile(profile.id);
      toast.success(t("Activated {name}", { name: profile.name }));
      await snapshot.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setActivatingId(null);
    }
  }

  async function handleTest(profile: LLMProfile) {
    setTestingId(profile.id);
    try {
      const res = await api.testLLM({
        profile_id: profile.id,
        provider: profile.format,
        model: profile.model,
        base_url: profile.base_url,
        proxy: profile.proxy,
        thinking_type: profile.thinking_type,
        reasoning_effort: profile.reasoning_effort,
        user_agent: profile.user_agent,
        max_tokens_field: profile.max_tokens_field,
      });
      if (res.ok) {
        toast.success(
          t("{name}: OK ({latency}ms) — {reply}", {
            name: profile.name,
            latency: res.latency_ms ?? 0,
            reply: res.reply ? res.reply : "ok",
          }),
        );
      } else {
        toast.error(t("{name}: {error}", { name: profile.name, error: res.error ? res.error : t("Test failed") }));
      }
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setTestingId(null);
    }
  }

  async function handleConfirmDelete() {
    if (!deletingProfile) return;
    setDeleting(true);
    try {
      await api.deleteLLMProfile(deletingProfile.id);
      toast.success(t("Deleted {name}", { name: deletingProfile.name }));
      setDeletingProfile(null);
      await snapshot.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
      setDeletingProfile(null);
    } finally {
      setDeleting(false);
    }
  }

  return (
    <div className="grid gap-4">
      <PageHeader
        title={t("Model channels")}
        description={t("Manage LLM profiles, failover pool ordering, and five-layer retry policies.")}
        actions={
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void snapshot.refresh(true)}
              aria-label={t("Refresh")}
            >
              <RefreshCwIcon className={snapshot.refreshing ? "animate-spin" : undefined} />
              {t("Refresh")}
            </Button>
            <Button type="button" size="sm" onClick={openCreate}>
              <PlusIcon />
              {t("New profile")}
            </Button>
          </>
        }
      />

      {snapshot.error && (
        <Alert variant="destructive">
          <AlertDescription>{snapshot.error.message}</AlertDescription>
        </Alert>
      )}

      <Tabs value={tab} onValueChange={setTab} className="gap-4">
        <TabsList>
          <TabsTrigger value="profiles">{t("Profiles")}</TabsTrigger>
          <TabsTrigger value="pool">{t("Failover pool")}</TabsTrigger>
          <TabsTrigger value="retry">{t("Retry policy")}</TabsTrigger>
        </TabsList>

        <TabsContent value="profiles">
          {!snapshot.value && snapshot.refreshing && (
            <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
              <Skeleton className="h-56 w-full rounded-xl" />
              <Skeleton className="h-56 w-full rounded-xl" />
              <Skeleton className="h-56 w-full rounded-xl" />
            </div>
          )}
          {Boolean(snapshot.value || !snapshot.refreshing) && profiles.length === 0 && (
            <Empty className="bg-card border py-12">
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <CpuIcon />
                </EmptyMedia>
                <EmptyTitle>{t("No model channels configured")}</EmptyTitle>
                <EmptyDescription>
                  {t("Create your first LLM profile to power automated runs and failover.")}
                </EmptyDescription>
              </EmptyHeader>
              <EmptyContent>
                <Button type="button" onClick={openCreate}>
                  <PlusIcon />
                  {t("New profile")}
                </Button>
              </EmptyContent>
            </Empty>
          )}
          {profiles.length > 0 && (
            <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
              {profiles.map((p) => (
                <ProfileCard
                  key={p.id}
                  profile={p}
                  poolMember={poolById.get(p.id)}
                  activating={activatingId === p.id}
                  testing={testingId === p.id}
                  onActivate={(prof) => void handleActivate(prof)}
                  onTest={(prof) => void handleTest(prof)}
                  onEdit={openEdit}
                  onDelete={setDeletingProfile}
                />
              ))}
            </div>
          )}
        </TabsContent>

        <TabsContent value="pool">
          <FailoverPoolTab pool={pool} onRefresh={() => snapshot.refresh(true)} />
        </TabsContent>

        <TabsContent value="retry">
          <RetryPolicyTab />
        </TabsContent>
      </Tabs>

      <ProfileSheet
        key={sheetKey}
        open={sheetOpen}
        profile={editingProfile}
        onOpenChange={setSheetOpen}
        onSaved={() => void snapshot.refresh(true)}
      />

      <AlertDialog open={deletingProfile !== null} onOpenChange={(o) => !o && setDeletingProfile(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete model profile?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingProfile
                ? t("This will permanently remove {name} ({model}). Active profiles cannot be deleted.", {
                    name: deletingProfile.name,
                    model: deletingProfile.model,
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
                void handleConfirmDelete();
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
