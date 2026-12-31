"use client";

import type { ReactNode } from "react";
import { isValidElement } from "react";

import { ListEmpty, ListSkeleton } from "@/components/data/list-state";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

export type ColumnDef<T> = {
  key: string;
  header: ReactNode;
  render?: (row: T) => ReactNode;
  className?: string;
  headerClassName?: string;
  mobile?: "primary" | "secondary" | "meta" | "hidden";
};

export type EmptyConfig = {
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
};

function isEmptyConfig(value: ReactNode | EmptyConfig): value is EmptyConfig {
  return (
    typeof value === "object" &&
    value !== null &&
    !isValidElement(value) &&
    !Array.isArray(value) &&
    "title" in value
  );
}

function defaultCellValue<T>(row: T, col: ColumnDef<T>): ReactNode {
  if (col.render) return col.render(row);
  if (typeof row === "object" && row !== null && col.key in row) {
    const val = (row as Record<string, unknown>)[col.key];
    if (val === null || val === undefined || val === "") return "—";
    return String(val);
  }
  return "—";
}

function DefaultRowCard<T>({
  row,
  columns,
  onRowClick,
  rowActions,
}: {
  row: T;
  columns: ColumnDef<T>[];
  onRowClick?: (row: T) => void;
  rowActions?: (row: T) => ReactNode;
}) {
  const visibleCols = columns.filter((col) => col.mobile !== "hidden");
  const primaryCol = visibleCols.find((col) => col.mobile === "primary") ?? visibleCols[0];
  const secondaryCols = visibleCols.filter(
    (col) => col !== primaryCol && (col.mobile === "secondary" || col.mobile === undefined),
  );
  const metaCols = visibleCols.filter((col) => col !== primaryCol && col.mobile === "meta");
  const actionsNode = rowActions?.(row);

  return (
    <div
      role={onRowClick ? "button" : undefined}
      tabIndex={onRowClick ? 0 : undefined}
      onClick={onRowClick ? () => onRowClick(row) : undefined}
      onKeyDown={
        onRowClick
          ? (e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                onRowClick(row);
              }
            }
          : undefined
      }
      className={cn(
        "bg-card grid min-w-0 gap-2 rounded-lg border p-3 text-sm transition-colors",
        onRowClick && "hover:bg-muted/40 focus-visible:ring-ring cursor-pointer outline-none focus-visible:ring-2",
      )}
    >
      <div className="flex min-w-0 items-start justify-between gap-2">
        <div className="min-w-0 flex-1 break-words">{primaryCol ? defaultCellValue(row, primaryCol) : null}</div>
        {actionsNode && (
          <div
            className="flex shrink-0 items-center gap-1"
            onClick={(e) => e.stopPropagation()}
            onKeyDown={(e) => e.stopPropagation()}
          >
            {actionsNode}
          </div>
        )}
      </div>

      {secondaryCols.length > 0 && (
        <div className="grid min-w-0 grid-cols-1 gap-1.5 text-xs sm:grid-cols-2">
          {secondaryCols.map((col) => (
            <div key={col.key} className="flex min-w-0 items-baseline justify-between gap-2 sm:flex-col sm:gap-0.5">
              <span className="text-muted-foreground shrink-0 text-[11px]">{col.header}</span>
              <div className="min-w-0 break-words text-right sm:text-left">{defaultCellValue(row, col)}</div>
            </div>
          ))}
        </div>
      )}

      {metaCols.length > 0 && (
        <div className="text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-t pt-2 text-[11px]">
          {metaCols.map((col) => (
            <div key={col.key} className="flex min-w-0 items-center gap-1">
              <span className="opacity-75">{col.header}:</span>
              <div className="min-w-0 break-words">{defaultCellValue(row, col)}</div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/**
 * Responsive data presentation:
 * - Desktop (lg+): real semantic <table> using the shared Table primitive (which owns its own overflow-x-auto fallback).
 * - Mobile/Tablet (<lg): compact card list driven by `renderCard` or column `mobile` priority hints.
 */
export function ResponsiveDataTable<T>({
  columns,
  rows,
  getRowKey,
  renderCard,
  onRowClick,
  loading = false,
  loadingRows = 5,
  empty,
  minTableWidth = "min-w-[720px]",
  rowActions,
  actionsHeader,
  actionsClassName,
  rowClassName,
  className,
  cardListClassName,
}: {
  columns: ColumnDef<T>[];
  rows: T[];
  getRowKey: (row: T) => string;
  renderCard?: (row: T, columns: ColumnDef<T>[]) => ReactNode;
  onRowClick?: (row: T) => void;
  loading?: boolean;
  loadingRows?: number;
  empty?: ReactNode | EmptyConfig;
  minTableWidth?: string;
  rowActions?: (row: T) => ReactNode;
  actionsHeader?: ReactNode;
  actionsClassName?: string;
  rowClassName?: (row: T) => string | undefined;
  className?: string;
  cardListClassName?: string;
}) {
  if (loading && rows.length === 0) {
    return <ListSkeleton rows={loadingRows} className={className} />;
  }

  if (rows.length === 0) {
    if (empty === undefined) {
      return <ListEmpty title={t("No records")} className={className} />;
    }
    if (isEmptyConfig(empty)) {
      return (
        <ListEmpty
          icon={empty.icon}
          title={empty.title}
          description={empty.description}
          action={empty.action}
          className={className}
        />
      );
    }
    return <>{empty}</>;
  }

  return (
    <div className={cn("min-w-0", className)}>
      {/* Desktop semantic table; Table primitive owns the single overflow-x-auto wrapper */}
      <div className="hidden lg:block">
        <Table className={minTableWidth}>
          <TableHeader>
            <TableRow>
              {columns.map((col) => (
                <TableHead key={col.key} className={col.headerClassName}>
                  {col.header}
                </TableHead>
              ))}
              {rowActions && (
                <TableHead className={cn("text-right", actionsClassName)}>{actionsHeader ?? t("Actions")}</TableHead>
              )}
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((row) => (
              <TableRow
                key={getRowKey(row)}
                onClick={onRowClick ? () => onRowClick(row) : undefined}
                className={cn(onRowClick && "cursor-pointer", rowClassName?.(row))}
              >
                {columns.map((col) => (
                  <TableCell key={col.key} className={col.className}>
                    {defaultCellValue(row, col)}
                  </TableCell>
                ))}
                {rowActions && (
                  <TableCell
                    className={cn("text-right whitespace-nowrap", actionsClassName)}
                    onClick={(e) => e.stopPropagation()}
                  >
                    {rowActions(row)}
                  </TableCell>
                )}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>

      {/* Mobile / tablet card fallback */}
      <div className={cn("grid gap-2 lg:hidden", cardListClassName)}>
        {rows.map((row) => (
          <div key={getRowKey(row)} className="min-w-0">
            {renderCard ? (
              renderCard(row, columns)
            ) : (
              <DefaultRowCard row={row} columns={columns} onRowClick={onRowClick} rowActions={rowActions} />
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
