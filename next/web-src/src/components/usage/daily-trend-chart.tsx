"use client";

import * as React from "react";

import { BarChart3Icon, ChevronDownIcon } from "lucide-react";

import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { formatEur } from "@/lib/download";
import { formatTokens } from "@/lib/format";
import type { UsageSummary } from "@/lib/types";
import { cn } from "@/lib/utils";

type ChartMetric = "tokens" | "cost" | "calls";

function metricValue(row: UsageSummary, metric: ChartMetric): number {
  if (metric === "cost") return row.cost_eur;
  if (metric === "calls") return row.calls;
  return row.input_tokens + row.output_tokens + row.cache_read_tokens + row.cache_write_tokens;
}

function formatMetric(value: number, metric: ChartMetric): string {
  if (metric === "cost") return formatEur(value);
  if (metric === "calls") return String(value);
  return formatTokens(value);
}

export function DailyTrendChart({ rows }: { rows: UsageSummary[] }) {
  const [metric, setMetric] = React.useState<ChartMetric>("tokens");
  const [hoveredIdx, setHoveredIdx] = React.useState<number | null>(null);
  const [tableOpen, setTableOpen] = React.useState(false);

  const values = React.useMemo(() => rows.map((r) => metricValue(r, metric)), [rows, metric]);
  const maxVal = React.useMemo(() => Math.max(0, ...values), [values]);
  let activeRow: UsageSummary | null = null;
  if (hoveredIdx !== null) {
    activeRow = rows[hoveredIdx] ?? null;
  } else if (rows.length > 0) {
    activeRow = rows[rows.length - 1] ?? null;
  }

  return (
    <Card>
      <CardHeader className="gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle className="text-base">{t("Daily trend")}</CardTitle>
            <CardDescription>
              {activeRow
                ? t("{day} · {calls} calls · {tokens} tokens · {cost}", {
                    day: activeRow.day ?? "—",
                    calls: activeRow.calls,
                    tokens: formatTokens(activeRow.input_tokens + activeRow.output_tokens),
                    cost: formatEur(activeRow.cost_eur),
                  })
                : t("Hover any bar to inspect daily tokens, cost, and calls.")}
            </CardDescription>
          </div>
          <div className="flex items-center gap-1 rounded-lg border p-0.5">
            {(
              [
                { id: "tokens", label: t("Tokens") },
                { id: "cost", label: t("Cost") },
                { id: "calls", label: t("Calls") },
              ] as const
            ).map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setMetric(opt.id)}
                className={cn(
                  "rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
                  metric === opt.id
                    ? "bg-primary text-primary-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
      </CardHeader>
      <CardContent className="grid gap-3">
        {rows.length === 0 ? (
          <Empty className="border py-8">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <BarChart3Icon />
              </EmptyMedia>
              <EmptyTitle>{t("No usage data in this period")}</EmptyTitle>
              <EmptyDescription>
                {t("LLM calls recorded within the selected time window will appear here.")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <>
            <div className="overflow-x-auto pb-1">
              <div className="bg-muted/20 flex h-44 min-w-[280px] items-end gap-1.5 rounded-lg border px-3 pt-6 pb-2">
                {rows.map((row, idx) => {
                  const val = values[idx] ?? 0;
                  const pct = maxVal > 0 ? Math.max(4, Math.round((val / maxVal) * 100)) : 4;
                  const isActive = hoveredIdx === idx;
                  const dayLabel = (row.day ?? "").slice(5);
                  const showLabel =
                    rows.length <= 16 || idx % Math.ceil(rows.length / 10) === 0 || idx === rows.length - 1;
                  return (
                    <div
                      key={row.day ?? idx}
                      className="group relative flex h-full min-w-[14px] flex-1 flex-col items-center justify-end gap-1.5"
                    >
                      <button
                        type="button"
                        onMouseEnter={() => setHoveredIdx(idx)}
                        onMouseLeave={() => setHoveredIdx(null)}
                        onFocus={() => setHoveredIdx(idx)}
                        onBlur={() => setHoveredIdx(null)}
                        aria-label={`${row.day ?? ""}: ${formatMetric(val, metric)}`}
                        className="flex h-full w-full items-end justify-center focus:outline-none"
                      >
                        <div
                          style={{ height: `${pct}%` }}
                          className={cn(
                            "w-full max-w-9 rounded-t-sm transition-all",
                            isActive ? "bg-primary" : "bg-primary/70 group-hover:bg-primary",
                          )}
                        />
                      </button>
                      <span className="text-muted-foreground h-3.5 font-mono text-[10px] leading-none">
                        {showLabel ? dayLabel : ""}
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>

            <Collapsible open={tableOpen} onOpenChange={setTableOpen}>
              <CollapsibleTrigger asChild>
                <button
                  type="button"
                  className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-xs font-medium"
                >
                  <ChevronDownIcon className={cn("size-3.5 transition-transform", tableOpen && "rotate-180")} />
                  {tableOpen
                    ? t("Hide daily breakdown")
                    : t("Show daily breakdown ({count} days)", { count: rows.length })}
                </button>
              </CollapsibleTrigger>
              <CollapsibleContent className="mt-2">
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t("Date")}</TableHead>
                        <TableHead className="text-right">{t("Calls")}</TableHead>
                        <TableHead className="text-right">{t("Errors")}</TableHead>
                        <TableHead className="text-right">{t("Input")}</TableHead>
                        <TableHead className="text-right">{t("Output")}</TableHead>
                        <TableHead className="text-right">{t("Cache read")}</TableHead>
                        <TableHead className="text-right">{t("Cost")}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {[...rows].reverse().map((row) => (
                        <TableRow key={row.day}>
                          <TableCell className="font-mono text-xs">{row.day}</TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">{row.calls}</TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">{row.errors}</TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {formatTokens(row.input_tokens)}
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {formatTokens(row.output_tokens)}
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {formatTokens(row.cache_read_tokens)}
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {formatEur(row.cost_eur)}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              </CollapsibleContent>
            </Collapsible>
          </>
        )}
      </CardContent>
    </Card>
  );
}
