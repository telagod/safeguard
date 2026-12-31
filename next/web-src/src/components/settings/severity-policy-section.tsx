"use client";

import * as React from "react";

import { PlusIcon, RefreshCwIcon, SaveIcon, Trash2Icon, WandSparklesIcon } from "lucide-react";
import { toast } from "sonner";

import { SeverityBadge, severityLabel } from "@/components/findings-meta";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { FindingsPolicy, SeverityCategorySpec } from "@/lib/types";

const SEVERITY_KEYS = ["critical", "high", "medium", "low", "info"];

export function SeverityPolicySection() {
  const snap = useSnapshot("settings:findings-policy", (signal) => api.findingsPolicy(signal), 0);
  const [draft, setDraft] = React.useState<FindingsPolicy | null>(null);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (snap.value?.policy && !draft) {
      setDraft(structuredClone(snap.value.policy));
    }
  }, [snap.value, draft]);

  if (!draft) {
    if (snap.error) {
      return (
        <Alert variant="destructive">
          <AlertDescription>{snap.error.message}</AlertDescription>
        </Alert>
      );
    }
    return <Skeleton className="h-80 w-full rounded-xl" />;
  }

  async function save(showToast = true) {
    if (!draft) return;
    setSaving(true);
    try {
      const res = await api.saveFindingsPolicy(draft);
      setDraft(structuredClone(res.policy));
      void snap.refresh(true);
      if (showToast) toast.success(t("评级与分类标准已保存，立即应用于新发现与 Bot 提示词"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  async function applyPreset(key: string) {
    try {
      const res = await api.applyFindingsPreset(key, false);
      setDraft(structuredClone(res.policy));
      toast.success(`已载入 ${key === "src" ? "SRC 国内漏洞评级" : "CVSS 通用评级"}模板`);
      void snap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function reclassify() {
    await save(false);
    try {
      const res = await api.reclassifyFindings();
      toast.success(`已按新标准重新分类/评级 ${res.processed} 条自动记录（手动指定的评级保持不变）`);
      void snap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  function updateLevel(key: string, field: "label" | "criteria", value: string) {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            levels: prev.levels.map((l) => (l.key === key ? { ...l, [field]: value } : l)),
          }
        : prev,
    );
  }

  function updateCategory(idx: number, patch: Partial<SeverityCategorySpec>) {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            categories: prev.categories.map((c, i) => (i === idx ? { ...c, ...patch } : c)),
          }
        : prev,
    );
  }

  function addCategory() {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            categories: [
              ...prev.categories,
              {
                key: `custom_${prev.categories.length + 1}`,
                label: "自定义分类",
                group: "自定义",
                vuln_classes: [],
                default_severity: "medium",
                enabled: true,
              },
            ],
          }
        : prev,
    );
  }

  function removeCategory(idx: number) {
    setDraft((prev) => (prev ? { ...prev, categories: prev.categories.filter((_, i) => i !== idx) } : prev));
  }

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3.5">
        <div className="space-y-0.5">
          <p className="text-sm font-medium">手动指定分类和评级标准</p>
          <p className="text-muted-foreground text-xs">
            这里的定义会实时注入 Bot 与任务 Agent
            的系统提示词，并作为自动分类评级规则；手动在漏洞库改的评级不会被自动规则覆盖。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Select onValueChange={(v) => void applyPreset(v)}>
            <SelectTrigger className="h-8 w-44 text-xs">
              <WandSparklesIcon className="size-3.5" />
              <SelectValue placeholder="载入标准模板" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="cvss">CVSS 通用评级标准</SelectItem>
              <SelectItem value="src">国内 SRC 评级标准</SelectItem>
            </SelectContent>
          </Select>
          <Button type="button" variant="outline" size="sm" onClick={() => void reclassify()} disabled={saving}>
            <RefreshCwIcon />
            保存并重算自动评级
          </Button>
          <Button type="button" size="sm" onClick={() => void save()} disabled={saving}>
            <SaveIcon />
            {saving ? "保存中…" : "保存标准"}
          </Button>
        </div>
      </div>

      {/* Severity levels */}
      <Card className="shadow-none">
        <CardHeader>
          <CardTitle className="text-base">严重等级判定标准</CardTitle>
          <CardDescription>定义每个等级的判定口径，直接决定 Bot 如何定级。</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3">
          {SEVERITY_KEYS.map((key) => {
            const lv = draft.levels.find((l) => l.key === key) || {
              key,
              label: key,
              criteria: "",
              cvss_min: 0,
              cvss_max: 0,
            };
            return (
              <div
                key={key}
                className="grid min-w-0 gap-3 rounded-lg border p-3 sm:grid-cols-[minmax(120px,150px)_minmax(0,1fr)]"
              >
                <div className="min-w-0 space-y-1.5">
                  <SeverityBadge severity={key} policy={draft} />
                  <Input
                    value={lv.label}
                    onChange={(e) => updateLevel(key, "label", e.target.value)}
                    className="h-8 text-xs font-medium"
                    placeholder="显示名称"
                  />
                  <p className="text-muted-foreground font-mono text-[11px]">
                    CVSS {lv.cvss_min.toFixed(1)}–{lv.cvss_max.toFixed(1)}
                  </p>
                </div>
                <div className="grid min-w-0 content-center gap-1">
                  <Label className="text-muted-foreground text-xs">判定标准描述（会写进 Bot 提示词）</Label>
                  <Textarea
                    rows={2}
                    value={lv.criteria}
                    onChange={(e) => updateLevel(key, "criteria", e.target.value)}
                    className="text-xs leading-relaxed"
                  />
                </div>
              </div>
            );
          })}
        </CardContent>
      </Card>

      {/* Categories table */}
      <Card className="shadow-none">
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle className="text-base">漏洞分类体系与默认等级</CardTitle>
              <CardDescription>配置分类别名（匹配 CLAIM 中的 vuln_class）与该类别的默认严重等级。</CardDescription>
            </div>
            <Button type="button" variant="outline" size="sm" onClick={addCategory} className="shrink-0">
              <PlusIcon />
              新增分类
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-2.5">
          {draft.categories.map((c, idx) => (
            <div
              key={`${c.key}-${idx}`}
              className="grid min-w-0 gap-2.5 rounded-lg border p-3 lg:grid-cols-[minmax(96px,120px)_minmax(110px,130px)_minmax(0,1fr)_minmax(110px,130px)_auto_auto] lg:items-center lg:gap-2 lg:p-2.5"
            >
              <div className="grid min-w-0 gap-1 sm:grid-cols-2 sm:gap-2 lg:contents">
                <div className="grid min-w-0 gap-1 lg:contents">
                  <span className="text-muted-foreground text-[11px] lg:hidden">Key</span>
                  <Input
                    value={c.key}
                    onChange={(e) => updateCategory(idx, { key: e.target.value })}
                    className="h-8 font-mono text-xs"
                    placeholder="key"
                  />
                </div>
                <div className="grid min-w-0 gap-1 lg:contents">
                  <span className="text-muted-foreground text-[11px] lg:hidden">中文名称</span>
                  <Input
                    value={c.label}
                    onChange={(e) => updateCategory(idx, { label: e.target.value })}
                    className="h-8 text-xs font-medium"
                    placeholder="中文名称"
                  />
                </div>
              </div>
              <div className="grid min-w-0 gap-1 lg:contents">
                <span className="text-muted-foreground text-[11px] lg:hidden">vuln_class 别名（逗号分隔）</span>
                <Input
                  value={c.vuln_classes.join(", ")}
                  onChange={(e) =>
                    updateCategory(idx, {
                      vuln_classes: e.target.value
                        .split(",")
                        .map((s) => s.trim())
                        .filter(Boolean),
                    })
                  }
                  className="h-8 font-mono text-xs"
                  placeholder="匹配 vuln_class 别名，逗号分隔"
                />
              </div>
              <div className="flex min-w-0 items-center justify-between gap-2 lg:contents">
                <Select value={c.default_severity} onValueChange={(v) => updateCategory(idx, { default_severity: v })}>
                  <SelectTrigger className="h-8 min-w-0 flex-1 text-xs lg:flex-none">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {SEVERITY_KEYS.map((s) => (
                      <SelectItem key={s} value={s} className="text-xs">
                        {severityLabel(s, draft)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <div className="flex shrink-0 items-center gap-2 lg:contents">
                  <Switch
                    checked={c.enabled}
                    onCheckedChange={(v) => updateCategory(idx, { enabled: v })}
                    aria-label="启用分类"
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    onClick={() => removeCategory(idx)}
                    aria-label="删除分类"
                  >
                    <Trash2Icon className="text-muted-foreground size-3.5" />
                  </Button>
                </div>
              </div>
            </div>
          ))}
        </CardContent>
      </Card>
    </div>
  );
}
