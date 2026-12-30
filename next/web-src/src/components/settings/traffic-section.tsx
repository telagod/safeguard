"use client";

import * as React from "react";

import { AlertCircleIcon, EyeOffIcon, Loader2Icon, SaveIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import type { AuditEntry, RetentionSettings } from "@/lib/types";

export function TrafficSection({
  retention,
  auditEntries,
  onSaved,
  onAuditRefresh,
}: {
  retention: RetentionSettings;
  auditEntries: AuditEntry[];
  onSaved: () => Promise<void>;
  onAuditRefresh: () => Promise<void>;
}) {
  const [egressDays, setEgressDays] = React.useState(String(retention.egress_days));
  const [eventsDays, setEventsDays] = React.useState(String(retention.events_days));
  const [usageDays, setUsageDays] = React.useState(String(retention.usage_days));
  const [runDays, setRunDays] = React.useState(String(retention.run_days));
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");
  const [purgeOpen, setPurgeOpen] = React.useState(false);
  const [purging, setPurging] = React.useState(false);

  const lastKey = React.useRef("");
  React.useEffect(() => {
    const key = JSON.stringify(retention);
    if (key === lastKey.current) return;
    lastKey.current = key;
    setEgressDays(String(retention.egress_days));
    setEventsDays(String(retention.events_days));
    setUsageDays(String(retention.usage_days));
    setRunDays(String(retention.run_days));
  }, [retention]);

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    const eg = Math.trunc(Number(egressDays));
    const ev = Math.trunc(Number(eventsDays));
    const us = Math.trunc(Number(usageDays));
    const rd = Math.trunc(Number(runDays));
    if (
      !Number.isFinite(eg) ||
      eg < 0 ||
      !Number.isFinite(ev) ||
      ev < 0 ||
      !Number.isFinite(us) ||
      us < 0 ||
      !Number.isFinite(rd) ||
      rd < 0
    ) {
      setError(t("Retention days must be 0 or greater"));
      return;
    }
    setSaving(true);
    setError("");
    try {
      await api.putSettings({
        retention: {
          ...retention,
          egress_days: eg,
          events_days: ev,
          usage_days: us,
          run_days: rd,
        },
      });
      toast.success(t("Retention settings saved"));
      await onSaved();
      await onAuditRefresh();
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  async function handlePurge() {
    setPurging(true);
    try {
      const res = await api.purgeEgress();
      toast.success(t("Purged {count} egress events", { count: res.deleted }));
      setPurgeOpen(false);
      await onAuditRefresh();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setPurging(false);
    }
  }

  return (
    <div className="grid gap-4">
      <div className="bg-muted/30 text-muted-foreground rounded-lg border p-3.5 text-xs leading-relaxed">
        {t(
          "Outbound egress audit records are streamed from the runner egress.jsonl into v2_egress_events and can be inspected in each run's Network tab or in global audit logs.",
        )}
      </div>

      {/* Phase 2 MITM preview */}
      <Card className="border-dashed">
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="flex items-center gap-2 text-base">
              <EyeOffIcon className="text-muted-foreground size-4" aria-hidden="true" />
              {t("Traffic recording (MITM decryption)")}
            </CardTitle>
            <Badge variant="outline">{t("Phase 2 preview")}</Badge>
          </div>
          <CardDescription>
            {t(
              "Read-only preview. Current egress forensics logs metadata only (host, port, resolved IP, decision, bytes, status) and does not perform TLS decryption.",
            )}
          </CardDescription>
        </CardHeader>
      </Card>

      {/* Retention */}
      <Card>
        <CardHeader>
          <CardTitle>{t("Data retention")}</CardTitle>
          <CardDescription>{t("Set retention windows in days. Set 0 to retain records permanently.")}</CardDescription>
        </CardHeader>
        <CardContent>
          <form noValidate onSubmit={(e) => void handleSave(e)} className="grid gap-4">
            {error && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              <div className="grid gap-1.5">
                <Label htmlFor="ret-egress">{t("Egress events (days)")}</Label>
                <Input
                  id="ret-egress"
                  type="number"
                  min={0}
                  value={egressDays}
                  disabled={saving}
                  onChange={(e) => setEgressDays(e.target.value)}
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="ret-events">{t("Run events (days)")}</Label>
                <Input
                  id="ret-events"
                  type="number"
                  min={0}
                  value={eventsDays}
                  disabled={saving}
                  onChange={(e) => setEventsDays(e.target.value)}
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="ret-run">{t("Finished runs & task files (days)")}</Label>
                <Input
                  id="ret-run"
                  type="number"
                  min={0}
                  value={runDays}
                  disabled={saving}
                  onChange={(e) => setRunDays(e.target.value)}
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="ret-usage">{t("LLM usage logs (days)")}</Label>
                <Input
                  id="ret-usage"
                  type="number"
                  min={0}
                  value={usageDays}
                  disabled={saving}
                  onChange={(e) => setUsageDays(e.target.value)}
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2">
              <Button type="submit" disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {saving ? t("Saving…") : t("Save retention")}
              </Button>
              <Button type="button" variant="destructive" size="sm" onClick={() => setPurgeOpen(true)}>
                <Trash2Icon />
                {t("Purge egress events")}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      {/* Recent audit log */}
      <Card>
        <CardHeader>
          <CardTitle>{t("Recent audit log")}</CardTitle>
          <CardDescription>{t("Latest 20 configuration and operator actions recorded by the server.")}</CardDescription>
        </CardHeader>
        <CardContent>
          <div className="overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("Time")}</TableHead>
                  <TableHead>{t("Actor")}</TableHead>
                  <TableHead>{t("Action")}</TableHead>
                  <TableHead>{t("Target")}</TableHead>
                  <TableHead>{t("Detail")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {auditEntries.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={5} className="text-muted-foreground py-6 text-center">
                      {t("No audit entries yet.")}
                    </TableCell>
                  </TableRow>
                ) : (
                  auditEntries.map((entry) => (
                    <TableRow key={entry.id}>
                      <TableCell className="text-muted-foreground font-mono text-xs whitespace-nowrap">
                        {formatShortDateTime(entry.ts)}
                      </TableCell>
                      <TableCell className="font-mono text-xs">{entry.actor}</TableCell>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-[11px]">
                          {entry.action}
                        </Badge>
                      </TableCell>
                      <TableCell
                        className="max-w-[180px] truncate font-mono text-xs"
                        title={entry.target ? entry.target : undefined}
                      >
                        {entry.target ? entry.target : "—"}
                      </TableCell>
                      <TableCell
                        className="text-muted-foreground max-w-xs truncate text-xs"
                        title={entry.detail ? entry.detail : undefined}
                      >
                        {entry.detail ? entry.detail : "—"}
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
        </CardContent>
      </Card>

      <AlertDialog open={purgeOpen} onOpenChange={setPurgeOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Purge all egress events?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("This permanently deletes stored egress audit records across runs. This action cannot be undone.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={purging}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={purging}
              onClick={(e) => {
                e.preventDefault();
                void handlePurge();
              }}
            >
              {purging ? t("Purging…") : t("Purge")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
