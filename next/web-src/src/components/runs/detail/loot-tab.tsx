"use client";

import * as React from "react";

import { Loader2Icon, SaveIcon, ShieldCheckIcon } from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { categoryLabel, SeverityBadge } from "@/components/findings-meta";
import { LootPlaintextBlocks } from "@/components/loot-plaintext-blocks";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import { parseListInput } from "@/lib/time";
import type { Loot, LootDisposition } from "@/lib/types";
import { cn } from "@/lib/utils";

const DISPOSITIONS: LootDisposition[] = [
  "open",
  "confirmed",
  "reported",
  "accepted",
  "rejected",
  "fixed",
  "ignored",
  "duplicate",
  "sealed",
];

function LootItemCard({ item, onSaved }: { item: Loot; onSaved: () => void }) {
  const [disposition, setDisposition] = React.useState(item.disposition ?? "open");
  const [note, setNote] = React.useState(item.note ?? "");
  const [tagsText, setTagsText] = React.useState((item.tags ?? []).join(", "));
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    setDisposition(item.disposition ?? "open");
    setNote(item.note ?? "");
    setTagsText((item.tags ?? []).join(", "));
  }, [item.disposition, item.note, item.tags]);

  const dirty =
    disposition !== (item.disposition ?? "open") ||
    note !== (item.note ?? "") ||
    tagsText !== (item.tags ?? []).join(", ");

  async function handleSave() {
    setSaving(true);
    try {
      await api.patchLoot(item.id, {
        disposition,
        note,
        tags: parseListInput(tagsText),
      });
      toast.success(t("Saved triage for finding #{id}", { id: item.id }));
      onSaved();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSaving(false);
    }
  }

  const copyPayload = item.evidence ? item.evidence : `${item.vuln_class ?? item.kind}: ${item.target}\n${item.plain}`;

  return (
    <Card size="sm">
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <SeverityBadge severity={item.severity || "medium"} />
              <Badge variant="outline" className="text-[11px]">
                {categoryLabel(item.category, item.kind)}
              </Badge>
              {item.title && <CardTitle className="text-sm">{item.title}</CardTitle>}
              <Badge
                variant="outline"
                className={cn(
                  "text-[11px]",
                  item.verdict === "verified"
                    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                    : "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-300",
                )}
              >
                {item.verdict}
              </Badge>
              {item.occurrences > 1 && (
                <Badge variant="secondary" className="font-mono text-[11px]">
                  ×{item.occurrences}
                </Badge>
              )}
              <CardTitle className="text-sm">{item.vuln_class ? item.vuln_class : item.kind}</CardTitle>
            </div>
            <CardDescription className="truncate font-mono text-xs">{item.target}</CardDescription>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <CopyButton text={copyPayload} label={t("Copy evidence")} size="xs" />
          </div>
        </div>
      </CardHeader>
      <CardContent className="grid gap-3 text-xs">
        <p className="text-sm leading-relaxed whitespace-pre-wrap">{item.plain}</p>

        <LootPlaintextBlocks item={item} />

        {item.reason && (
          <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-2 text-amber-800 dark:text-amber-300">
            <span className="font-medium">{t("Reason")}: </span>
            {item.reason}
          </div>
        )}

        {item.evidence && (
          <div className="grid gap-1">
            <span className="text-muted-foreground font-medium">{t("Evidence")}</span>
            <pre className="bg-muted/60 max-h-56 overflow-auto rounded-md border p-2.5 font-mono text-[11px] leading-relaxed break-all whitespace-pre-wrap">
              {item.evidence}
            </pre>
          </div>
        )}

        {item.fix && (
          <div className="grid gap-1">
            <span className="text-muted-foreground font-medium">{t("Remediation")}</span>
            <p className="text-muted-foreground leading-relaxed">{item.fix}</p>
          </div>
        )}

        <div className="grid min-w-0 gap-3 border-t pt-3 sm:grid-cols-[minmax(150px,180px)_minmax(0,1fr)]">
          <div className="grid gap-1.5">
            <Label htmlFor={`loot-disp-${item.id}`} className="text-xs">
              {t("Disposition")}
            </Label>
            <Select value={disposition} disabled={saving} onValueChange={setDisposition}>
              <SelectTrigger id={`loot-disp-${item.id}`} className="h-8 w-full text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {DISPOSITIONS.map((d) => (
                  <SelectItem key={d} value={d}>
                    {d}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className="grid gap-1.5">
            <Label htmlFor={`loot-tags-${item.id}`} className="text-xs">
              {t("Tags")}
            </Label>
            <Input
              id={`loot-tags-${item.id}`}
              value={tagsText}
              disabled={saving}
              placeholder="auth, high-impact"
              onChange={(e) => setTagsText(e.target.value)}
              className="h-8 font-mono text-xs"
            />
          </div>
        </div>

        <div className="grid gap-1.5">
          <Label htmlFor={`loot-note-${item.id}`} className="text-xs">
            {t("Note")}
          </Label>
          <Textarea
            id={`loot-note-${item.id}`}
            rows={2}
            value={note}
            disabled={saving}
            placeholder={t("Add triage notes or reproduction context…")}
            onChange={(e) => setNote(e.target.value)}
            className="text-xs"
          />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-muted-foreground font-mono text-[11px]">
            {t("Updated {time}", { time: formatShortDateTime(item.updated_at, { empty: "—" }) })}
          </span>
          <Button type="button" size="sm" disabled={saving || !dirty} onClick={() => void handleSave()}>
            {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
            {t("Save triage")}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

export function LootTab({
  verified,
  excluded,
  onUpdated,
}: {
  verified: Loot[];
  excluded: Loot[];
  onUpdated: () => void;
}) {
  const [bucket, setBucket] = React.useState<"verified" | "excluded">("verified");
  const items = bucket === "verified" ? verified : excluded;

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          onClick={() => setBucket("verified")}
          className={cn(
            "focus-visible:outline-ring inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline-2",
            bucket === "verified"
              ? "border-primary bg-primary text-primary-foreground"
              : "border-border bg-background text-muted-foreground hover:bg-muted/60 hover:text-foreground",
          )}
        >
          <span>{t("Verified")}</span>
          <span className="font-mono text-[11px] opacity-80">{verified.length}</span>
        </button>
        <button
          type="button"
          onClick={() => setBucket("excluded")}
          className={cn(
            "focus-visible:outline-ring inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline-2",
            bucket === "excluded"
              ? "border-primary bg-primary text-primary-foreground"
              : "border-border bg-background text-muted-foreground hover:bg-muted/60 hover:text-foreground",
          )}
        >
          <span>{t("Excluded")}</span>
          <span className="font-mono text-[11px] opacity-80">{excluded.length}</span>
        </button>
      </div>

      {items.length === 0 ? (
        <Empty className="bg-card border py-10">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ShieldCheckIcon />
            </EmptyMedia>
            <EmptyTitle>{bucket === "verified" ? t("No verified loot") : t("No excluded loot")}</EmptyTitle>
            <EmptyDescription>
              {bucket === "verified"
                ? t("Verified credentials and vulnerabilities discovered by this run appear here.")
                : t("Rejected, sealed, or low-value candidates appear here.")}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="grid gap-3">
          {items.map((item) => (
            <LootItemCard key={item.id} item={item} onSaved={onUpdated} />
          ))}
        </div>
      )}
    </div>
  );
}
