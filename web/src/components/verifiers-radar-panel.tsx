"use client";

import * as React from "react";

import { PlayIcon, PlusIcon, RefreshCwIcon, SparklesIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { EvolutionRadar, VerifierRow } from "@/lib/types";

const SAMPLE_YAML = `id: custom_env_exposure
name: Dotenv Exposure Check
domain: web-api
description: Checks for leaked .env configuration
match:
  keywords: [".env"]
  requires_base_url: true
steps:
  - id: probe
    method: GET
    url: "{{base_url}}/.env"
    timeout_secs: 6
classify:
  - when: "steps.probe.status == 200 && contains(steps.probe.body, 'DB_PASSWORD=')"
    liveness: live
    value_tier: P0
    provider: dotenv
    summary: "Public .env file leaks credentials"
`;

export function VerifiersRadarPanel() {
  const [verifiers, setVerifiers] = React.useState<VerifierRow[]>([]);
  const [radar, setRadar] = React.useState<EvolutionRadar | null>(null);
  const [yamlBody, setYamlBody] = React.useState(SAMPLE_YAML);
  const [testURL, setTestURL] = React.useState("");
  const [testSecret, setTestSecret] = React.useState("");
  const [testKey, setTestKey] = React.useState("draft");
  const [testResult, setTestResult] = React.useState<string>("");
  const [gapTitle, setGapTitle] = React.useState("");
  const [gapDetail, setGapDetail] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(() => {
    api
      .verifiers()
      .then(setVerifiers)
      .catch(() => setVerifiers([]));
    api
      .evolutionRadar()
      .then(setRadar)
      .catch(() => setRadar(null));
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  async function toggleVerifier(v: VerifierRow) {
    try {
      await api.updateVerifier(v.key, { enabled: !v.enabled, timeout_ms: v.timeout_ms });
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function saveYAMLVerifier() {
    setBusy(true);
    try {
      const saved = await api.saveVerifier({ yaml_body: yamlBody, enabled: true });
      setTestKey(saved.key);
      toast.success(t("YAML verifier saved"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function dryRunVerifier() {
    setBusy(true);
    try {
      const res = await api.testVerifier(testKey || "draft", {
        target_url: testURL.trim(),
        secret: testSecret.trim(),
        yaml_body: testKey === "draft" ? yamlBody : "",
      });
      setTestResult(JSON.stringify(res, null, 2));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function deleteVerifier(key: string) {
    try {
      await api.deleteVerifier(key);
      toast.success(t("Verifier deleted"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function addGap() {
    if (!gapTitle.trim()) return;
    try {
      await api.createCapabilityGap({ category: "verifier", title: gapTitle.trim(), detail: gapDetail.trim() });
      setGapTitle("");
      setGapDetail("");
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function updateGap(id: number, status: "open" | "planned" | "resolved" | "ignored") {
    try {
      await api.updateCapabilityGapStatus(id, status);
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle className="text-base">{t("V2 Verification Verifiers")}</CardTitle>
              <CardDescription>
                {t("Built-in secret/protocol verifiers and encrypted custom YAML packs.")}
              </CardDescription>
            </div>
            <Button size="sm" variant="outline" onClick={load}>
              <RefreshCwIcon className="size-3.5" /> {t("Refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="max-h-64 overflow-auto rounded-md border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("Key")}</TableHead>
                  <TableHead>{t("Category")}</TableHead>
                  <TableHead>{t("Kind")}</TableHead>
                  <TableHead>{t("Enabled")}</TableHead>
                  <TableHead className="w-16" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {verifiers.map((v) => (
                  <TableRow key={v.key}>
                    <TableCell className="font-mono text-xs">{v.key}</TableCell>
                    <TableCell className="text-xs">{v.category}</TableCell>
                    <TableCell>
                      <Badge variant={v.builtin ? "secondary" : "outline"}>{v.builtin ? "builtin" : "custom"}</Badge>
                    </TableCell>
                    <TableCell>
                      <Switch checked={v.enabled} onCheckedChange={() => toggleVerifier(v)} />
                    </TableCell>
                    <TableCell>
                      {!v.builtin && (
                        <Button size="icon" variant="ghost" onClick={() => deleteVerifier(v.key)}>
                          <Trash2Icon className="size-3.5 text-destructive" />
                        </Button>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>

          <div className="grid gap-3 rounded-md border p-3">
            <Label className="text-xs font-medium">{t("Custom YAML Verifier & Dry-Run Tester")}</Label>
            <Textarea
              value={yamlBody}
              onChange={(e) => setYamlBody(e.target.value)}
              rows={8}
              className="font-mono text-xs"
            />
            <div className="grid gap-2 md:grid-cols-3">
              <Input
                value={testURL}
                onChange={(e) => setTestURL(e.target.value)}
                placeholder="https://target.example.com"
                className="text-xs"
              />
              <Input
                value={testSecret}
                onChange={(e) => setTestSecret(e.target.value)}
                placeholder={t("Optional candidate secret")}
                className="text-xs"
              />
              <Input
                value={testKey}
                onChange={(e) => setTestKey(e.target.value)}
                placeholder={t("Verifier key (or draft)")}
                className="font-mono text-xs"
              />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" onClick={saveYAMLVerifier} disabled={busy}>
                <PlusIcon className="size-3.5" /> {t("Save YAML verifier")}
              </Button>
              <Button size="sm" variant="outline" onClick={dryRunVerifier} disabled={busy}>
                <PlayIcon className="size-3.5" /> {t("Dry-run test")}
              </Button>
            </div>
            {testResult && (
              <pre className="max-h-48 overflow-auto rounded bg-muted p-2 font-mono text-xs">{testResult}</pre>
            )}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <SparklesIcon className="size-4" />
            {t("Evolution Radar (Capability Gaps)")}
          </CardTitle>
          <CardDescription>
            {t("Missing tools, skills, and repeated verification rejections surfaced automatically from runs.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="flex flex-wrap gap-2">
            <Input
              value={gapTitle}
              onChange={(e) => setGapTitle(e.target.value)}
              placeholder={t("Capability gap title (e.g. MQTT anonymous probe)")}
              className="max-w-xs text-xs"
            />
            <Input
              value={gapDetail}
              onChange={(e) => setGapDetail(e.target.value)}
              placeholder={t("Context or suggested verifier/tool")}
              className="max-w-md text-xs"
            />
            <Button size="sm" onClick={addGap} disabled={!gapTitle.trim()}>
              {t("Log gap")}
            </Button>
          </div>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("Title")}</TableHead>
                <TableHead>{t("Category")}</TableHead>
                <TableHead>{t("Hits")}</TableHead>
                <TableHead>{t("Status")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(radar?.capability_gaps ?? []).length === 0 ? (
                <TableRow>
                  <TableCell colSpan={4} className="py-6 text-center text-muted-foreground text-sm">
                    {t("No capability gaps recorded yet")}
                  </TableCell>
                </TableRow>
              ) : (
                (radar?.capability_gaps ?? []).map((g) => (
                  <TableRow key={g.id}>
                    <TableCell className="text-xs">
                      <div className="font-medium">{g.title}</div>
                      {g.detail && <div className="text-muted-foreground">{g.detail}</div>}
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline">{g.category}</Badge>
                    </TableCell>
                    <TableCell className="text-xs tabular-nums">{g.occurrences}</TableCell>
                    <TableCell>
                      <Select value={g.status} onValueChange={(v) => updateGap(g.id, v as typeof g.status)}>
                        <SelectTrigger className="h-7 w-28 text-xs">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="open">{t("Open")}</SelectItem>
                          <SelectItem value="planned">{t("Planned")}</SelectItem>
                          <SelectItem value="resolved">{t("Resolved")}</SelectItem>
                          <SelectItem value="ignored">{t("Ignored")}</SelectItem>
                        </SelectContent>
                      </Select>
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </div>
  );
}
