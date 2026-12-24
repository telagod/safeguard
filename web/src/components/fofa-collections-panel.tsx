"use client";

import * as React from "react";

import { PlusIcon, RefreshCwIcon, SearchIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AssetCollection, FofaRow, FofaStatus, FofaSyncResult } from "@/lib/types";
import { mapOccurrences } from "@/lib/utils";

export function FofaPanel() {
  const [status, setStatus] = React.useState<FofaStatus | null>(null);
  const [email, setEmail] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [proxy, setProxy] = React.useState("");
  const [enabled, setEnabled] = React.useState(false);
  const [query, setQuery] = React.useState('domain="example.com"');
  const [companyName, setCompanyName] = React.useState("");
  const [saveCollection, setSaveCollection] = React.useState(true);
  const [collectionName, setCollectionName] = React.useState("");
  const [size, setSize] = React.useState("50");
  const [previewRows, setPreviewRows] = React.useState<FofaRow[]>([]);
  const [syncRes, setSyncRes] = React.useState<FofaSyncResult | null>(null);
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(() => {
    api
      .fofaStatus()
      .then((s) => {
        setStatus(s);
        setEnabled(s.enabled);
        setEmail(s.email ?? "");
        setApiKey(s.api_key ?? "");
        setProxy(s.proxy ?? "");
      })
      .catch(() => setStatus(null));
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  async function saveConfig() {
    setBusy(true);
    try {
      const next = await api.fofaConfig({
        enabled,
        email: email.trim(),
        api_key: apiKey.trim() || undefined,
        proxy: proxy.trim(),
      });
      setStatus(next);
      setApiKey(next.api_key ?? "");
      setEmail(next.email ?? "");
      setProxy(next.proxy ?? "");
      toast.success(t("FOFA configuration saved"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function runPreview() {
    setBusy(true);
    try {
      const res = await api.fofaPreview({ query: query.trim(), page: 1, size: Number(size) || 20 });
      setPreviewRows(res.results ?? []);
      toast.success(t("FOFA returned {count} rows", { count: res.results?.length ?? 0 }));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function runSync() {
    setBusy(true);
    try {
      const res = await api.fofaSync({
        query: query.trim(),
        size: Number(size) || 50,
        company_name: companyName.trim() || undefined,
        save_collection: saveCollection,
        collection_name: collectionName.trim() || undefined,
      });
      setSyncRes(res);
      toast.success(t("Imported {count} assets from FOFA", { count: res.imported }));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="text-base">{t("FOFA Cyberspace Search")}</CardTitle>
              <CardDescription>
                {t("Configure FOFA credentials and preview or sync assets into a named collection.")}
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              <Badge variant={status?.key_set ? "secondary" : "outline"}>
                {status?.key_set ? t("API key set") : t("API key missing")}
              </Badge>
              <Switch checked={enabled} onCheckedChange={setEnabled} aria-label={t("Enable FOFA")} />
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="grid gap-3 md:grid-cols-3">
            <div className="grid gap-1">
              <Label className="text-xs">{t("FOFA Email")}</Label>
              <Input value={email} onChange={(e) => setEmail(e.target.value)} placeholder="ops@example.com" />
            </div>
            <div className="grid gap-1">
              <Label className="text-xs">{t("FOFA API Key")}</Label>
              <Input
                type="text"
                value={apiKey}
                onChange={(e) => setApiKey(e.target.value)}
                placeholder={t("Enter FOFA API key")}
              />
            </div>
            <div className="grid gap-1">
              <Label className="text-xs">{t("FOFA Proxy (optional)")}</Label>
              <Input value={proxy} onChange={(e) => setProxy(e.target.value)} placeholder="http://127.0.0.1:7890" />
            </div>
          </div>
          <Button size="sm" onClick={saveConfig} disabled={busy}>
            {t("Save FOFA config")}
          </Button>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Query & Sync")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="grid gap-3 md:grid-cols-3">
            <div className="grid gap-1 md:col-span-2">
              <Label className="text-xs">{t("FOFA query")}</Label>
              <Input value={query} onChange={(e) => setQuery(e.target.value)} className="font-mono text-xs" />
            </div>
            <div className="grid gap-1">
              <Label className="text-xs">{t("Max results")}</Label>
              <Input value={size} onChange={(e) => setSize(e.target.value)} />
            </div>
          </div>
          <div className="grid gap-3 md:grid-cols-2">
            <div className="grid gap-1">
              <Label className="text-xs">{t("Target company (optional)")}</Label>
              <Input value={companyName} onChange={(e) => setCompanyName(e.target.value)} placeholder="Example Corp" />
            </div>
            <div className="grid gap-1">
              <Label className="text-xs">{t("Collection name (optional)")}</Label>
              <Input
                value={collectionName}
                onChange={(e) => setCollectionName(e.target.value)}
                placeholder="fofa-external-edge"
                disabled={!saveCollection}
              />
            </div>
          </div>
          <div className="flex items-center gap-2 text-sm">
            <Checkbox checked={saveCollection} onCheckedChange={(v) => setSaveCollection(v === true)} />
            <span>{t("Save imported assets as a named collection for task scoping")}</span>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="outline" onClick={runPreview} disabled={busy || !query.trim()}>
              <SearchIcon className="size-3.5" /> {t("Preview query")}
            </Button>
            <Button size="sm" onClick={runSync} disabled={busy || !query.trim()}>
              <RefreshCwIcon className="size-3.5" /> {t("Sync to Asset Store")}
            </Button>
          </div>
          {syncRes && (
            <div className="rounded-md border bg-muted/40 p-3 text-xs">
              {t("Imported {count} assets", { count: syncRes.imported })}
              {syncRes.collection_name ? ` · ${syncRes.collection_name}` : ""}
            </div>
          )}
          {previewRows.length > 0 && (
            <div className="max-h-72 overflow-auto rounded-md border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Host</TableHead>
                    <TableHead>IP:Port</TableHead>
                    <TableHead>{t("Title")}</TableHead>
                    <TableHead>Server</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {mapOccurrences(
                    previewRows,
                    (row) => JSON.stringify([row.host, row.ip, row.port, row.protocol, row.domain]),
                    (row, key) => (
                      <TableRow key={key}>
                        <TableCell className="font-mono text-xs">{row.host}</TableCell>
                        <TableCell className="font-mono text-xs">
                          {row.ip}:{row.port}
                        </TableCell>
                        <TableCell className="max-w-48 truncate text-xs">{row.title || "—"}</TableCell>
                        <TableCell className="text-xs">{row.server || "—"}</TableCell>
                      </TableRow>
                    ),
                  )}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

export function CollectionsPanel() {
  const [items, setItems] = React.useState<AssetCollection[]>([]);
  const [name, setName] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(() => {
    api
      .collections()
      .then(setItems)
      .catch(() => setItems([]));
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  async function create() {
    if (!name.trim()) return;
    setBusy(true);
    try {
      await api.createCollection({ name: name.trim(), source: "manual" });
      setName("");
      toast.success(t("Collection created"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function remove(id: number) {
    try {
      await api.deleteCollection(id);
      toast.success(t("Collection deleted"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle className="text-base">{t("Named Asset Collections")}</CardTitle>
            <CardDescription>
              {t("Group synced assets into named collections selectable directly during task creation.")}
            </CardDescription>
          </div>
          <Button size="sm" variant="outline" onClick={load}>
            <RefreshCwIcon className="size-3.5" /> {t("Refresh")}
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex gap-2">
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("New collection name")}
            className="max-w-xs"
          />
          <Button size="sm" onClick={create} disabled={busy || !name.trim()}>
            <PlusIcon className="size-3.5" /> {t("Create")}
          </Button>
        </div>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t("Name")}</TableHead>
              <TableHead>{t("Source")}</TableHead>
              <TableHead>{t("Query")}</TableHead>
              <TableHead className="w-24">{t("Assets")}</TableHead>
              <TableHead className="w-16" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.length === 0 ? (
              <TableRow>
                <TableCell colSpan={5} className="py-6 text-center text-muted-foreground text-sm">
                  {t("No collections yet")}
                </TableCell>
              </TableRow>
            ) : (
              items.map((c) => (
                <TableRow key={c.id}>
                  <TableCell className="font-medium text-sm">{c.name}</TableCell>
                  <TableCell>
                    <Badge variant="outline">{c.source}</Badge>
                  </TableCell>
                  <TableCell className="max-w-64 truncate font-mono text-xs">{c.query || "—"}</TableCell>
                  <TableCell className="text-xs tabular-nums">{c.member_count ?? 0}</TableCell>
                  <TableCell>
                    <Button size="icon" variant="ghost" onClick={() => remove(c.id)} aria-label={t("Delete")}>
                      <Trash2Icon className="size-3.5 text-destructive" />
                    </Button>
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}
