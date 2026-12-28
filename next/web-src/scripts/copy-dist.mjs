// Copy the static export (next/web-src/out) into the Go embed directory
// (next/web/dist), replacing the previous build output.
import { cpSync, existsSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = join(root, "out");
const dest = join(root, "..", "web", "dist");

if (!existsSync(out)) {
  console.error("copy-dist: out/ not found — run with NEXT_EXPORT=1 next build");
  process.exit(1);
}
rmSync(dest, { recursive: true, force: true });
cpSync(out, dest, { recursive: true });
console.log(`copy-dist: ${out} -> ${dest}`);
