"use client";

import * as React from "react";

import { GitBranchIcon, ShieldCheckIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AttackPathGraph } from "@/lib/types";

type AttackPathsCardProps = {
  taskId: string;
};

// Read-only compact view of the task's evidence-aware attack-path graph.
// The full graph is available from GET /api/tasks/{id}/attack-paths.
export function AttackPathsCard({ taskId }: AttackPathsCardProps) {
  const [graph, setGraph] = React.useState<AttackPathGraph | null>(null);

  React.useEffect(() => {
    let alive = true;
    api
      .taskAttackPaths(taskId, 10)
      .then((next) => {
        if (alive) setGraph(next);
      })
      .catch(() => {
        // The card is optional; a failed read leaves it hidden.
      });
    return () => {
      alive = false;
    };
  }, [taskId]);

  const paths = graph?.paths ?? [];
  if (paths.length === 0) return null;

  return (
    <section className="min-w-0 space-y-2 border-t py-4">
      <h2 className="flex items-center gap-2 font-medium text-sm">
        <GitBranchIcon className="size-4" /> {t("Attack paths")}
        <span className="font-normal text-muted-foreground text-xs">{t("Top derived chains")}</span>
      </h2>
      <div className="flex flex-col gap-2">
        {paths.slice(0, 5).map((path) => (
          <div
            key={path.edges.map((edge) => edge.id).join("-") || "path"}
            className="flex flex-wrap items-center gap-2 text-sm"
          >
            <Badge variant={path.evidence_backed ? "default" : "secondary"} className="shrink-0">
              {path.evidence_backed ? <ShieldCheckIcon className="mr-1 size-3" /> : null}
              {path.evidence_backed ? t("Evidence-backed") : t("Hypothesis")}
            </Badge>
            <span
              className="min-w-0 flex-1 truncate"
              title={path.nodes.map((n) => n.label || `${n.kind}#${n.id}`).join(" → ")}
            >
              {path.nodes.map((n) => n.label || `${n.kind}#${n.id}`).join(" → ")}
            </span>
            <span className="shrink-0 text-muted-foreground text-xs">
              {path.edges.length} {t("edges")} · {t("score")} {path.score}
            </span>
          </div>
        ))}
      </div>
    </section>
  );
}
