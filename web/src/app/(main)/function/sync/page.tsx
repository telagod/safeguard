"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  CheckCircle2Icon,
  DownloadIcon,
  PlugZapIcon,
  RadarIcon,
  RefreshCwIcon,
  SearchIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CollectionsPanel, FofaPanel } from "@/components/fofa-collections-panel";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { ShodanSearchResult, ShodanStatus, ShodanSyncResult, SSProject, SSTask } from "@/lib/types";
import { mapOccurrences } from "@/lib/utils";

import { type Dimension, initialSyncWorkbenchState, syncWorkbenchReducer } from "./_state/sync-workbench.reducer";

type SSStatus = {
  exists: boolean;
  configured: boolean;
  enabled: boolean;
  reachable: boolean;
  url?: string;
  tools: string[];
};

const ASSET_TYPES: { key: string; label: string }[] = [
  { key: "subdomain", label: t("Subdomain") },
  { key: "service", label: t("Service") },
  { key: "app", label: t("App") },
];

export default function AssetSyncPage() {
  const [tab, setTab] = useQueryState("tab", "scopesentry", ["scopesentry", "shodan", "fofa", "collections"]);
  return (
    <div className="flex flex-1 flex-col gap-3">
      <div>
        <h1 className="font-semibold text-lg tracking-tight">{t("Asset sync")}</h1>
        <p className="text-muted-foreground text-xs">{t("Sync assets into the store from external data sources")}</p>
      </div>
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList variant="line" className="border-border/70 border-b pb-px">
          <TabsTrigger value="scopesentry" className="px-2.5 pb-1.5 text-[12.5px]">
            ScopeSentry
          </TabsTrigger>
          <TabsTrigger value="shodan" className="px-2.5 pb-1.5 text-[12.5px]">
            Shodan
          </TabsTrigger>
          <TabsTrigger value="fofa" className="px-2.5 pb-1.5 text-[12.5px]">
            FOFA
          </TabsTrigger>
          <TabsTrigger value="collections" className="px-2.5 pb-1.5 text-[12.5px]">
            {t("Asset collections")}
          </TabsTrigger>
        </TabsList>
        <TabsContent value="scopesentry" className="mt-3">
          <ScopeSentryPanel />
        </TabsContent>
        <TabsContent value="shodan" className="mt-3">
          <ShodanPanel />
        </TabsContent>
        <TabsContent value="fofa" className="mt-3">
          <FofaPanel />
        </TabsContent>
        <TabsContent value="collections" className="mt-3">
          <CollectionsPanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function ScopeSentryPanel() {
  const [status, setStatus] = React.useState<SSStatus | null>(null);
  const [loadingStatus, setLoadingStatus] = React.useState(true);

  const loadStatus = React.useCallback(() => {
    setLoadingStatus(true);
    api
      .ssStatus()
      .then(setStatus)
      .catch((e) => toast.error(t("Failed to read data source status: {error}", { error: e.message })))
      .finally(() => setLoadingStatus(false));
  }, []);

  React.useEffect(() => {
    loadStatus();
  }, [loadStatus]);

  const ready = !!status && status.exists && status.configured && status.enabled;

  return (
    <div className="space-y-4">
      <DataSourceCard status={status} loading={loadingStatus} onChanged={loadStatus} />
      {ready ? (
        <SyncWorkbench />
      ) : (
        <Card>
          <CardContent className="py-8 text-center text-muted-foreground text-sm">
            {t("Once the data source is ready, you can pick projects / tasks to sync.")}
          </CardContent>
        </Card>
      )}
    </div>
  );
}

// ── Data source status card ─────────────────────────────────────────────────────────────

function DataSourceCard({
  status,
  loading,
  onChanged,
}: {
  status: SSStatus | null;
  loading: boolean;
  onChanged: () => void;
}) {
  const [url, setUrl] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    if (status?.url) setUrl(status.url);
  }, [status?.url]);

  const create = async () => {
    setBusy(true);
    try {
      await api.ssDatasource({});
      toast.success(t("ScopeSentry data source created; fill in the URL and key"));
      onChanged();
    } catch (e) {
      toast.error(t("Create failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    if (!url.trim()) return toast.error(t("Please enter the MCP URL"));
    setBusy(true);
    try {
      const r = await api.ssDatasource({ url: url.trim(), api_key: apiKey.trim() });
      toast.success(r.enabled ? t("Data source saved and enabled") : t("Saved (enable conditions not yet met)"));
      setApiKey("");
      onChanged();
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between">
        <CardTitle className="flex items-center gap-2 text-base">
          <PlugZapIcon className="size-4" /> {t("Data source status")}
          <StatusBadge status={status} loading={loading} />
        </CardTitle>
        <Button variant="ghost" size="sm" onClick={onChanged} disabled={loading}>
          <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} /> {t("Refresh")}
        </Button>
      </CardHeader>
      <CardContent className="space-y-3">
        {!status?.exists ? (
          <div className="flex items-center justify-between gap-4">
            <p className="text-muted-foreground text-sm">
              {t("No ScopeSentry data source yet. Creating one adds a placeholder MCP (empty URL/key, disabled).")}
            </p>
            <Button onClick={create} disabled={busy}>
              {t("Create data source")}
            </Button>
          </div>
        ) : (
          <>
            {!status.configured && (
              <p className="text-amber-600 text-sm dark:text-amber-500">
                {t("The data source is created but not configured; fill in the MCP URL and API key, then enable it.")}
              </p>
            )}
            {status.configured && !status.enabled && (
              <p className="text-amber-600 text-sm dark:text-amber-500">
                {t("The data source is configured but not enabled; it will be enabled automatically on save.")}
              </p>
            )}
            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1.5">
                <Label>MCP URL</Label>
                <Input placeholder="http://<host>:8082/mcp" value={url} onChange={(e) => setUrl(e.target.value)} />
              </div>
              <div className="space-y-1.5">
                <Label>{t("API Key (X-API-Key; leave empty to keep the current value)")}</Label>
                <Input
                  type="password"
                  placeholder="ssk_..."
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                />
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Button onClick={save} disabled={busy}>
                {t("Save & enable")}
              </Button>
              {status.enabled && status.tools.length > 0 && (
                <span className="text-muted-foreground text-xs">
                  {t("{count} tools discovered", { count: status.tools.length })}
                </span>
              )}
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}

function StatusBadge({ status, loading }: { status: SSStatus | null; loading: boolean }) {
  if (loading || !status) return <Badge variant="secondary">{t("Checking…")}</Badge>;
  if (!status.exists) return <Badge variant="destructive">{t("Not created")}</Badge>;
  if (!status.configured) return <Badge variant="outline">{t("Not configured")}</Badge>;
  if (!status.enabled) return <Badge variant="outline">{t("Not enabled")}</Badge>;
  if (status.reachable)
    return (
      <Badge className="bg-emerald-600 hover:bg-emerald-600">
        <CheckCircle2Icon className="mr-1 size-3" /> {t("Connected")}
      </Badge>
    );
  return (
    <Badge variant="destructive">
      <AlertCircleIcon className="mr-1 size-3" /> {t("Unreachable")}
    </Badge>
  );
}

// ── Sync workbench (project / task dimension) ────────────────────────────────────────────────

function SyncWorkbench() {
  const [state, dispatch] = React.useReducer(syncWorkbenchReducer, initialSyncWorkbenchState);
  const { dimension, search } = state.browse;
  const { page, size } = state.pagination;
  const { projects, tasks, loading } = state.list;
  const { assetTypes, createCompany } = state.options;
  const syncing = state.requests.sync.pending;
  const result = state.syncResult;
  const selected = state.selection;

  const load = React.useCallback(() => {
    dispatch({ type: "listLoadStarted" });
    const fn =
      dimension === "project"
        ? api.ssProjects(page, size, search).then((r) => dispatch({ type: "projectsLoaded", projects: r.projects }))
        : api.ssTasks(page, size, search).then((r) => dispatch({ type: "tasksLoaded", tasks: r }));
    fn.catch((e) => toast.error(t("Failed to load the list: {error}", { error: e.message }))).finally(() =>
      dispatch({ type: "listLoadFinished" }),
    );
  }, [dimension, page, size, search]);

  React.useEffect(() => {
    load();
  }, [load]);

  const rows = dimension === "project" ? projects : tasks;
  const idOf = (row: SSProject | SSTask) => (dimension === "project" ? (row as SSProject).id : (row as SSTask).name);

  const chosenTypes = ASSET_TYPES.filter((t) => assetTypes[t.key]).map((t) => t.key);

  const runSync = async () => {
    if (selected.size === 0)
      return toast.error(dimension === "project" ? t("Select at least one project") : t("Select at least one task"));
    if (chosenTypes.length === 0) return toast.error(t("Select at least one asset type"));
    dispatch({ type: "syncStarted" });
    try {
      const r = await api.ssSync({
        dimension,
        targets: [...selected],
        asset_types: chosenTypes,
        create_company: dimension === "project" ? createCompany : false,
      });
      dispatch({ type: "syncSucceeded", result: r });
      const total = Object.values(r.synced ?? {}).reduce((a, b) => a + b, 0);
      toast.success(t("Sync finished; {count} assets ingested in total", { count: total }));
    } catch (e) {
      toast.error(t("Sync failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "sync" });
    }
  };

  const renderRows = () => {
    if (loading) {
      return (
        <TableRow>
          <TableCell colSpan={4} className="py-8 text-center text-muted-foreground text-sm">
            {t("Loading…")}
          </TableCell>
        </TableRow>
      );
    }
    if (rows.length === 0) {
      return (
        <TableRow>
          <TableCell colSpan={4} className="py-8 text-center text-muted-foreground text-sm">
            {t("No data")}
          </TableCell>
        </TableRow>
      );
    }
    if (dimension === "project") {
      return projects.map((p) => (
        <TableRow
          key={p.id}
          className="cursor-pointer"
          onClick={() => dispatch({ type: "selection/toggled", id: p.id })}
        >
          <TableCell onClick={(e) => e.stopPropagation()}>
            <Checkbox
              checked={selected.has(p.id)}
              onCheckedChange={() => dispatch({ type: "selection/toggled", id: p.id })}
            />
          </TableCell>
          <TableCell className="font-medium">{p.name}</TableCell>
          <TableCell>{p.tag ? <Badge variant="secondary">{p.tag}</Badge> : "—"}</TableCell>
          <TableCell className="text-right">{p.AssetCount ?? 0}</TableCell>
        </TableRow>
      ));
    }
    return tasks.map((t) => (
      <TableRow
        key={t.id}
        className="cursor-pointer"
        onClick={() => dispatch({ type: "selection/toggled", id: t.name })}
      >
        <TableCell onClick={(e) => e.stopPropagation()}>
          <Checkbox
            checked={selected.has(t.name)}
            onCheckedChange={() => dispatch({ type: "selection/toggled", id: t.name })}
          />
        </TableCell>
        <TableCell className="font-medium">{t.name}</TableCell>
        <TableCell>
          <Badge variant={t.progress === 100 ? "secondary" : "outline"}>
            {t.progress != null ? `${t.progress}%` : "—"}
          </Badge>
        </TableCell>
        <TableCell className="text-muted-foreground text-xs">{t.endTime || t.creatTime || "—"}</TableCell>
      </TableRow>
    ));
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">{t("Pick data to sync")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {/* Dimension switch */}
        <Tabs
          value={dimension}
          onValueChange={(v) => {
            dispatch({ type: "dimensionChanged", dimension: v as Dimension });
          }}
        >
          <TabsList>
            <TabsTrigger value="project">{t("By project")}</TabsTrigger>
            <TabsTrigger value="task">{t("By task")}</TabsTrigger>
          </TabsList>
        </Tabs>

        {/* Asset types + options */}
        <div className="flex flex-wrap items-center gap-4">
          <span className="font-medium text-sm">{t("Assets to sync:")}</span>
          {ASSET_TYPES.map((t) => (
            <label key={t.key} htmlFor={`at-${t.key}`} className="flex items-center gap-1.5 text-sm">
              <Checkbox
                id={`at-${t.key}`}
                checked={!!assetTypes[t.key]}
                onCheckedChange={(c) => dispatch({ type: "assetTypeToggled", key: t.key, checked: !!c })}
              />
              {t.label}
            </label>
          ))}
          {dimension === "project" && (
            <label htmlFor="create-company" className="flex items-center gap-1.5 text-sm">
              <Checkbox
                id="create-company"
                checked={createCompany}
                onCheckedChange={(c) => dispatch({ type: "createCompanyChanged", checked: !!c })}
              />
              {t("Create a company per project and write its asset scope")}
            </label>
          )}
        </div>

        {/* Search + actions */}
        <div className="flex items-center gap-2">
          <div className="relative max-w-xs flex-1">
            <SearchIcon className="absolute top-1/2 left-2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="pl-8"
              placeholder={dimension === "project" ? t("Search project names") : t("Search task names")}
              value={search}
              onChange={(e) => dispatch({ type: "searchChanged", search: e.target.value })}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  dispatch({ type: "searchSubmitted" });
                  load();
                }
              }}
            />
          </div>
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
          </Button>
          <div className="flex-1" />
          <span className="text-muted-foreground text-xs">{t("{count} selected", { count: selected.size })}</span>
          <Button onClick={runSync} disabled={syncing || selected.size === 0}>
            <DownloadIcon className={syncing ? "size-4 animate-pulse" : "size-4"} /> {t("Sync selected")}
          </Button>
        </div>

        {/* List */}
        <div className="rounded-md border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox
                    checked={rows.length > 0 && selected.size === rows.length}
                    onCheckedChange={() => dispatch({ type: "allRowsToggled", ids: rows.map(idOf) })}
                  />
                </TableHead>
                <TableHead>{dimension === "project" ? t("Project name") : t("Task name")}</TableHead>
                {dimension === "project" ? (
                  <>
                    <TableHead>{t("Tag")}</TableHead>
                    <TableHead className="text-right">{t("Assets")}</TableHead>
                  </>
                ) : (
                  <>
                    <TableHead>{t("Status")}</TableHead>
                    <TableHead>{t("Time")}</TableHead>
                  </>
                )}
              </TableRow>
            </TableHeader>
            <TableBody>{renderRows()}</TableBody>
          </Table>
        </div>

        {/* Pagination */}
        <div className="flex items-center justify-end gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={page <= 1 || loading}
            onClick={() => dispatch({ type: "pageStepped", delta: -1 })}
          >
            {t("Previous")}
          </Button>
          <span className="text-muted-foreground text-xs">{t("Page {page}", { page })}</span>
          <Button
            variant="outline"
            size="sm"
            disabled={rows.length < size || loading}
            onClick={() => dispatch({ type: "pageStepped", delta: 1 })}
          >
            {t("Next")}
          </Button>
        </div>

        {/* Result */}
        {result && <SyncResult result={result} />}
      </CardContent>
    </Card>
  );
}

function SyncResult({ result }: { result: Awaited<ReturnType<typeof api.ssSync>> }) {
  const synced = result.synced ?? {};
  const labels: Record<string, string> = { subdomain: t("Subdomain"), service: t("Service"), app: t("App"), ip: "IP" };
  return (
    <div className="space-y-2 rounded-md border bg-muted/40 p-3 text-sm">
      <div className="flex flex-wrap gap-3">
        {Object.entries(synced).map(([k, v]) => (
          <Badge key={k} variant="secondary">
            {labels[k] ?? k}: {v}
          </Badge>
        ))}
      </div>
      {result.companies && result.companies.length > 0 && (
        <p className="text-muted-foreground">
          {t("Companies created/updated: {names}", { names: result.companies.join(", ") })}
        </p>
      )}
      {result.warnings && result.warnings.length > 0 && (
        <ul className="list-inside list-disc text-amber-600 dark:text-amber-500">
          {result.warnings.map((wm) => (
            <li key={wm}>{wm}</li>
          ))}
        </ul>
      )}
      {result.errors && result.errors.length > 0 && (
        <ul className="list-inside list-disc text-destructive">
          {result.errors.slice(0, 20).map((em) => (
            <li key={em}>{em}</li>
          ))}
          {result.errors.length > 20 && <li>{t("… {count} errors in total", { count: result.errors.length })}</li>}
        </ul>
      )}
    </div>
  );
}

// ── Shodan Panel ────────────────────────────────────────────────────────────────────────

function ShodanPanel() {
  const [status, setStatus] = React.useState<ShodanStatus | null>(null);
  const [loadingStatus, setLoadingStatus] = React.useState(true);

  const loadStatus = React.useCallback(() => {
    setLoadingStatus(true);
    api
      .shodanStatus()
      .then(setStatus)
      .catch((e) => toast.error(t("Failed to read Shodan status: {error}", { error: (e as Error).message })))
      .finally(() => setLoadingStatus(false));
  }, []);

  React.useEffect(() => {
    loadStatus();
  }, [loadStatus]);

  return (
    <div className="space-y-4">
      <ShodanSourceCard status={status} loading={loadingStatus} onChanged={loadStatus} onSaved={setStatus} />
      {status?.configured ? (
        <ShodanWorkbench />
      ) : (
        <Card>
          <CardContent className="py-8 text-center text-muted-foreground text-sm">
            {t("Configure a Shodan API key above to search hosts and import assets into SAFEGUARD.")}
          </CardContent>
        </Card>
      )}
    </div>
  );
}

function ShodanStatusBadge({ status, loading }: { status: ShodanStatus | null; loading: boolean }) {
  if (loading || !status) return <Badge variant="secondary">{t("Checking…")}</Badge>;
  if (!status.configured) return <Badge variant="outline">{t("Not configured")}</Badge>;
  if (status.reachable)
    return (
      <Badge className="bg-emerald-600 hover:bg-emerald-600">
        <CheckCircle2Icon className="mr-1 size-3" /> {t("Connected")}
      </Badge>
    );
  return (
    <Badge variant="destructive">
      <AlertCircleIcon className="mr-1 size-3" /> {t("Unreachable")}
    </Badge>
  );
}

function ShodanSourceCard({
  status,
  loading,
  onChanged,
  onSaved,
}: {
  status: ShodanStatus | null;
  loading: boolean;
  onChanged: () => void;
  onSaved: (next: ShodanStatus) => void;
}) {
  const [apiKey, setApiKey] = React.useState("");
  const [proxy, setProxy] = React.useState("");
  const [enabled, setEnabled] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    if (!status) return;
    setEnabled(status.enabled);
    setProxy(status.proxy ?? "");
  }, [status]);

  const save = async (nextEnabled?: boolean) => {
    setBusy(true);
    try {
      const payload: { enabled?: boolean; api_key?: string; proxy?: string } = {
        enabled: nextEnabled ?? enabled,
        proxy: proxy.trim(),
      };
      if (apiKey.trim() !== "") {
        payload.api_key = apiKey.trim();
      }
      const next = await api.shodanConfig(payload);
      onSaved(next);
      setApiKey("");
      toast.success(t("Saved Shodan config"));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          <RadarIcon className="size-4" />
          {t("Shodan configuration")}
          <ShodanStatusBadge status={status} loading={loading} />
          {status?.reachable && status.plan && (
            <Badge variant="secondary" className="font-mono text-xs">
              {status.plan} · {t("{count} query credits", { count: status.query_credits ?? 0 })}
            </Badge>
          )}
        </CardTitle>
        <Button variant="ghost" size="sm" onClick={onChanged} disabled={loading}>
          <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} /> {t("Refresh")}
        </Button>
      </CardHeader>
      <CardContent className="space-y-3">
        {status?.configured && status.error && <p className="break-words text-destructive text-xs">{status.error}</p>}
        <div className="flex items-center justify-between gap-4 rounded-md border px-3 py-2">
          <Label htmlFor="sync-shodan-enabled" className="font-normal text-muted-foreground text-sm">
            {enabled
              ? t("Agent tool shodan_query · On")
              : t("Agent tool shodan_query · Off (manual sync still available)")}
          </Label>
          <Switch
            id="sync-shodan-enabled"
            checked={enabled}
            disabled={busy || loading}
            onCheckedChange={(v) => {
              setEnabled(v);
              void save(v);
            }}
          />
        </div>
        <div className="grid gap-3 md:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="sync-shodan-key">
              Shodan API Key
              {status?.configured && <span className="ml-2 text-emerald-500 text-xs">{t("Configured")}</span>}
            </Label>
            <Input
              id="sync-shodan-key"
              type="password"
              autoComplete="off"
              placeholder={status?.configured ? t("Configured (leave empty to keep)") : t("Enter Shodan API Key")}
              value={apiKey}
              disabled={busy}
              onChange={(e) => setApiKey(e.target.value)}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="sync-shodan-proxy">{t("Shodan proxy (optional)")}</Label>
            <Input
              id="sync-shodan-proxy"
              autoComplete="off"
              placeholder={t("http://host:port or socks5://host:port (empty = inherit global proxy / direct)")}
              value={proxy}
              disabled={busy}
              onChange={(e) => setProxy(e.target.value)}
            />
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button onClick={() => void save()} disabled={busy || loading}>
            {t("Save Shodan settings")}
          </Button>
          <span className="text-muted-foreground text-xs">{t("Shared with System Settings → Search & Shodan.")}</span>
        </div>
      </CardContent>
    </Card>
  );
}

const SHODAN_QUERY_PRESETS = ['hostname:"example.com"', 'ssl:"example.com"', 'org:"Example"', "port:8787"];

function ShodanWorkbench() {
  const [query, setQuery] = React.useState("");
  const [page, setPage] = React.useState(1);
  const [maxResults, setMaxResults] = React.useState("100");
  const [createCompany, setCreateCompany] = React.useState(true);
  const [companyName, setCompanyName] = React.useState("");
  const [searching, setSearching] = React.useState(false);
  const [syncing, setSyncing] = React.useState(false);
  const [preview, setPreview] = React.useState<ShodanSearchResult | null>(null);
  const [syncResult, setSyncResult] = React.useState<ShodanSyncResult | null>(null);

  const runSearch = async (targetPage = 1) => {
    const q = query.trim();
    if (!q) return toast.error(t("Enter a Shodan search query"));
    setSearching(true);
    try {
      const r = await api.shodanSearch({ query: q, page: targetPage });
      setPage(r.page || targetPage);
      setPreview(r);
    } catch (e) {
      toast.error(t("Shodan search failed: {error}", { error: (e as Error).message }));
    } finally {
      setSearching(false);
    }
  };

  const runSync = async () => {
    const q = query.trim();
    if (!q) return toast.error(t("Enter a Shodan search query"));
    const parsedMax = Number(maxResults);
    const limit = Number.isFinite(parsedMax) && parsedMax > 0 ? Math.min(1000, Math.floor(parsedMax)) : 100;
    setSyncing(true);
    setSyncResult(null);
    try {
      const r = await api.shodanSync({
        query: q,
        max_results: limit,
        create_company: createCompany,
        company_name: companyName.trim() || undefined,
      });
      setSyncResult(r);
      const total = Object.values(r.synced ?? {}).reduce((a, b) => a + b, 0);
      toast.success(t("Shodan sync finished; {count} assets ingested in total", { count: total }));
    } catch (e) {
      toast.error(t("Shodan sync failed: {error}", { error: (e as Error).message }));
    } finally {
      setSyncing(false);
    }
  };

  const matches = preview?.matches ?? [];

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">{t("Shodan search & import")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-56 flex-1">
              <SearchIcon className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                className="pl-8 font-mono text-sm"
                placeholder={t('Shodan query, e.g. ssl:"example.com" port:443')}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void runSearch(1);
                }}
              />
            </div>
            <Button variant="outline" onClick={() => void runSearch(1)} disabled={searching || syncing}>
              <SearchIcon className="size-4" />
              {searching ? t("Searching…") : t("Preview")}
            </Button>
            <Button onClick={() => void runSync()} disabled={syncing || searching}>
              <DownloadIcon className={syncing ? "size-4 animate-pulse" : "size-4"} />
              {syncing ? t("Importing…") : t("Import assets")}
            </Button>
          </div>
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            <span className="text-muted-foreground">{t("Presets:")}</span>
            {SHODAN_QUERY_PRESETS.map((preset) => (
              <Button
                key={preset}
                type="button"
                variant="ghost"
                size="sm"
                className="h-6 px-2 font-mono text-xs"
                onClick={() => setQuery(preset)}
              >
                {preset}
              </Button>
            ))}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-4">
          <div className="flex items-center gap-2">
            <Label htmlFor="shodan-max-results" className="font-normal text-sm">
              {t("Max import")}
            </Label>
            <Input
              id="shodan-max-results"
              type="number"
              min={1}
              max={1000}
              className="w-24 font-mono text-sm"
              value={maxResults}
              onChange={(e) => setMaxResults(e.target.value)}
            />
          </div>
          <label htmlFor="shodan-create-company" className="flex items-center gap-1.5 text-sm">
            <Checkbox
              id="shodan-create-company"
              checked={createCompany}
              onCheckedChange={(c) => setCreateCompany(!!c)}
            />
            {t("Create/bind company and attribute imported assets")}
          </label>
          {createCompany && (
            <Input
              className="max-w-xs"
              placeholder={t("Company name (optional, defaults to query)")}
              value={companyName}
              onChange={(e) => setCompanyName(e.target.value)}
            />
          )}
        </div>

        {preview && (
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground text-xs">
              <span>
                {t("{count} total Shodan hits (showing {shown})", { count: preview.total, shown: matches.length })}
              </span>
              <div className="flex items-center gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={page <= 1 || searching}
                  onClick={() => void runSearch(page - 1)}
                >
                  {t("Previous")}
                </Button>
                <span>{t("Page {page}", { page })}</span>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={matches.length < 100 || searching}
                  onClick={() => void runSearch(page + 1)}
                >
                  {t("Next")}
                </Button>
              </div>
            </div>

            <div className="overflow-x-auto rounded-md border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>IP : Port</TableHead>
                    <TableHead>{t("Hostnames")}</TableHead>
                    <TableHead>{t("Product")}</TableHead>
                    <TableHead>{t("Title")}</TableHead>
                    <TableHead>{t("Org")}</TableHead>
                    <TableHead>CVEs</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {matches.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={6} className="py-8 text-center text-muted-foreground text-sm">
                        {t("No data")}
                      </TableCell>
                    </TableRow>
                  ) : (
                    mapOccurrences(
                      matches,
                      (match) => JSON.stringify([match.ip, match.port]),
                      (m, key) => (
                        <TableRow key={key}>
                          <TableCell className="whitespace-nowrap font-mono text-xs">
                            {m.ip}:{m.port}
                          </TableCell>
                          <TableCell className="max-w-52 truncate text-xs" title={m.hostnames.join(", ")}>
                            {m.hostnames.length > 0 ? m.hostnames.join(", ") : m.domains.join(", ") || "—"}
                          </TableCell>
                          <TableCell className="max-w-40 truncate text-xs">
                            {[m.product, m.version].filter(Boolean).join(" ") || m.module || "—"}
                          </TableCell>
                          <TableCell className="max-w-48 truncate text-xs" title={m.title}>
                            {m.title || "—"}
                          </TableCell>
                          <TableCell className="max-w-40 truncate text-xs" title={m.org}>
                            {m.org || m.asn || "—"}
                          </TableCell>
                          <TableCell className="text-xs">
                            {m.vulns.length > 0 ? (
                              <Badge variant="destructive" className="text-[10px]">
                                {m.vulns.length} CVE
                              </Badge>
                            ) : (
                              "—"
                            )}
                          </TableCell>
                        </TableRow>
                      ),
                    )
                  )}
                </TableBody>
              </Table>
            </div>
          </div>
        )}

        {syncResult && (
          <div className="space-y-2 rounded-md border bg-muted/40 p-3 text-sm">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="secondary">{t("Imported {count}", { count: syncResult.imported })}</Badge>
              {Object.entries(syncResult.synced ?? {}).map(([k, v]) => (
                <Badge key={k} variant="outline">
                  {k}: {v}
                </Badge>
              ))}
              {syncResult.truncated && <Badge variant="outline">{t("Capped at limit")}</Badge>}
            </div>
            {syncResult.company && (
              <p className="text-muted-foreground">
                {t("Company created/updated: {names}", { names: syncResult.company })}
              </p>
            )}
            {syncResult.warnings && syncResult.warnings.length > 0 && (
              <ul className="list-inside list-disc text-amber-600 dark:text-amber-500">
                {syncResult.warnings.map((wm) => (
                  <li key={wm}>{wm}</li>
                ))}
              </ul>
            )}
            {syncResult.errors && syncResult.errors.length > 0 && (
              <ul className="list-inside list-disc text-destructive">
                {syncResult.errors.slice(0, 20).map((em) => (
                  <li key={em}>{em}</li>
                ))}
                {syncResult.errors.length > 20 && (
                  <li>{t("… {count} errors in total", { count: syncResult.errors.length })}</li>
                )}
              </ul>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
