"use client";

import * as React from "react";

import { ArrowUpCircleIcon, RefreshCwIcon, RotateCcwIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { SystemUpdateStatus } from "@/lib/types";

export function SystemUpdateCard() {
  const [status, setStatus] = React.useState<SystemUpdateStatus | null>(null);
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(() => {
    api
      .systemUpdateStatus()
      .then(setStatus)
      .catch(() => setStatus(null));
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  async function checkUpdates() {
    setBusy(true);
    try {
      const next = await api.checkSystemUpdate();
      setStatus(next);
      toast.success(
        next.update_available
          ? t("New version available: {version}", { version: next.latest_version ?? "" })
          : t("Already running the latest release"),
      );
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function applyUpdate() {
    setBusy(true);
    try {
      const next = await api.applySystemUpdate();
      setStatus(next);
      toast.success(t("Update applied; server is restarting"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function rollbackUpdate() {
    setBusy(true);
    try {
      const next = await api.rollbackSystemUpdate();
      setStatus(next);
      toast.success(t("Rolled back to previous binary; server is restarting"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <ArrowUpCircleIcon className="size-4" />
              {t("Platform Updates")}
            </CardTitle>
            <CardDescription>
              {t("Inspect release availability and container or bare-metal upgrade state.")}
            </CardDescription>
          </div>
          {status?.container_managed && <Badge variant="secondary">{t("Container-managed")}</Badge>}
        </div>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <span>
            {t("Current")}: <code className="rounded bg-muted px-1.5 py-0.5">{status?.current_version ?? "dev"}</code>
          </span>
          {status?.latest_version && (
            <span>
              {t("Latest")}: <code className="rounded bg-muted px-1.5 py-0.5">{status.latest_version}</code>
            </span>
          )}
        </div>

        {status?.container_managed ? (
          <div className="rounded-md border bg-muted/40 p-3 text-xs space-y-1">
            <p className="text-muted-foreground">
              {t("Binary self-update is disabled inside Docker containers. Upgrade the stack with:")}
            </p>
            <code className="block rounded bg-background p-2 font-mono">{status.docker_upgrade_command}</code>
          </div>
        ) : (
          <div className="flex flex-wrap gap-2">
            {status?.update_available && (
              <Button size="sm" onClick={applyUpdate} disabled={busy}>
                <ArrowUpCircleIcon className="size-3.5" /> {t("Apply update & restart")}
              </Button>
            )}
            {status?.rollback_available && (
              <Button size="sm" variant="outline" onClick={rollbackUpdate} disabled={busy}>
                <RotateCcwIcon className="size-3.5" /> {t("Rollback binary")}
              </Button>
            )}
          </div>
        )}

        <Button size="sm" variant="outline" onClick={checkUpdates} disabled={busy}>
          <RefreshCwIcon className="size-3.5" /> {busy ? t("Checking…") : t("Check for updates")}
        </Button>
      </CardContent>
    </Card>
  );
}
