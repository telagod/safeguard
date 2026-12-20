import { isJsonObject } from "@/lib/json-object";

import type { ParamRow } from "./tool-editor.reducer";

type Fields = Record<string, unknown>;

// A malformed group must not turn into an editable, empty parameter list.
function parameterGroup(value: unknown) {
  if (!isJsonObject(value)) return null;
  const properties = value.properties ?? {};
  const required = value.required ?? [];
  if (!isJsonObject(properties) || !Array.isArray(required) || !required.every((name) => typeof name === "string")) {
    return null;
  }
  return { properties, required: new Set<string>(required) };
}

function parameterRow(name: string, field: Fields, required: boolean): ParamRow {
  const type = String(field.type ?? "");
  return {
    name,
    type,
    required,
    description: String(field.description ?? ""),
    defaultStr: String(field.default ?? ""),
    scalar: ["string", "integer", "number", "boolean"].includes(type),
  };
}

export function parameterRows(schema: unknown): ParamRow[] | null {
  const group = parameterGroup(schema);
  if (!group) return null;
  const rows: ParamRow[] = [];
  for (const [name, field] of Object.entries(group.properties)) {
    if (!isJsonObject(field)) return null;
    const row = parameterRow(name, field, group.required.has(name));
    rows.push(row);
    if (row.type !== "array" || !isJsonObject(field.items)) continue;
    const children = parameterGroup(field.items);
    if (!children) return null;
    for (const [subName, child] of Object.entries(children.properties)) {
      if (!isJsonObject(child)) return null;
      rows.push({ ...parameterRow(subName, child, children.required.has(subName)), parentKey: name });
    }
  }
  return rows;
}

// coerceDefault turns the edited default string back into a typed JSON value, or
// undefined to drop the "default" key entirely.
function coerceDefault(type: string, raw: string): unknown {
  const s = raw.trim();
  if (s === "") return undefined;
  if (type === "integer" || type === "number") {
    const n = Number(s);
    return Number.isNaN(n) ? undefined : n;
  }
  if (type === "boolean") return s === "true";
  return raw;
}

// Look up only existing fields in the cloned schema. A stale row must not
// silently add a field or overwrite an unrelated nested parameter.
function fieldAt(group: unknown, name: string) {
  if (!isJsonObject(group) || !isJsonObject(group.properties) || !Object.hasOwn(group.properties, name)) return null;
  const field = group.properties[name];
  return isJsonObject(field) ? field : null;
}

export function applyParameterRows(schema: Fields, rows: readonly ParamRow[]): Fields | null {
  const next = structuredClone(schema);
  for (const row of rows) {
    const group = row.parentKey === undefined ? next : fieldAt(next, row.parentKey)?.items;
    const field = fieldAt(group, row.name);
    if (!field) return null;
    field.description = row.description;
    if (!row.scalar) continue;
    const value = coerceDefault(row.type, row.defaultStr);
    if (value === undefined) delete field.default;
    else field.default = value;
  }
  return next;
}
