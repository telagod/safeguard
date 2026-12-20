// Narrow parsed JSON before reading named fields. Arrays and null are not records.
export function isJsonObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}
