import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { Tabs } from "@/components/ui/tabs";
import { readQuery } from "@/lib/navigation";

import { defaultTaskTab, TASK_TABS, TASK_VIEWS, TaskNavigation, taskViewFor } from "./task-navigation.tsx";
import assert from "node:assert/strict";
import test from "node:test";

function tabFor(search) {
  const approval = new URLSearchParams(search).get("approval");
  return readQuery(search, "tab", defaultTaskTab(approval), TASK_TABS);
}

test("task links open findings except when locating an approval in its session", () => {
  assert.equal(tabFor("?id=7"), "findings");
  assert.equal(tabFor("?id=7&tab=unknown"), "findings");
  assert.equal(tabFor("?id=7&approval=19"), "sessions");
  assert.equal(tabFor("?id=7&approval=19&tab=report"), "report");
  assert.equal(tabFor("?id=7&approval=19&tab=unknown"), "sessions");
  assert.equal(tabFor("?id=7&tab=sessions"), "sessions");
  for (const value of ["", "0", "1.5", "-3", "ABC", "9007199254740992"]) {
    assert.equal(tabFor(`?id=7&approval=${value}`), "findings");
  }
});

test("every legacy tab has exactly one group and remains selected from its URL", () => {
  const views = {
    findings: ["findings", "retests", "report"],
    progress: ["overview", "sessions", "intercept", "graph", "broadcast"],
    resources: ["assets", "coverage", "credentials"],
  };
  assert.deepEqual(TASK_TABS, Object.values(views).flat());
  assert.deepEqual(
    TASK_VIEWS.map((view) => view.id),
    Object.keys(views),
  );
  for (const [view, tabs] of Object.entries(views)) {
    for (const tab of tabs) {
      assert.equal(taskViewFor(tabFor(`?id=7&tab=${tab}`)).id, view);
      const markup = renderToStaticMarkup(
        createElement(
          Tabs,
          { value: tab },
          createElement(TaskNavigation, { tab, onNavigate: () => assert.fail(), pendingCount: 23 }),
        ),
      );
      assert.equal((markup.match(/data-task-view=/g) ?? []).length, 3);
      const buttons = markup.match(/<button[^>]*>/g) ?? [];
      assert.ok(buttons.some((btn) => btn.includes(`data-task-view="${view}"`) && btn.includes('aria-pressed="true"')));
      assert.ok(buttons.some((btn) => btn.includes(`data-task-tab="${tab}"`) && btn.includes('aria-selected="true"')));
      assert.deepEqual(
        [...markup.matchAll(/data-task-tab="(\w+)"/g)].map((match) => match[1]),
        tabs,
      );
      assert.equal(markup.includes(">23</span>"), view === "progress");
    }
  }
});
