#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, "..");
const outPath = join(repoRoot, "crates/safeguard-server/src/console.html");

execFileSync("bun", ["run", "build"], { cwd: here, stdio: "inherit" });

const distHtml = join(here, "dist/index.html");
mkdirSync(dirname(outPath), { recursive: true });
copyFileSync(distHtml, outPath);

const rawBytes = Buffer.byteLength(readFileSync(outPath, "utf8"), "utf8");
const gzBytes = gzipSync(readFileSync(outPath), { level: 9 }).length;
console.log(
  `Built ${outPath} (${(rawBytes / 1024).toFixed(1)} KiB raw, ${(gzBytes / 1024).toFixed(1)} KiB gzip)`
);
