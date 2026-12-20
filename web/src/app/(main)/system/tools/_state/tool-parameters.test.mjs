import { applyParameterRows, parameterRows } from "./tool-parameters.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("parameter rows preserve false, zero and nested metadata without mutating the source", () => {
  const schema = {
    required: ["count"],
    properties: {
      count: { type: "integer", description: "Count", default: 0, minimum: 0 },
      rows: {
        type: "array",
        items: {
          required: ["visible"],
          properties: { visible: { type: "boolean", default: false, title: "Visible" } },
        },
      },
    },
  };
  const before = structuredClone(schema);
  const rows = parameterRows(schema);
  assert.deepEqual(
    rows.map(({ name, parentKey, required, defaultStr }) => [name, parentKey, required, defaultStr]),
    [
      ["count", undefined, true, "0"],
      ["rows", undefined, false, ""],
      ["visible", "rows", true, "false"],
    ],
  );
  rows[2].description = "Visibility";
  const edited = applyParameterRows(schema, rows);
  assert.equal(edited.properties.count.default, 0);
  assert.equal(edited.properties.count.minimum, 0);
  assert.deepEqual(edited.properties.rows.items.properties.visible, {
    type: "boolean",
    default: false,
    title: "Visible",
    description: "Visibility",
  });
  assert.deepEqual(schema, before);
});

test("invalid parameter metadata cannot be mistaken for an empty form", () => {
  assert.deepEqual(parameterRows({}), []);
  for (const invalid of [
    undefined,
    null,
    false,
    42,
    [],
    "metadata",
    { required: "count" },
    { required: [12] },
    { properties: [] },
    { properties: { count: "not an object" } },
    { properties: { list: { type: "array", items: { properties: { sub: null } } } } },
  ]) {
    assert.equal(parameterRows(invalid), null);
  }
});

test("stale rows cannot add fields or edit the wrong group", () => {
  const schema = { properties: { title: { type: "string", default: "draft" } } };
  const [row] = parameterRows(schema);
  assert.equal(applyParameterRows(schema, [{ ...row, name: "missing" }]), null);
  assert.equal(applyParameterRows(schema, [{ ...row, parentKey: "missing" }]), null);
  const cleared = applyParameterRows(schema, [{ ...row, defaultStr: "" }]);
  assert.equal(Object.hasOwn(cleared.properties.title, "default"), false);
  assert.equal(schema.properties.title.default, "draft");
});
