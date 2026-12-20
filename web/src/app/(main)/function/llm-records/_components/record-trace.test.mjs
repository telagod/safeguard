import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { intlLocale, t } from "@/i18n";

import { formatRecordRequest, parseRecordResponse, RecordTraceNote } from "./record-trace.tsx";
import assert from "node:assert/strict";
import test from "node:test";

const render = (fields) => renderToStaticMarkup(createElement(RecordTraceNote, fields));

test("raw request display and copy preserve the recorded text verbatim", () => {
  const raw = '  {"id":9007199254740993, "type":1, "type":2}\n';
  assert.equal(formatRecordRequest(raw, true), raw);
  assert.equal(formatRecordRequest(undefined, true), "");
  assert.equal(formatRecordRequest("partial {", false), "partial {");
  assert.equal(formatRecordRequest('{"a":1}', false), '{\n  "a": 1\n}');
});

test("legacy and malformed responses keep their text without a recording notice", () => {
  for (const body of [undefined, "", "invalid {", "data: partial\n\n", "<em>plain text</em>"]) {
    assert.deepEqual(parseRecordResponse(body), { text: body ?? "", truncated: "", repaired: "", unconfirmed: false });
  }
  for (const value of [
    null,
    "plain text",
    [{ trace_truncated: ["text"] }],
    { text: "complete", usage: { trace_repaired: ["raw_response"] } },
    { stream_unconfirmed: "true" },
    { stream_unconfirmed: 1 },
    { trace_truncated: "text", trace_repaired: { raw_request: true } },
    { trace_truncated: ["raw_request", 1, null], trace_repaired: ["text", "thinking", "http_attempts"] },
  ]) {
    const response = parseRecordResponse(JSON.stringify(value));
    assert.equal(response.text, JSON.stringify(value, null, 2));
    assert.equal(render(response), "");
  }
});

test("the recording notice lists known fields once and cannot change the call status", () => {
  const value = {
    trace_truncated: ["http_attempts", "text", "raw_response", "thinking", "text", "<em>unknown</em>"],
    trace_repaired: ["raw_response", "__proto__", "raw_request", "raw_response"],
    status: "error",
  };
  const response = parseRecordResponse(JSON.stringify(value));
  const format = new Intl.ListFormat(intlLocale);
  assert.equal(response.text, JSON.stringify(value, null, 2));
  assert.equal(
    response.truncated,
    format.format([t("the response text"), t("reasoning"), t("the raw response"), t("the HTTP attempt history")]),
  );
  assert.equal(response.repaired, format.format([t("the raw request"), t("the raw response")]));
  const html = render(response);
  assert.match(html, /role="note"/);
  assert.ok(html.includes(t("Only part of {fields} was recorded.", { fields: response.truncated })));
  assert.ok(html.includes(t("Invalid bytes in {fields} were replaced for storage.", { fields: response.repaired })));
  assert.doesNotMatch(html, /unknown|__proto__|error|<em>/);
});

test("truncation and encoding repair appear independently and render as text", () => {
  const shortened = parseRecordResponse('{"trace_truncated":["text"]}');
  const repaired = parseRecordResponse('{"trace_repaired":["raw_request"]}');
  assert.equal(shortened.repaired, "");
  assert.equal(repaired.truncated, "");
  const partialNote = t("Only part of {fields} was recorded.", { fields: t("the response text") });
  const repairNote = t("Invalid bytes in {fields} were replaced for storage.", { fields: t("the raw request") });
  assert.ok(render(shortened).includes(partialNote));
  assert.ok(render(repaired).includes(repairNote));
  assert.match(render({ truncated: "<em>synthetic</em>" }), /&lt;em&gt;synthetic&lt;\/em&gt;/);
});

test("a repaired provider error is distinguished from the call status", () => {
  const response = parseRecordResponse('{"status":"error","trace_repaired":["error","error"]}');
  assert.equal(response.truncated, "");
  assert.equal(response.repaired, t("the error message"));
  assert.ok(
    render(response).includes(t("Invalid bytes in {fields} were replaced for storage.", { fields: response.repaired })),
  );
});

test("only an explicit unconfirmed stream marker warns about possible missing output", () => {
  const response = parseRecordResponse('{"stream_unconfirmed":true,"text":"partial"}');
  assert.equal(response.unconfirmed, true);
  assert.equal(response.truncated, "");
  assert.equal(response.repaired, "");
  assert.ok(
    render(response).includes(t("The stream ended without a completion marker. The response may be incomplete.")),
  );
});
