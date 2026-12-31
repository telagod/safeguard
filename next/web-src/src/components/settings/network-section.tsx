"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  CheckCircle2Icon,
  Loader2Icon,
  PencilIcon,
  PlayIcon,
  PlusIcon,
  RefreshCwIcon,
  RotateCwIcon,
  SaveIcon,
  Trash2Icon,
  UploadIcon,
} from "lucide-react";
import { toast } from "sonner";

import { emptySecretState, type SecretFieldState, SecretInput, serializeSecretField } from "@/components/secret-input";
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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogBody,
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
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { toneClasses } from "@/lib/status";
import { formatRelativeTime } from "@/lib/time";
import type { EgressSettings, EgressStatus, ProxyEntry, ProxyTestResult, PublicEgress } from "@/lib/types";
import { cn } from "@/lib/utils";

function modeDescription(mode: string): string {
  switch (mode) {
    case "direct":
      return t("Direct outbound connections from the runner without an upstream proxy (default).");
    case "proxy":
      return t("Route outbound traffic through the single global proxy configured below.");
    case "pool":
      return t("Distribute outbound traffic across enabled healthy nodes in the proxy pool.");
    case "blocked":
      return t("Block all public egress from sandbox workers.");
    default:
      return "";
  }
}

export function NetworkSection({
  egress,
  egressStatus,
  proxyNodes,
  proxyStatus,
  onSaved,
  onProxyChanged,
}: {
  egress: PublicEgress;
  egressStatus?: EgressStatus;
  proxyNodes: ProxyEntry[];
  proxyStatus?: EgressStatus;
  onSaved: () => Promise<void>;
  onProxyChanged: () => Promise<void>;
}) {
  const [mode, setMode] = React.useState<EgressSettings["mode"]>((egress.mode as EgressSettings["mode"]) || "direct");
  const [rotateMode, setRotateMode] = React.useState<EgressSettings["rotate_mode"]>(
    (egress.rotate_mode as EgressSettings["rotate_mode"]) || "off",
  );
  const [rotateInterval, setRotateInterval] = React.useState(String(egress.rotate_interval_sec));
  const [skipUnhealthy, setSkipUnhealthy] = React.useState(Boolean(egress.skip_unhealthy));
  const [globalProxy, setGlobalProxy] = React.useState<SecretFieldState>(emptySecretState);
  const [privateProxy, setPrivateProxy] = React.useState<SecretFieldState>(emptySecretState);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");
  const [testingProxy, setTestingProxy] = React.useState(false);
  const [proxyTestResult, setProxyTestResult] = React.useState<ProxyTestResult | null>(null);

  // Proxy pool controls
  const [addingNode, setAddingNode] = React.useState(false);
  const [newLabel, setNewLabel] = React.useState("");
  const [newAddress, setNewAddress] = React.useState("");
  const [newEnabled, setNewEnabled] = React.useState(true);
  const [submittingNode, setSubmittingNode] = React.useState(false);
  const [addError, setAddError] = React.useState("");

  const [bulkOpen, setBulkOpen] = React.useState(false);
  const [bulkText, setBulkText] = React.useState("");
  const [bulkImporting, setBulkImporting] = React.useState(false);

  const [checkingAll, setCheckingAll] = React.useState(false);
  const [rotating, setRotating] = React.useState(false);
  const [checkingId, setCheckingId] = React.useState<number | null>(null);
  const [togglingId, setTogglingId] = React.useState<number | null>(null);

  const [editingNode, setEditingNode] = React.useState<ProxyEntry | null>(null);
  const [editLabel, setEditLabel] = React.useState("");
  const [editAddress, setEditAddress] = React.useState("");
  const [savingEdit, setSavingEdit] = React.useState(false);

  const [deletingNode, setDeletingNode] = React.useState<ProxyEntry | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  const lastServerKey = React.useRef("");
  React.useEffect(() => {
    const key = JSON.stringify(egress);
    if (key === lastServerKey.current) return;
    lastServerKey.current = key;
    setMode((egress.mode as EgressSettings["mode"]) || "direct");
    setRotateMode((egress.rotate_mode as EgressSettings["rotate_mode"]) || "off");
    setRotateInterval(String(egress.rotate_interval_sec));
    setSkipUnhealthy(Boolean(egress.skip_unhealthy));
  }, [egress]);

  async function handleSaveEgress(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    const globalVal = serializeSecretField(globalProxy);
    const privateVal = serializeSecretField(privateProxy);
    const payload: Partial<EgressSettings> = {
      mode,
      rotate_mode: rotateMode,
      rotate_interval_sec: Math.trunc(Number(rotateInterval) || 300),
      skip_unhealthy: skipUnhealthy,
      ...(globalVal !== undefined ? { global_proxy: globalVal } : {}),
      ...(privateVal !== undefined ? { private_proxy: privateVal } : {}),
    };
    try {
      await api.putSettings({ egress: payload } as unknown as Record<string, unknown>);
      setGlobalProxy(emptySecretState());
      setPrivateProxy(emptySecretState());
      toast.success(t("Network & egress settings saved"));
      await onSaved();
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  async function handleTestGlobalProxy() {
    const val = globalProxy.value.trim();
    if (!val) {
      toast.info(t("Enter a proxy URL in the input box to test it"));
      return;
    }
    setTestingProxy(true);
    setProxyTestResult(null);
    try {
      const res = await api.testProxy(val);
      setProxyTestResult(res);
    } catch (err) {
      setProxyTestResult({ ok: false, error: (err as Error).message });
    } finally {
      setTestingProxy(false);
    }
  }

  async function handleAddNode(e: React.FormEvent) {
    e.preventDefault();
    setAddError("");
    const addr = newAddress.trim();
    if (!addr) {
      setAddError(t("Proxy address is required"));
      return;
    }
    setSubmittingNode(true);
    try {
      await api.addProxy(newLabel.trim(), addr, newEnabled);
      setNewLabel("");
      setNewAddress("");
      setNewEnabled(true);
      setAddingNode(false);
      toast.success(t("Proxy node added"));
      await onProxyChanged();
    } catch (err) {
      const msg = (err as Error).message;
      setAddError(msg);
      toast.error(msg);
    } finally {
      setSubmittingNode(false);
    }
  }

  async function handleBulkImport() {
    const lines = bulkText
      .split(/\r?\n/)
      .map((l) => l.trim())
      .filter(Boolean);
    if (lines.length === 0) {
      toast.error(t("Paste at least one proxy URL"));
      return;
    }
    setBulkImporting(true);
    let okCount = 0;
    let failCount = 0;
    let lastErr = "";
    for (const line of lines) {
      const pipe = line.indexOf("|");
      const label = pipe >= 0 ? line.slice(0, pipe).trim() : "";
      const address = pipe >= 0 ? line.slice(pipe + 1).trim() : line;
      try {
        await api.addProxy(label, address, true);
        okCount++;
      } catch (err) {
        failCount++;
        lastErr = (err as Error).message;
      }
    }
    setBulkImporting(false);
    await onProxyChanged();
    if (failCount === 0) {
      toast.success(t("Imported {ok} proxy nodes", { ok: okCount }));
      setBulkText("");
      setBulkOpen(false);
    } else {
      toast.warning(
        t("Imported {ok} nodes, {failed} failed ({error})", {
          ok: okCount,
          failed: failCount,
          error: lastErr,
        }),
      );
    }
  }

  async function handleCheckAll() {
    setCheckingAll(true);
    try {
      const res = await api.checkAllProxies();
      toast.success(
        t("Checked {checked} nodes: {ok} healthy, {failed} failed", {
          checked: res.checked,
          ok: res.ok_count,
          failed: res.failed_count,
        }),
      );
      await onProxyChanged();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setCheckingAll(false);
    }
  }

  async function handleRotate() {
    setRotating(true);
    try {
      const res = await api.rotateProxy();
      if (res.ok) {
        toast.success(
          res.entry ? t("Rotated active proxy to {label}", { label: res.entry.label }) : t("Proxy rotated"),
        );
        await onProxyChanged();
      } else {
        toast.error(res.error ? res.error : t("Rotate failed"));
      }
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setRotating(false);
    }
  }

  async function handleCheckNode(id: number) {
    setCheckingId(id);
    try {
      const res = await api.checkProxy(id);
      if (res.ok) {
        toast.success(
          t("Proxy reachable · {latency}ms · {ip}", {
            latency: res.latency_ms ?? 0,
            ip: res.egress_ip ? res.egress_ip : "—",
          }),
        );
      } else {
        toast.error(res.error ? res.error : t("Proxy check failed"));
      }
      await onProxyChanged();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setCheckingId(null);
    }
  }

  async function handleToggleNode(node: ProxyEntry, enabled: boolean) {
    setTogglingId(node.id);
    try {
      await api.updateProxy(node.id, { enabled });
      await onProxyChanged();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setTogglingId(null);
    }
  }

  async function handleSaveEdit(e: React.FormEvent) {
    e.preventDefault();
    if (!editingNode) return;
    setSavingEdit(true);
    try {
      const body: { label?: string; address?: string } = { label: editLabel.trim() };
      if (editAddress.trim()) body.address = editAddress.trim();
      await api.updateProxy(editingNode.id, body);
      toast.success(t("Proxy node updated"));
      setEditingNode(null);
      await onProxyChanged();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSavingEdit(false);
    }
  }

  async function handleDeleteNode() {
    if (!deletingNode) return;
    setDeleting(true);
    try {
      await api.deleteProxy(deletingNode.id);
      toast.success(t("Proxy node removed"));
      setDeletingNode(null);
      await onProxyChanged();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setDeleting(false);
    }
  }

  const effectiveStatus = proxyStatus?.pushed ? proxyStatus : (egressStatus ?? proxyStatus);

  return (
    <div className="grid gap-4">
      <Card>
        <CardHeader>
          <CardTitle>{t("Network & egress")}</CardTitle>
          <CardDescription>
            {t("Configure how sandbox workers route outbound traffic and rotate upstream proxies.")}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form noValidate onSubmit={(e) => void handleSaveEgress(e)} className="grid gap-4">
            {error && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            )}

            <div className="grid gap-1.5">
              <Label htmlFor="egress-mode">{t("Egress mode")}</Label>
              <Select
                value={mode}
                disabled={saving}
                onValueChange={(v) => {
                  setMode(v as EgressSettings["mode"]);
                  setError("");
                }}
              >
                <SelectTrigger id="egress-mode" className="w-full sm:max-w-sm">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="direct">{t("Direct (default)")}</SelectItem>
                  <SelectItem value="proxy">{t("Single proxy")}</SelectItem>
                  <SelectItem value="pool">{t("Proxy pool")}</SelectItem>
                  <SelectItem value="blocked">{t("Blocked")}</SelectItem>
                </SelectContent>
              </Select>
              <p className="text-muted-foreground text-xs">{modeDescription(mode)}</p>
            </div>

            <div className="grid gap-2">
              <SecretInput
                id="egress-global-proxy"
                label={t("Global proxy")}
                description={t("Required when egress mode is Single proxy. Supports http://, https://, and socks5://.")}
                isSet={egress.global_proxy_set}
                hint={egress.global_proxy_hint}
                state={globalProxy}
                disabled={saving}
                placeholder="http://user:pass@proxy.example:8080"
                onChange={(next) => {
                  setGlobalProxy(next);
                  setProxyTestResult(null);
                }}
              />
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={testingProxy || saving}
                  onClick={() => void handleTestGlobalProxy()}
                >
                  {testingProxy ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
                  {testingProxy ? t("Testing…") : t("Test proxy")}
                </Button>
                {proxyTestResult && (
                  <span
                    role="status"
                    className={cn(
                      "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-xs",
                      proxyTestResult.ok ? toneClasses.green : toneClasses.red,
                    )}
                  >
                    {proxyTestResult.ok ? (
                      <>
                        <CheckCircle2Icon className="size-3.5" aria-hidden="true" />
                        {t("OK · {latency}ms · {ip}", {
                          latency: proxyTestResult.latency_ms ?? 0,
                          ip: proxyTestResult.egress_ip ? proxyTestResult.egress_ip : "—",
                        })}
                      </>
                    ) : (
                      <>
                        <AlertCircleIcon className="size-3.5" aria-hidden="true" />
                        {proxyTestResult.error ? proxyTestResult.error : t("Proxy test failed")}
                      </>
                    )}
                  </span>
                )}
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="egress-rotate-mode">{t("Pool rotation mode")}</Label>
                <Select
                  value={rotateMode}
                  disabled={saving}
                  onValueChange={(v) => setRotateMode(v as EgressSettings["rotate_mode"])}
                >
                  <SelectTrigger id="egress-rotate-mode" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="off">off</SelectItem>
                    <SelectItem value="interval">interval</SelectItem>
                    <SelectItem value="per_request">per_request</SelectItem>
                    <SelectItem value="sticky">sticky</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="egress-rotate-interval">{t("Rotation interval (seconds)")}</Label>
                <Input
                  id="egress-rotate-interval"
                  type="number"
                  min={30}
                  max={86400}
                  value={rotateInterval}
                  disabled={saving || rotateMode !== "interval"}
                  onChange={(e) => setRotateInterval(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("30–86400s; editable only in interval mode.")}</p>
              </div>
            </div>

            <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
              <div className="grid gap-0.5">
                <Label htmlFor="egress-skip-unhealthy" className="cursor-pointer">
                  {t("Skip unhealthy nodes")}
                </Label>
                <p className="text-muted-foreground text-xs">
                  {t("Route pool traffic only through nodes that passed their latest health check.")}
                </p>
              </div>
              <Switch
                id="egress-skip-unhealthy"
                checked={skipUnhealthy}
                disabled={saving}
                onCheckedChange={setSkipUnhealthy}
              />
            </div>

            <SecretInput
              id="egress-private-proxy"
              label={t("Private egress proxy")}
              description={t("Dedicated proxy used only by commands permitted to reach private targets.")}
              isSet={egress.private_proxy_set}
              hint={egress.private_proxy_hint}
              state={privateProxy}
              disabled={saving}
              placeholder="socks5://10.0.0.5:1080"
              onChange={setPrivateProxy}
            />

            <div className="bg-muted/30 flex flex-wrap items-center justify-between gap-3 rounded-lg border px-3 py-2.5 text-xs">
              <div className="grid gap-0.5">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{t("Runner egress sync")}</span>
                  <span
                    className={cn(
                      "inline-flex rounded border px-1.5 py-0.5 text-[11px] font-medium",
                      effectiveStatus?.pushed ? toneClasses.green : toneClasses.amber,
                    )}
                  >
                    {effectiveStatus?.pushed ? t("Pushed") : t("Not pushed")}
                  </span>
                  {effectiveStatus?.last_push_at && (
                    <span className="text-muted-foreground">
                      {t("Last pushed {time}", { time: formatRelativeTime(effectiveStatus.last_push_at) })}
                    </span>
                  )}
                </div>
                {effectiveStatus?.last_error ? (
                  <p className="text-destructive">{effectiveStatus.last_error}</p>
                ) : (
                  <p className="text-muted-foreground">
                    {t("Normally pushed to the runner automatically; the change takes effect for new commands.")}
                  </p>
                )}
              </div>
            </div>

            <div>
              <Button type="submit" disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {saving ? t("Saving…") : t("Save egress settings")}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      {/* Proxy pool */}
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="grid gap-1">
            <CardTitle>{t("Proxy pool")}</CardTitle>
            <CardDescription>{t("Manage upstream proxy nodes used when egress mode is set to pool.")}</CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <Button type="button" size="sm" variant="default" onClick={() => setAddingNode((v) => !v)}>
              <PlusIcon />
              {t("Add node")}
            </Button>
            <Button type="button" size="sm" variant="outline" onClick={() => setBulkOpen(true)}>
              <UploadIcon />
              {t("Bulk import")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={checkingAll || proxyNodes.length === 0}
              onClick={() => void handleCheckAll()}
            >
              {checkingAll ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
              {t("Check all")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={rotating || proxyNodes.length === 0}
              onClick={() => void handleRotate()}
            >
              {rotating ? <Loader2Icon className="animate-spin" /> : <RotateCwIcon />}
              {t("Rotate")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="grid gap-4">
          {addingNode && (
            <form onSubmit={(e) => void handleAddNode(e)} className="bg-muted/20 grid gap-3 rounded-lg border p-3">
              {addError && (
                <Alert variant="destructive">
                  <AlertCircleIcon />
                  <AlertDescription>{addError}</AlertDescription>
                </Alert>
              )}
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1">
                  <Label htmlFor="proxy-new-label" className="text-xs">
                    {t("Label (optional)")}
                  </Label>
                  <Input
                    id="proxy-new-label"
                    value={newLabel}
                    placeholder="eu-west-1"
                    disabled={submittingNode}
                    onChange={(e) => setNewLabel(e.target.value)}
                  />
                </div>
                <div className="grid gap-1">
                  <Label htmlFor="proxy-new-address" className="text-xs">
                    {t("Proxy URL")}
                  </Label>
                  <Input
                    id="proxy-new-address"
                    value={newAddress}
                    placeholder="http://proxy.example:8080"
                    disabled={submittingNode}
                    onChange={(e) => setNewAddress(e.target.value)}
                    className="font-mono text-xs"
                  />
                </div>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <Switch
                    id="proxy-new-enabled"
                    checked={newEnabled}
                    disabled={submittingNode}
                    onCheckedChange={setNewEnabled}
                  />
                  <Label htmlFor="proxy-new-enabled" className="cursor-pointer text-xs">
                    {t("Enabled")}
                  </Label>
                </div>
                <div className="flex items-center gap-2">
                  <Button type="button" size="sm" variant="ghost" onClick={() => setAddingNode(false)}>
                    {t("Cancel")}
                  </Button>
                  <Button type="submit" size="sm" disabled={submittingNode}>
                    {submittingNode && <Loader2Icon className="animate-spin" />}
                    {t("Save node")}
                  </Button>
                </div>
              </div>
            </form>
          )}

          <div className="overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("Label")}</TableHead>
                  <TableHead>{t("Address")}</TableHead>
                  <TableHead>{t("Enabled")}</TableHead>
                  <TableHead>{t("Last check")}</TableHead>
                  <TableHead className="text-right">{t("Actions")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {proxyNodes.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={5} className="text-muted-foreground py-6 text-center">
                      {t("No proxy nodes configured yet.")}
                    </TableCell>
                  </TableRow>
                ) : (
                  proxyNodes.map((node) => (
                    <TableRow key={node.id}>
                      <TableCell className="font-medium">{node.label}</TableCell>
                      <TableCell className="font-mono text-xs">{node.address_hint}</TableCell>
                      <TableCell>
                        <Switch
                          checked={node.enabled}
                          disabled={togglingId === node.id}
                          aria-label={t("Toggle {label}", { label: node.label })}
                          onCheckedChange={(checked) => void handleToggleNode(node, checked)}
                        />
                      </TableCell>
                      <TableCell className="text-xs">
                        {node.last_check_at ? (
                          <div className="grid gap-0.5">
                            {node.last_check_ok ? (
                              <span className="font-mono text-emerald-700 dark:text-emerald-300">
                                {`${node.latency_ms ?? 0}ms · ${node.egress_ip ? node.egress_ip : "—"}`}
                              </span>
                            ) : (
                              <span className="text-destructive">
                                {node.last_check_error ? node.last_check_error : t("Check failed")}
                              </span>
                            )}
                            <span className="text-muted-foreground text-[11px]">
                              {formatRelativeTime(node.last_check_at)}
                            </span>
                          </div>
                        ) : (
                          <span className="text-muted-foreground">{t("Not checked")}</span>
                        )}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="inline-flex items-center justify-end gap-1">
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            disabled={checkingId === node.id}
                            onClick={() => void handleCheckNode(node.id)}
                          >
                            {checkingId === node.id ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
                            {t("Check")}
                          </Button>
                          <Button
                            type="button"
                            size="icon-xs"
                            variant="ghost"
                            aria-label={t("Edit {label}", { label: node.label })}
                            onClick={() => {
                              setEditingNode(node);
                              setEditLabel(node.label);
                              setEditAddress("");
                            }}
                          >
                            <PencilIcon />
                          </Button>
                          <Button
                            type="button"
                            size="icon-xs"
                            variant="ghost"
                            aria-label={t("Delete {label}", { label: node.label })}
                            className="text-muted-foreground hover:text-destructive"
                            onClick={() => setDeletingNode(node)}
                          >
                            <Trash2Icon />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
        </CardContent>
      </Card>

      {/* Bulk import dialog */}
      <Dialog open={bulkOpen} onOpenChange={setBulkOpen}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>{t("Bulk import proxy nodes")}</DialogTitle>
            <DialogDescription>
              {t("Enter one proxy per line as either label | url or a bare proxy URL.")}
            </DialogDescription>
          </DialogHeader>
          <DialogBody className="grid gap-2">
            <Label htmlFor="bulk-proxies">{t("Proxy list")}</Label>
            <Textarea
              id="bulk-proxies"
              rows={6}
              value={bulkText}
              disabled={bulkImporting}
              placeholder={"eu-1 | http://proxy1.example:8080\nsocks5://proxy2.example:1080"}
              onChange={(e) => setBulkText(e.target.value)}
              className="font-mono text-xs"
            />
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" disabled={bulkImporting} onClick={() => setBulkOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button type="button" disabled={bulkImporting} onClick={() => void handleBulkImport()}>
              {bulkImporting && <Loader2Icon className="animate-spin" />}
              {bulkImporting ? t("Importing…") : t("Import")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Edit node dialog */}
      <Dialog open={editingNode !== null} onOpenChange={(o) => !o && setEditingNode(null)}>
        <DialogContent size="md">
          <form onSubmit={(e) => void handleSaveEdit(e)} className="flex min-h-0 flex-1 flex-col">
            <DialogHeader>
              <DialogTitle>{t("Edit proxy node")}</DialogTitle>
              <DialogDescription>
                {t("Update the display label or provide a new address. Leave address blank to keep it unchanged.")}
              </DialogDescription>
            </DialogHeader>
            <DialogBody className="grid gap-3">
              <div className="grid gap-1.5">
                <Label htmlFor="edit-proxy-label">{t("Label")}</Label>
                <Input
                  id="edit-proxy-label"
                  value={editLabel}
                  disabled={savingEdit}
                  onChange={(e) => setEditLabel(e.target.value)}
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="edit-proxy-address">{t("New address (optional)")}</Label>
                <Input
                  id="edit-proxy-address"
                  value={editAddress}
                  disabled={savingEdit}
                  placeholder={editingNode?.address_hint ? editingNode.address_hint : "http://proxy.example:8080"}
                  onChange={(e) => setEditAddress(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
            </DialogBody>
            <DialogFooter>
              <Button type="button" variant="outline" disabled={savingEdit} onClick={() => setEditingNode(null)}>
                {t("Cancel")}
              </Button>
              <Button type="submit" disabled={savingEdit}>
                {savingEdit && <Loader2Icon className="animate-spin" />}
                {t("Save")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete confirmation */}
      <AlertDialog open={deletingNode !== null} onOpenChange={(o) => !o && setDeletingNode(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete proxy node?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingNode
                ? t("Remove {label} ({address}) from the proxy pool?", {
                    label: deletingNode.label,
                    address: deletingNode.address_hint,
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
                void handleDeleteNode();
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
