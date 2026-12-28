# next/web-src — safeguard-next frontend

Trimmed fork of the main-branch Next.js UI (`web/`), statically exported into
`../web/dist` and embedded in the `safeguard-next` Go binary. Work only inside
`next/web-src/`; never edit Go code from here.

## Commands (run from next/web-src)

- `npm run dev` — dev server on :3000, `/api/*` proxied to `http://localhost:18787`
  (`SAFEGUARD_NEXT_API` overrides).
- `npm run build:static` — `NEXT_EXPORT=1 next build` then copies `out/` to `../web/dist`.
- `npm run typecheck` — `tsc --noEmit`.
- `npm run check` / `npm run check:fix` — Biome lint + format.
- `npm run test:i18n` — dictionary check for `t("...")` literal keys (`--strict` fails on gaps).
- `npm run mock -- --port 4173` — zero-dependency mock API + static server serving `out/`
  (start after a build; stateful fixtures for every endpoint).

## Conventions

- App Router, `"use client"` for all interactive pages (static export: no server actions,
  no `next/headers`, no middleware; client-side auth gate lives in `components/shell/app-shell.tsx`).
- Route pages live under `src/app/(main)/...` (inside the sidebar shell) or `src/app/(auth)/...`.
  Route params come from `useSearchParams` / `usePathname` (e.g. `/runs/detail?id=<runId>`),
  because static export cannot prerender dynamic segments.
- All API calls go through `src/lib/api.ts` (`api.*`, `http`, `ApiError`); types live in
  `src/lib/types.ts` and mirror the Go JSON tags. SSE uses `src/lib/sse.ts` (`SSEStream`,
  Authorization header, not EventSource).
- Every user-visible string is English source text wrapped in `t("...")` from `@/i18n`,
  with a Simplified Chinese entry added to `src/i18n/locales/zh-CN.json` (same `{name}`
  placeholders). Run `npm run test:i18n:strict` before finishing.
- Use the shared primitives in `src/components/ui/*` (button, card, sheet, dialog, table,
  tabs, select, switch, badge, alert, dropdown-menu, tooltip, skeleton, empty, ...) and the
  page helpers in `src/components/shell/app-shell.tsx` (`PageHeader`). No new npm packages
  without asking.
- Secrets are write-only: show `*_set` / `*_hint` / `key_hint` (e.g. `…9f2a`), never expect
  the server to return a stored key. Settings secret sentinels: omit/`__keep__` keeps the
  stored secret, `__clear__` clears it. Notify secrets come back as `__masked__:…tail` and
  are kept when echoed back unchanged.
- Verification: `npm run typecheck`, `npm run check`, `npm run test:i18n:strict`, then
  `npm run build:static`; then exercise the built pages against `npm run mock` with a
  headless browser (Chromium at `/home/telagod/.cache/ms-playwright/chromium-1260/chrome-linux64/chrome`
  via Python `playwright.sync_api` with `executable_path=...`, `args=["--no-sandbox"]`;
  log in with any password of 4+ characters) at 1440×900 and 390×844, light and dark.

<!-- BEGIN:nextjs-agent-rules -->

## This is NOT the Next.js you know

This version has breaking changes — APIs, conventions, and file structure may all differ from your training data. Read the relevant guide in `node_modules/next/dist/docs/` (resolved from this file's directory; in monorepos the `next` package may not be visible from the repo root) before writing any code. Heed deprecation notices.

This block is written and re-added by `next dev` — verify at `node_modules/next/dist/server/lib/generate-agent-files.js`. Removing it from a diff only re-creates the uncommitted change; committing it with your work keeps the tree clean.

<!-- END:nextjs-agent-rules -->

<!-- BEGIN:nextjs-agent-upgrade -->

## Next.js upgrade reminders

Upgrade reminders emitted by this project's installed Next.js CLI during `next dev` or `next build` are part of the `experimental.agentUpgrade` workflow. Follow these reminders' instructions while respecting user instructions declining upgrades.

<!-- END:nextjs-agent-upgrade -->
