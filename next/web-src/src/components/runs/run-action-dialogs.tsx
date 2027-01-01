"use client";

import * as React from "react";

import { Loader2Icon, PlusIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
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
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { parseListInput } from "@/lib/time";
import type { EgressRule, EgressRuleKind, LLMProfile, Run } from "@/lib/types";

export const CANONICAL_EGRESS_RULE_KINDS: { value: EgressRuleKind; label: () => string }[] = [
  { value: "domain_suffix", label: () => t("Domain suffix (domain_suffix)") },
  { value: "exact_domain", label: () => t("Exact domain (exact_domain)") },
  { value: "fuzzy_domain", label: () => t("Fuzzy domain (fuzzy_domain)") },
  { value: "cidr", label: () => t("CIDR (cidr)") },
  { value: "exact_ip", label: () => t("Exact IP (exact_ip)") },
  { value: "fuzzy_ip", label: () => t("Fuzzy IP (fuzzy_ip)") },
];

export function normalizeEgressRuleKind(kind?: string): EgressRuleKind {
  switch (kind) {
    case "domain":
    case "domain_suffix":
      return "domain_suffix";
    case "ip":
    case "exact_ip":
      return "exact_ip";
    case "exact_domain":
    case "fuzzy_domain":
    case "cidr":
    case "fuzzy_ip":
      return kind;
    default:
      return "domain_suffix";
  }
}

export function ExtendRunDialog({
  run,
  open,
  onOpenChange,
  onUpdated,
}: {
  run: Run | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUpdated?: (run: Run) => void;
}) {
  const [seconds, setSeconds] = React.useState("1800");
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (open) setSeconds("1800");
  }, [open]);

  const unlimited = Boolean(run && run.max_duration_sec <= 0);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!run || unlimited) return;
    const sec = Math.trunc(Number(seconds));
    if (!Number.isFinite(sec) || sec <= 0) {
      toast.error(t("Enter a positive number of seconds"));
      return;
    }
    setSaving(true);
    try {
      const updated = await api.extendRun(run.id, sec);
      toast.success(t("Extended duration by {seconds}s", { seconds: sec }));
      onUpdated?.(updated);
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>{t("Extend run duration")}</DialogTitle>
          <DialogDescription>
            {run ? t("Add extra seconds to the duration budget for {target}.", { target: run.target }) : ""}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          {unlimited ? (
            <p className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2.5 text-xs text-amber-800 dark:text-amber-300">
              {t("This run has no duration cap (unlimited); extending is not needed.")}
            </p>
          ) : (
            <form id="extend-run-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-3">
              <div className="grid gap-1.5">
                <Label htmlFor="extend-seconds">{t("Additional seconds")}</Label>
                <Input
                  id="extend-seconds"
                  type="number"
                  min={60}
                  step={60}
                  value={seconds}
                  disabled={saving}
                  onChange={(e) => setSeconds(e.target.value)}
                />
              </div>
              <div className="flex flex-wrap gap-1.5">
                {[
                  { label: "+15m", value: 900 },
                  { label: "+30m", value: 1800 },
                  { label: "+1h", value: 3600 },
                ].map((preset) => (
                  <Button
                    key={preset.value}
                    type="button"
                    size="xs"
                    variant="outline"
                    disabled={saving}
                    onClick={() => setSeconds(String(preset.value))}
                  >
                    {preset.label}
                  </Button>
                ))}
              </div>
            </form>
          )}
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="extend-run-form" disabled={saving || unlimited}>
            {saving && <Loader2Icon className="animate-spin" />}
            {t("Extend")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function AddScopeDialog({
  run,
  open,
  onOpenChange,
  onUpdated,
}: {
  run: Run | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUpdated?: (run: Run) => void;
}) {
  const [domainsText, setDomainsText] = React.useState("");
  const [cidrsText, setCidrsText] = React.useState("");
  const [allowPublic, setAllowPublic] = React.useState(false);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (!open || !run) return;
    setDomainsText("");
    setCidrsText("");
    setAllowPublic(run.allow_public_egress);
  }, [open, run]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!run) return;
    const domains = parseListInput(domainsText);
    const cidrs = parseListInput(cidrsText);
    if (domains.length === 0 && cidrs.length === 0 && allowPublic === run.allow_public_egress) {
      toast.error(t("Enter domains, CIDRs, or toggle public egress"));
      return;
    }
    setSaving(true);
    try {
      const updated = await api.addScope(run.id, {
        ...(domains.length > 0 ? { domains } : {}),
        ...(cidrs.length > 0 ? { cidrs } : {}),
        allow_public_egress: allowPublic,
      });
      toast.success(t("Scope updated (policy rev {rev})", { rev: updated.policy_revision }));
      onUpdated?.(updated);
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>{t("Add scope")}</DialogTitle>
          <DialogDescription>
            {run ? t("Append allowed domains or CIDRs for {target}.", { target: run.target }) : ""}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <form id="add-scope-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-3">
            <div className="grid gap-1.5">
              <Label htmlFor="scope-domains-input">{t("Domains to append")}</Label>
              <Textarea
                id="scope-domains-input"
                rows={2}
                value={domainsText}
                disabled={saving}
                placeholder="sub.example.com, api.example.com"
                onChange={(e) => setDomainsText(e.target.value)}
                className="font-mono text-xs"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="scope-cidrs-input">{t("CIDRs to append")}</Label>
              <Textarea
                id="scope-cidrs-input"
                rows={2}
                value={cidrsText}
                disabled={saving}
                placeholder="203.0.113.0/24"
                onChange={(e) => setCidrsText(e.target.value)}
                className="font-mono text-xs"
              />
            </div>
            <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
              <Label htmlFor="scope-allow-public" className="cursor-pointer text-xs">
                {t("Allow public egress")}
              </Label>
              <Switch
                id="scope-allow-public"
                checked={allowPublic}
                disabled={saving}
                onCheckedChange={setAllowPublic}
              />
            </div>
          </form>
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="add-scope-form" disabled={saving}>
            {saving && <Loader2Icon className="animate-spin" />}
            {t("Save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

interface KeyedRule {
  key: string;
  rule: EgressRule;
}

export function DenyRulesDialog({
  run,
  userDenyRules,
  open,
  onOpenChange,
  onUpdated,
}: {
  run: Run | null;
  userDenyRules?: EgressRule[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUpdated?: (run: Run) => void;
}) {
  const nextKey = React.useRef(1);
  const [rows, setRows] = React.useState<KeyedRule[]>([]);
  const [saving, setSaving] = React.useState(false);
  // Seed rows only when the dialog opens (or switches to another run) so background
  // polling refreshes of userDenyRules never wipe unsaved edits while it stays open.
  const seededRef = React.useRef<{ open: boolean; runId: string | null }>({ open: false, runId: null });

  React.useEffect(() => {
    if (!open || !run) {
      seededRef.current = { open: false, runId: null };
      return;
    }
    const prev = seededRef.current;
    if (prev.open && prev.runId === run.id) return;
    seededRef.current = { open: true, runId: run.id };
    const sourceRules = userDenyRules ?? run.deny_rules ?? [];
    setRows(
      sourceRules.map((rule) => ({
        key: `rule-${nextKey.current++}`,
        rule: { kind: normalizeEgressRuleKind(rule.kind), pattern: rule.pattern },
      })),
    );
  }, [open, run, userDenyRules]);

  function addRow() {
    setRows((prev) => [...prev, { key: `rule-${nextKey.current++}`, rule: { kind: "domain_suffix", pattern: "" } }]);
  }

  function updateRow(idx: number, patch: Partial<EgressRule>) {
    setRows((prev) => prev.map((r, i) => (i === idx ? { ...r, rule: { ...r.rule, ...patch } } : r)));
  }

  function removeRow(idx: number) {
    setRows((prev) => prev.filter((_, i) => i !== idx));
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!run) return;
    const cleaned = rows
      .map((r) => ({ kind: r.rule.kind, pattern: r.rule.pattern.trim() }))
      .filter((r) => r.pattern.length > 0);
    setSaving(true);
    try {
      const updated = await api.setDenyRules(run.id, cleaned);
      toast.success(t("Deny rules saved (policy rev {rev})", { rev: updated.policy_revision }));
      onUpdated?.(updated);
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg">
        <DialogHeader>
          <DialogTitle>{t("Deny rules")}</DialogTitle>
          <DialogDescription>
            {t("Block the sandbox from connecting to matching domains, CIDRs, or IPs.")}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <form id="deny-rules-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-3">
            <div className="flex justify-end">
              <Button type="button" size="xs" variant="outline" disabled={saving} onClick={addRow}>
                <PlusIcon className="size-3" />
                {t("Add deny rule")}
              </Button>
            </div>
            {rows.length === 0 ? (
              <p className="text-muted-foreground rounded-lg border py-6 text-center text-xs">
                {t("No egress deny rules added.")}
              </p>
            ) : (
              <div className="grid max-h-64 gap-2 overflow-y-auto">
                {rows.map((row, idx) => (
                  <div
                    key={row.key}
                    className="grid grid-cols-[minmax(130px,175px)_minmax(0,1fr)_auto] items-center gap-2"
                  >
                    <Select
                      value={normalizeEgressRuleKind(row.rule.kind)}
                      disabled={saving}
                      onValueChange={(v) => updateRow(idx, { kind: v as EgressRule["kind"] })}
                    >
                      <SelectTrigger className="w-full text-xs">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {CANONICAL_EGRESS_RULE_KINDS.map((k) => (
                          <SelectItem key={k.value} value={k.value} className="text-xs">
                            {k.label()}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <Input
                      value={row.rule.pattern}
                      disabled={saving}
                      placeholder="billing.example.com"
                      onChange={(e) => updateRow(idx, { pattern: e.target.value })}
                      className="font-mono text-xs"
                    />
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      disabled={saving}
                      aria-label={t("Remove deny rule")}
                      onClick={() => removeRow(idx)}
                      className="text-muted-foreground hover:text-destructive"
                    >
                      <Trash2Icon className="size-3.5" />
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </form>
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="deny-rules-form" disabled={saving}>
            {saving && <Loader2Icon className="animate-spin" />}
            {t("Save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ModelChainDialog({
  run,
  profiles,
  open,
  onOpenChange,
  onUpdated,
}: {
  run: Run | null;
  profiles: LLMProfile[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onUpdated?: (run: Run) => void;
}) {
  const [selectedIds, setSelectedIds] = React.useState<number[]>([]);
  const [rotate, setRotate] = React.useState(false);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (!open || !run) return;
    setSelectedIds(run.profile_ids ?? []);
    setRotate(Boolean(run.rotate));
  }, [open, run]);

  function toggle(id: number, checked: boolean) {
    setSelectedIds((prev) => {
      if (checked) return prev.includes(id) ? prev : [...prev, id];
      return prev.filter((x) => x !== id);
    });
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!run) return;
    setSaving(true);
    try {
      const updated = await api.setRunProfiles(run.id, selectedIds, rotate);
      toast.success(t("Model chain updated"));
      onUpdated?.(updated);
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>{t("Model chain")}</DialogTitle>
          <DialogDescription>
            {t("Choose pinned LLM profiles for this run, or leave all unchecked to follow the global failover pool.")}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <form id="model-chain-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-3">
            {profiles.length === 0 ? (
              <p className="text-muted-foreground rounded-lg border py-6 text-center text-xs">
                {t("No model channels configured")}
              </p>
            ) : (
              <div className="grid max-h-56 gap-1.5 overflow-y-auto rounded-lg border p-2.5">
                {profiles.map((p) => {
                  const checkId = `chain-profile-${p.id}`;
                  return (
                    <div
                      key={p.id}
                      className="hover:bg-muted/50 flex items-center gap-2.5 rounded-md px-2 py-1.5 text-xs"
                    >
                      <Checkbox
                        id={checkId}
                        checked={selectedIds.includes(p.id)}
                        disabled={saving}
                        onCheckedChange={(v) => toggle(p.id, v === true)}
                      />
                      <Label htmlFor={checkId} className="min-w-0 flex-1 cursor-pointer truncate font-medium">
                        {p.name}
                      </Label>
                      <span className="text-muted-foreground truncate font-mono text-[11px]">{p.model}</span>
                    </div>
                  );
                })}
              </div>
            )}
            <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2">
              <Label htmlFor="model-chain-rotate" className="cursor-pointer text-xs">
                {t("Rotate / failover across profiles")}
              </Label>
              <Switch id="model-chain-rotate" checked={rotate} disabled={saving} onCheckedChange={setRotate} />
            </div>
          </form>
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="model-chain-form" disabled={saving}>
            {saving && <Loader2Icon className="animate-spin" />}
            {t("Save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function SteerRunDialog({
  run,
  open,
  onOpenChange,
  onSent,
}: {
  run: Run | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSent?: () => void;
}) {
  const [text, setText] = React.useState("");
  const [sending, setSending] = React.useState(false);

  React.useEffect(() => {
    if (open) setText("");
  }, [open]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!run) return;
    const trimmed = text.trim();
    if (!trimmed) {
      toast.error(t("Enter a steering instruction"));
      return;
    }
    setSending(true);
    try {
      await api.steerRun(run.id, trimmed);
      toast.success(t("Steering instruction sent to {target}", { target: run.target }));
      onSent?.();
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSending(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle>{t("Send steering instruction")}</DialogTitle>
          <DialogDescription>
            {run ? t("Inject a live course-correction note into {target}.", { target: run.target }) : ""}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <form id="steer-run-form" onSubmit={(e) => void handleSubmit(e)} className="grid gap-3">
            <div className="grid gap-1.5">
              <Label htmlFor="steer-run-text">{t("Instruction")}</Label>
              <Textarea
                id="steer-run-text"
                rows={4}
                value={text}
                disabled={sending}
                placeholder={t("e.g. Focus on /api/v2 auth headers and skip static assets.")}
                onChange={(e) => setText(e.target.value)}
              />
            </div>
          </form>
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={sending} onClick={() => onOpenChange(false)}>
            {t("Cancel")}
          </Button>
          <Button type="submit" form="steer-run-form" disabled={sending}>
            {sending && <Loader2Icon className="animate-spin" />}
            {t("Send instruction")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
