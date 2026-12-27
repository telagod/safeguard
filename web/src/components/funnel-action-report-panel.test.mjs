import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";
import { api } from "@/lib/api";
import { initialReportOptions, reportOptions, reportScope } from "@/lib/report-localization";

import { FunnelActionReportPanel, LocalizationChoice, ReportVersions } from "./funnel-action-report-panel.tsx";
import { PlaintextNotice } from "./plaintext-notice.tsx";
import assert from "node:assert/strict";
import test from "node:test";

const finding = { id: "7", finding_id: "81", task_id: "4", evidence_version: 3, severity: "medium" };
const noop = () => undefined;
const en = { type: "language", value: "en" };
const fr = { type: "language", value: "fr" };
const consent = { type: "localize", value: true };

test("report revisions show archive state and newest changes first without mutating the response", () => {
  const updated_at = "2026-07-01T08:00:00Z";
  const history = [
    { revision: 1, title: "First", updated_at },
    { revision: 2, title: "Second", updated_at },
  ];
  const report = { status: "archived", revision: 3, updated_at, history };
  const page = renderToStaticMarkup(createElement(ReportVersions, { report }));
  assert.ok(page.includes(t("Archived")));
  assert.ok(page.includes(t("Version history")));
  assert.ok(page.includes(`${t("Revision")} 3`));
  assert.match(page, /v2 · Second.*v1 · First/);
  assert.equal(history[0].revision, 1);
  const initial = renderToStaticMarkup(
    createElement(ReportVersions, { report: { ...report, status: "final", history: [] } }),
  );
  assert.ok(!initial.includes(t("Archived")));
  assert.ok(!initial.includes("<details"));
});

test("one explicit choice is consumed at submission and cleared on audience, language or finding changes", () => {
  assert.equal(initialReportOptions.localize, false);
  assert.equal(reportOptions(initialReportOptions, consent).localize, false);
  assert.equal(reportOptions(reportOptions(initialReportOptions, en), consent).localize, false);
  const localized = reportOptions(reportOptions(initialReportOptions, fr), consent);
  assert.equal(localized.localize, true);
  for (const event of [
    { type: "consume" },
    { type: "audience", value: "executive" },
    en,
    { type: "language", value: "vi" },
  ]) {
    assert.equal(reportOptions(localized, event).localize, false);
  }
  const key = reportScope(finding);
  for (const changed of [
    { finding_id: "82" },
    { task_id: "5" },
    { evidence_version: 4 },
    { severity: "high" },
    { verified_at: "2025-02-01" },
  ]) {
    assert.notEqual(reportScope({ ...finding, ...changed }), key);
  }
});

test("the report panel starts local, names this finding and the shared plaintext export boundary", () => {
  const page = renderToStaticMarkup(createElement(FunnelActionReportPanel, { finding, onUpdated: noop }));
  assert.ok(page.includes(t("Use the global model once for finding #{id}", { id: "81" })));
  assert.ok(page.includes(t("Generate locally")));
  assert.doesNotMatch(page, /aria-checked="true"/);
  assert.match(page, /aria-checked="false"/);
  assert.ok(
    page.includes(
      t(
        "All sessions share one administrator account. Exports may contain plaintext credentials and evidence. Store them securely and share only with authorized recipients.",
      ),
    ),
  );
  const archive = renderToStaticMarkup(createElement(PlaintextNotice, { archive: true }));
  assert.ok(
    archive.includes(
      t(
        "All sessions share one administrator account. Archives can contain plaintext credentials and history. Restrict access to archive storage and backups.",
      ),
    ),
  );
});

test("the disclosure precedes sending, includes the full-summary caveat and is associated with the checkbox", () => {
  const html = (language, localize) =>
    renderToStaticMarkup(
      createElement(LocalizationChoice, {
        fid: "81",
        language,
        localize,
        disabled: false,
        generating: false,
        notice: "",
        onConsent: noop,
        onGenerate: noop,
      }),
    );
  const page = html("fr", true);
  assert.match(page, /aria-checked="true"/);
  assert.match(page, /aria-describedby=/);
  const caveat = t(
    "Drafts may contain the full summary. Credentials and other sensitive values are sent unmasked. Leaving the page cannot recall a request.",
  );
  assert.ok(page.includes(caveat));
  assert.ok(page.indexOf(caveat) < page.indexOf(t("Send and generate once")));
  assert.ok(page.includes("CVSS"));
  assert.match(page, /whitespace-normal/);
  for (const rendered of [html("fr", false), html("en", true), html("follow", true)]) {
    assert.ok(rendered.includes(t("Generate locally")));
    assert.doesNotMatch(rendered, /aria-checked="true"/);
  }
});

test("the request never opts in implicitly or with a changing or unsupported output language", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push({ path, body: JSON.parse(init.body) });
    return Response.json({ finding_id: 81 });
  });
  for (const [language, allow, expected] of [
    [undefined, undefined, false],
    ["follow", true, false],
    ["en", true, false],
    ["xx", true, false],
    ["fr", undefined, false],
    ["fr", "true", false],
    ["fr", true, true],
  ]) {
    await api.generateActionReport(81, "blue_team", language, allow);
    const call = calls.at(-1);
    assert.match(call.path, /\/findings\/81\/action-report$/);
    assert.equal(call.body.use_llm, expected);
    assert.equal(call.body.language, language === "follow" ? undefined : language);
  }
});

test("an invalid ID cannot fall back to a global read and mixed receipts never enter the current report list", async (ctx) => {
  const stub = ctx.mock.method(globalThis, "fetch", async () =>
    Response.json({ reports: [{ finding_id: 81 }, { finding_id: 82 }], finding_id: 82 }),
  );
  for (const id of ["", 0, "not-a-number", "1/2", 9007199254740992]) {
    await assert.rejects(api.actionReports(id));
    await assert.rejects(api.generateActionReport(id, "executive", "fr", true));
  }
  assert.equal(stub.mock.callCount(), 0);
  await assert.rejects(api.actionReports("81"));
  await assert.rejects(api.generateActionReport("81", "executive", "fr", true));
  stub.mock.mockImplementation(async () => Response.json({ reports: null }));
  await assert.rejects(api.actionReports("81"));
  stub.mock.mockImplementation(async () => Response.json({ reports: [] }));
  assert.deepEqual(await api.actionReports("81"), []);
});
