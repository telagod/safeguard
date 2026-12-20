"use client";

import { memo, useMemo, useState } from "react";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { t } from "@/i18n";
import { assetBasis, coverageGapLabel, evidenceSource, outcomeLabel } from "@/lib/coverage-evidence";
import { taskAssetTypeLabel } from "@/lib/task-assets";
import type { CoverageGap, FrontierKey, NewAssetType, TaskCoverage } from "@/lib/types";

import { ReviewPages } from "./review-pages";

function Counts({ items }: { items: [string, number | undefined][] }) {
  return (
    <dl className="grid min-w-0 grid-cols-2 gap-x-4 gap-y-2 rounded-md bg-muted/40 px-3 py-2 md:grid-cols-4">
      {items.map(([label, count]) => (
        <div key={label} className="min-w-0">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="font-medium text-sm tabular-nums">{count ?? "—"}</dd>
        </div>
      ))}
    </dl>
  );
}

function EntryKey({ entry }: { entry: Partial<FrontierKey> }) {
  return (
    <span className="block text-muted-foreground">
      <code>{[entry.surface, entry.risk_area, entry.vector].filter(Boolean).join(" · ")}</code>
      {entry.actor && (
        <>
          {" "}
          · {t("Actor")} · {entry.actor}
        </>
      )}
    </span>
  );
}

function GapRow({ gap }: { gap: CoverageGap }) {
  return (
    <li className="p-2">
      <strong className="font-medium">{coverageGapLabel(gap.kind)}</strong>
      <EntryKey entry={gap} />
    </li>
  );
}

function EvidenceRows({ coverage }: { coverage: TaskCoverage }) {
  const [filter, setFilter] = useState("all");
  const entries = useMemo(() => {
    if (!Array.isArray(coverage.entries)) return [];
    return filter === "all" ? coverage.entries : coverage.entries.filter((row) => row.source_status === filter);
  }, [coverage.entries, filter]);
  if (!Array.isArray(coverage.entries)) return null;
  return (
    <details className="min-w-0 space-y-2">
      <summary className="cursor-pointer py-1 font-medium">
        {t("Evidence records")} · {coverage.entries.length + (coverage.entries_omitted ?? 0)}
      </summary>
      <NativeSelect
        size="sm"
        value={filter}
        aria-label={t("Source")}
        onChange={(event) => setFilter(event.target.value)}
      >
        <NativeSelectOption value="all">{t("All")}</NativeSelectOption>
        {["task_linked", "missing", "unavailable", "text_only", "none"].map((value) => (
          <NativeSelectOption key={value} value={value}>
            {evidenceSource(value)}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {entries.length === 0 ? (
        <p className="text-muted-foreground">
          {coverage.entries_omitted ? t("No matching records in this preview") : t("No matching records")}
        </p>
      ) : (
        <ReviewPages
          key={filter}
          items={entries}
          render={(row) => (
            <li key={JSON.stringify([row.surface, row.risk_area, row.vector, row.actor])} className="p-2">
              <p className="font-medium">
                {evidenceSource(row.source_status)} · {outcomeLabel(row.outcome)}
              </p>
              <EntryKey entry={row} />
              <div className="text-muted-foreground">
                {[row.worker, row.intent_id ? "#" + row.intent_id : "", row.updated_at].filter(Boolean).join(" · ")}
              </div>
              {row.evidence && <p className="mt-1 whitespace-pre-wrap font-mono">{row.evidence}</p>}
              {row.reason && <p className="mt-1 whitespace-pre-wrap">{row.reason}</p>}
            </li>
          )}
        />
      )}
    </details>
  );
}

export const CoverageEvidence = memo(function CoverageEvidence({ coverage }: { coverage: TaskCoverage }) {
  const observations: {
    tested?: number | null;
    denominator?: number | null;
    by_type?: TaskCoverage["by_type"] | null;
  } = coverage;
  const assets = assetBasis(coverage);
  const ledger = coverage.assessment?.ledger;
  const cells = coverage.assessment?.cells;
  const gaps = coverage.gaps;
  const complete = coverage.completeness;
  if (!coverage.enabled) return null;
  return (
    <Card className="min-w-0 gap-3 [overflow-wrap:anywhere]">
      <CardHeader>
        <CardTitle className="text-base">{t("Coverage and evidence")}</CardTitle>
        <p className="text-muted-foreground text-xs">
          {complete?.complete === true
            ? t("Run completed. Coverage may be partial.")
            : complete?.caveat || complete?.state || t("Unknown")}
        </p>
      </CardHeader>
      <CardContent className="min-w-0 space-y-3 text-xs leading-relaxed">
        {assets ? (
          <>
            <p className="flex flex-wrap items-baseline gap-x-2">
              <strong className="text-xl tabular-nums">
                {assets.approved_local > 0 && !assets.missing_exploration
                  ? (assets.local_facts_in_approved ?? "—") + " / " + assets.approved_local
                  : "—"}
              </strong>
              <span>{t("Approved assets with confirmed facts from this task")}</span>
            </p>
            <h4 className="font-medium">
              {t("Registered assets")} · {coverage.denominator}
            </h4>
            <Counts
              items={[
                [t("Approved here"), assets.approved_local],
                [t("Approved only by a source task"), assets.approved_source_only],
                [t("Unapproved scope only"), assets.unapproved_only],
                [t("Fact links only"), assets.fact_only],
              ]}
            />
            <p className="text-muted-foreground">
              {t("Approved assets without a tracking cell")} · {assets.without_cell ?? "—"} · {t("Source tasks")} ·{" "}
              {assets.direct_sources ?? "—"} · {t("Unavailable")} · {assets.unavailable_sources ?? "—"}
            </p>
            {(assets.missing_exploration || assets.unavailable_sources > 0) && (
              <p role="status">{t("Task or source data is missing. Counts may be incomplete.")}</p>
            )}
          </>
        ) : (
          <p>{t("Asset breakdown unavailable")}</p>
        )}
        <details className="space-y-2">
          <summary className="cursor-pointer py-1">
            {t("Assets linked to observations")} · {observations.tested ?? "—"} / {observations.denominator ?? "—"}
          </summary>
          <p>
            {t("Local {local} · inherited {inherited}", {
              local: coverage.local_fact_assets ?? "—",
              inherited: coverage.inherited_fact_assets ?? "—",
            })}
          </p>
          <div className="flex flex-wrap gap-2">
            {observations.by_type?.map((b) => (
              <span key={b.type} className="rounded-md bg-muted px-2 py-1">
                {taskAssetTypeLabel(b.type as NewAssetType) || b.type} · {b.tested}/{b.total}
              </span>
            ))}
          </div>
        </details>
        {ledger && (
          <>
            <h4 className="font-medium">{t("Evidence sources")}</h4>
            <Counts
              items={[
                [evidenceSource("task_linked"), ledger.task_linked],
                [evidenceSource("text_only"), ledger.text_only],
                [evidenceSource("missing"), ledger.missing],
                [evidenceSource("unavailable"), ledger.unavailable],
                [evidenceSource("none"), ledger.none],
              ]}
            />
            <p className="text-muted-foreground">
              {t("A citation links a record to this task. It does not verify the result.")}
            </p>
          </>
        )}
        {cells && (
          <Counts
            items={[
              [t("Results linked to task citations"), cells.linked_results],
              [t("Results without a matching record"), cells.unmatched_results],
              [t("Cells with missing assets"), cells.missing_assets],
            ]}
          />
        )}
        {coverage.omission_reason === "preview_limit" && (
          <p className="rounded-md border border-amber-500/40 bg-amber-500/5 p-2">
            {t(
              "The preview limit hides {entries} evidence records and {gaps} gaps. Totals include them. Filters apply only to the preview.",
              { entries: coverage.entries_omitted ?? 0, gaps: coverage.gaps_omitted ?? 0 },
            )}
          </p>
        )}
        <h4 className="font-medium">
          {t("Coverage gaps: {count}", {
            count: Array.isArray(gaps) ? gaps.length + (coverage.gaps_omitted ?? 0) : "—",
          })}
        </h4>
        {Array.isArray(gaps) && gaps.length > 0 && (
          <ReviewPages
            items={gaps}
            render={(gap, index) => (
              <GapRow
                key={JSON.stringify([gap.kind, gap.surface, gap.risk_area, gap.vector, gap.actor, index])}
                gap={gap}
              />
            )}
          />
        )}
        <EvidenceRows coverage={coverage} />
      </CardContent>
    </Card>
  );
});
