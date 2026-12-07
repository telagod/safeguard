#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, "..");
const outPath = join(repoRoot, "crates/safeguard-server/src/console.html");

const cssFiles = [
  "css/tokens.css",
  "css/layout.css",
  "css/components.css",
];

const jsFiles = [
  "js/api.js",
  "js/ui.js",
  "js/graph.js",
  "js/views/outcomes.js",
  "js/views/missions.js",
  "js/views/surface.js",
  "js/views/platform.js",
  "js/app.js",
];

for (const rel of jsFiles) {
  execFileSync("node", ["--check", join(here, rel)], { stdio: "inherit" });
}

const compactLines = (src) =>
  src
    .split(/\r?\n/)
    .map((l) => l.trimStart())
    .filter((l) => l.length > 0)
    .join("\n");

const cssBundle = compactLines(
  cssFiles.map((rel) => readFileSync(join(here, rel), "utf8")).join("\n")
);

const jsRaw = jsFiles
  .map((rel) => compactLines(readFileSync(join(here, rel), "utf8")))
  .join("\n");
const jsBundle = `(() => {\n"use strict";\n${jsRaw}\n})();`;

execFileSync("node", ["--input-type=commonjs", "--check"], {
  input: jsBundle,
  stdio: ["pipe", "inherit", "inherit"],
});

const template = readFileSync(join(here, "index.html"), "utf8");
const html = compactLines(template)
  .replace("<!-- BUILD:CSS -->", `<style>\n${cssBundle}\n</style>`)
  .replace("<!-- BUILD:JS -->", `<script>\n${jsBundle}\n</script>`);

mkdirSync(dirname(outPath), { recursive: true });
writeFileSync(outPath, html, "utf8");

const rawBytes = Buffer.byteLength(html, "utf8");
const gzBytes = gzipSync(html, { level: 9 }).length;
console.log(
  `Built ${outPath} (${(rawBytes / 1024).toFixed(1)} KiB raw, ${(gzBytes / 1024).toFixed(1)} KiB gzip)`
);
