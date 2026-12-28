import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// English source text is the key. Check every shipped dictionary (zh-CN) and
// every literal t("...") call site in src/. Translations may lag behind new UI
// strings while a page is in development: missing entries are reported as
// warnings unless --strict is passed (used in CI / before release).
const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const localeDir = join(root, "src/i18n/locales");
const strict = process.argv.includes("--strict");
const dictionaries = readdirSync(localeDir)
  .filter((name) => name.endsWith(".json"))
  .sort()
  .map((name) => [name, JSON.parse(readFileSync(join(localeDir, name), "utf8"))]);

const files = [];
function walk(dir) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    const st = statSync(p);
    if (st.isDirectory()) walk(p);
    else if (/\.(ts|tsx)$/.test(name)) files.push(p);
  }
}
walk(join(root, "src"));

const calls = new Map();
const literalCall = /(?:^|[^\w$.])t\(\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)')/gm;
for (const file of files) {
  const src = readFileSync(file, "utf8");
  for (const m of src.matchAll(literalCall)) {
    const key = m[1] !== undefined ? JSON.parse(`"${m[1]}"`) : m[2].replace(/\\(['\\])/g, "$1");
    if (!calls.has(key)) calls.set(key, file.slice(root.length + 1));
  }
}

function placeholders(s) {
  return [...s.matchAll(/\{(\w+)\}/g)]
    .map((m) => m[1])
    .sort()
    .join(",");
}

const errors = [];
const warnings = [];
if (!dictionaries.length) errors.push("No locale dictionaries found");
for (const [name, dict] of dictionaries) {
  for (const key of calls.keys()) {
    if (!Object.hasOwn(dict, key)) {
      warnings.push(`${name}: missing ${JSON.stringify(key)} (${calls.get(key)})`);
    }
  }
  for (const [key, value] of Object.entries(dict)) {
    if (typeof value !== "string" || !value.trim()) {
      errors.push(`${name}: empty or non-string value for ${JSON.stringify(key)}`);
    } else if (placeholders(value) !== placeholders(key)) {
      errors.push(`${name}: placeholder mismatch for ${JSON.stringify(key)}`);
    }
  }
  console.log(`i18n: ${calls.size} literal keys checked against ${Object.keys(dict).length} ${name} entries`);
}
if (warnings.length) {
  console.warn(`i18n: ${warnings.length} missing zh-CN entries${strict ? "" : " (warn only; pass --strict to fail)"}`);
  if (strict) errors.push(...warnings);
}
if (errors.length) {
  console.error(errors.join("\n"));
  process.exit(1);
}
