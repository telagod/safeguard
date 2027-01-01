"use client";

import * as React from "react";

import { ChevronDownIcon, SearchIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

export interface MultiSelectOption {
  value: string;
  label: string;
  count?: number;
}

interface MultiSelectPopoverProps {
  label: string;
  options: MultiSelectOption[];
  selected: string[];
  onChange: (next: string[]) => void;
  /** Optional override for Clear button (e.g. restore a non-empty default instead of []). */
  onClear?: () => void;
  /** Optional override for whether the trigger button looks actively filtered. */
  isActive?: boolean;
  /** Optional text displayed when allMode is active (e.g. "All verdicts"). */
  allMode?: boolean;
  allModeLabel?: string;
  onSelectAllMode?: () => void;
  searchable?: boolean;
  searchPlaceholder?: string;
  className?: string;
  align?: "start" | "center" | "end";
  widthClassName?: string;
}

export function MultiSelectPopover({
  label,
  options,
  selected,
  onChange,
  onClear,
  isActive,
  allMode = false,
  allModeLabel,
  onSelectAllMode,
  searchable,
  searchPlaceholder,
  className,
  align = "start",
  widthClassName = "w-64",
}: MultiSelectPopoverProps) {
  const [open, setOpen] = React.useState(false);
  const [query, setQuery] = React.useState("");

  const showSearch = searchable ?? options.length > 8;

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter((o) => o.label.toLowerCase().includes(q) || o.value.toLowerCase().includes(q));
  }, [options, query]);

  const selectedSet = React.useMemo(() => new Set(selected), [selected]);

  function toggleValue(val: string) {
    if (allMode) {
      onChange([val]);
      return;
    }
    const next = new Set(selectedSet);
    if (next.has(val)) {
      next.delete(val);
    } else {
      next.add(val);
    }
    onChange([...next]);
  }

  let triggerSummary = label;
  if (allMode && allModeLabel) {
    triggerSummary = allModeLabel;
  } else if (selected.length === 1) {
    const found = options.find((o) => o.value === selected[0]);
    triggerSummary = `${label}: ${found?.label ?? selected[0]}`;
  } else if (selected.length > 1) {
    triggerSummary = label;
  }

  const highlighted = isActive ?? (selected.length > 0 || allMode);

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setQuery("");
      }}
    >
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className={cn(
            "h-9 shrink-0 gap-1.5 text-xs font-normal",
            highlighted && "border-primary/40 bg-primary/5 font-medium",
            className,
          )}
        >
          <span className="max-w-40 truncate">{triggerSummary}</span>
          {!allMode && selected.length > 1 && (
            <Badge variant="secondary" className="h-4.5 rounded-sm px-1.5 font-mono text-[10px] tabular-nums">
              {selected.length}
            </Badge>
          )}
          <ChevronDownIcon className="text-muted-foreground size-3.5 shrink-0" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align={align} className={cn("p-0", widthClassName)}>
        {showSearch && (
          <div className="border-b p-2">
            <div className="relative">
              <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2" />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={searchPlaceholder ?? t("Filter options…")}
                className="h-7 pl-7 text-xs"
              />
            </div>
          </div>
        )}
        <div className="max-h-64 overflow-y-auto p-1">
          {onSelectAllMode && (
            <button
              type="button"
              onClick={() => onSelectAllMode()}
              className={cn(
                "hover:bg-accent flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-xs transition-colors",
                allMode && "bg-accent/70 font-medium",
              )}
            >
              <Checkbox checked={allMode} tabIndex={-1} className="pointer-events-none" />
              <span className="flex-1 truncate">{allModeLabel ?? t("All")}</span>
            </button>
          )}
          {filtered.length === 0 ? (
            <p className="text-muted-foreground px-2 py-4 text-center text-xs">{t("No matching options")}</p>
          ) : (
            filtered.map((opt) => {
              const checked = !allMode && selectedSet.has(opt.value);
              return (
                <button
                  key={opt.value}
                  type="button"
                  onClick={() => toggleValue(opt.value)}
                  className="hover:bg-accent flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-xs transition-colors"
                >
                  <Checkbox checked={checked} tabIndex={-1} className="pointer-events-none" />
                  <span className="min-w-0 flex-1 truncate">{opt.label}</span>
                  {opt.count !== undefined && (
                    <span className="text-muted-foreground shrink-0 font-mono text-[10px] tabular-nums">
                      {opt.count}
                    </span>
                  )}
                </button>
              );
            })
          )}
        </div>
        {(selected.length > 0 || onSelectAllMode) && (
          <div className="flex items-center justify-between gap-2 border-t px-2 py-1.5">
            {onSelectAllMode ? (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-6 text-[11px]"
                onClick={() => onSelectAllMode()}
              >
                {allModeLabel ?? t("All")}
              </Button>
            ) : (
              <span className="text-muted-foreground text-[11px] tabular-nums">
                {t("{count} selected", { count: selected.length })}
              </span>
            )}
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="h-6 text-[11px]"
              disabled={onClear ? !highlighted : selected.length === 0 && !allMode}
              onClick={() => {
                if (onClear) onClear();
                else onChange([]);
                setOpen(false);
              }}
            >
              {t("Clear")}
            </Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
