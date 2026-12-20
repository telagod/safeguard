import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";

import { TaskProgress } from "./task-progress.tsx";
import assert from "node:assert/strict";
import test from "node:test";

function render(task, props = {}) {
  return renderToStaticMarkup(
    createElement(TaskProgress, {
      task,
      running: [],
      blocked: 2,
      open: 3,
      total: 5,
      findings: [
        { id: "1", severity: "high", status: "confirmed" },
        { id: "2", severity: "critical", status: "pending" },
        { id: "3", severity: "medium", status: "false_positive" },
      ],
      onNavigate: () => assert.fail(),
      ...props,
    }),
  );
}

test("progress distinguishes all findings from confirmed findings", () => {
  const html = render({ engine_mode: "exploring", goals_total: 4, goals_met: 1 });
  const counts = [...html.matchAll(/<dt[^>]*>([^<]+)<\/dt><dd[^>]*>(\d+)<\/dd>/g)];
  const values = Object.fromEntries(counts.map(([, label, value]) => [label, Number(value)]));
  assert.equal(values[t("Findings")], 3);
  assert.equal(values[t("Confirmed findings")], 1);
  assert.equal(values[t("Blocked intents")], 2);
  assert.ok(html.includes(t("Goals {met}/{total}", { met: 1, total: 4 })));
  assert.ok(html.includes(t("Sessions")));
  assert.match(html, /aria-valuenow="25"/);
});

test("unknown goal counts aren't drawn as zero progress", () => {
  assert.equal(render(null), "");
  const html = render({});
  assert.ok(html.includes(t("Goals {met}/{total}", { met: "—", total: "—" })));
  assert.doesNotMatch(html, /role="progressbar"/);
});

test("a task uses its own Unix activity time and ignores unrelated stats", () => {
  const task = { id: "t1", last_activity_unix: 1_700_000_000 };
  const stats = { active_task: { id: "t2", last_activity: 1_700_000_999 }, exploration: { intent: 9876 } };
  const html = render(task, { stats });
  assert.ok(html.includes(formatShortDateTime(task.last_activity_unix * 1000)));
  assert.doesNotMatch(html, />9876</);
  const live = render(task, { stats: { active_task: { ...stats.active_task, id: task.id } } });
  assert.ok(live.includes(formatShortDateTime(stats.active_task.last_activity * 1000)));
});

test("task totals stay distinct from the counts in the two latest result windows", () => {
  const task = { id: "t1", in_flight: 8 };
  const stats = { active_task: { id: task.id }, exploration: { intent: 411, finding: 271 } };
  const findings = Array.from({ length: 200 }, (_, i) => ({
    id: String(i),
    severity: "high",
    status: i === 1 ? "confirmed" : "pending",
  }));
  const html = render(task, { stats, total: 300, findings });
  const counts = [...html.matchAll(/<dt[^>]*>([^<]+)<\/dt><dd[^>]*>(\d+)<\/dd>/g)];
  const values = Object.fromEntries(counts.map(([, label, value]) => [label, Number(value)]));
  assert.equal(values[t("Total intents")], 411);
  assert.equal(values[t("Findings")], 271);
  assert.equal(values[t("Running workers")], 8);
  assert.equal(values[t("Open in latest {count} intents", { count: 300 })], 3);
  assert.equal(values[t("Blocked in latest {count} intents", { count: 300 })], 2);
  assert.equal(values[t("Confirmed in latest {count} findings", { count: 200 })], 1);
  assert.ok(html.includes(t("No running intents in the latest {count}", { count: 300 })));

  const legacy = render(task, { total: 300, findings });
  assert.ok(legacy.includes("≥300"));
  assert.ok(legacy.includes("≥200"));
});
