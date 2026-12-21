# SAFEGUARD operations

## 1. Startup

Docker (recommended):

```bash
cp .env.example .env          # set POSTGRES_PASSWORD and SAFEGUARD_RUNNER_TOKEN; optionally an LLM key
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose up -d
docker compose logs safeguard | grep "Setup token"
```

The `--profile build-only` build is required: `safeguard-worker` and `safeguard-egress-proxy` are
build-only services the runner instantiates per task, and a plain `docker compose up -d --build`
skips them (the first task then fails with `No such image: safeguard-egress-proxy:local`, #900).

Tasks use a per-task, scope-enforcing egress proxy. The shared proxy-pool router
is optional: enable `COMPOSE_PROFILES=egress-router` and both
`SAFEGUARD_EGRESS_ROUTER_URL` settings shown in `.env.example`, then build and
start the active services with `docker compose build` and `docker compose up -d`.
Keep these settings for later updates. The per-task proxy still enforces scope
and does not fall back to a direct connection when a configured upstream fails.

Open `http://localhost:8787`. The first visit to `/setup` asks for the one-time setup
token printed at startup (`[auth] no admin password is set. Setup token for the /setup
page: ...` in `server/auth.go`).

From source (no embedded UI):

```bash
go run ./cmd/safeguard                       # backend only, 127.0.0.1:8787
cd web && npm run dev                    # UI on :5173, /api proxied to the backend
# or: ./dev.sh                           # both, plus the traffic proxy on :8788
```

The process prints one `[config] snapshot {...}` line at startup. It is the authoritative
record of the effective configuration: config path, DSN source and **redacted** DSN,
data/skill/key directories, listen address, proxy, noise profile, untrusted-output
boundary and trusted proxies. No password or token value is ever logged there.

## 2. Configuration precedence

| Setting | Resolution order | Code |
| --- | --- | --- |
| Config file | `SAFEGUARD_CONFIG` → `./config.json` → `config.json` next to the binary | `config.Path` |
| PostgreSQL DSN | `SAFEGUARD_PG_DSN` → `SAFEGUARD_PG_HOST` / `SAFEGUARD_PG_PORT` / `SAFEGUARD_PG_USER` / `SAFEGUARD_PG_PASSWORD` / `SAFEGUARD_PG_DBNAME` / `SAFEGUARD_PG_SSLMODE` → `database.dsn` → assembled `host/port/user/password/dbname` | `config.PostgresDSN` |
| Skill directory | `SAFEGUARD_SKILL_DIR` → `skill_dir` → `<binary dir>/skills` | `config.SkillDir` |
| JWT / secret key directory | `SAFEGUARD_JWT_KEY_DIR` → `<binary dir>` (never the browsable data dir) | `config.KeyDir` |
| Secret encryption key | `SAFEGUARD_SECRET_KEY` → `<key dir>/secret.key` → newly generated key file | `db.InitSecrets` |
| Noise profile | `SAFEGUARD_NOISE_PROFILE` (`off` default; `quiet`, `balanced`, `aggressive`), also settable in UI | `egress.ProfileFromEnv` |
| Untrusted-output boundary | on by default; `SAFEGUARD_UNTRUSTED_BOUNDARY=0\|false\|off\|no` disables it | `agent/untrusted_boundary.go` |
| Trusted proxies for login rate limit | `SAFEGUARD_TRUSTED_PROXIES` (comma-separated IPs/CIDRs; empty trusts none) | `server.ParseTrustedProxies` |
| Destination user agent | `SAFEGUARD_TARGET_USER_AGENT` (applied by non-`off` noise profiles) | `egress.ProfileByName` |
| Budgets | `SAFEGUARD_TASK_BUDGET_TOKENS` / `_TURNS`, `SAFEGUARD_INTENT_BUDGET_TOKENS` / `_TURNS` | `agent/budget.go` |
| Live model judge tests | `SAFEGUARD_REVIEW_LIVE_CONFIG` (opt-in) | `server/intercept_live_test.go`, `server/intercept_closed_live_test.go`, `server/custom_scope_live_test.go` |

Agent profiles, providers, notifications and other runtime settings live in the database
and are edited in **System → LLM / Settings / Notify**, not in `config.json`.

Tool model review and outbound scope model review are both off by default. Enable
either explicitly in **System → Intercept**; existing explicit choices are retained.
With model review off, interception rules, destination gates and manual scope
approval still apply. Unused model options cannot block tool execution, while
invalid stored options remain visible through the settings API.

### Live judge regression

Run the model tests in a clean environment without application data, database
settings or a production home directory. The server test harness can connect to
a configured test database at startup. The three model suites need no database.
They send built-in policies and synthetic examples to the configured provider.
They never execute the examples or contact the declared destinations.

Set `SAFEGUARD_REVIEW_LIVE_CONFIG` to an owner-readable private JSON file
outside the checkout. Its `judge` object takes `base_url`, `api_key`, `model`
and an optional `session_header_mode`. An unset variable skips these tests.
Each case uses one provider stream, subject to SDK transport retries and
provider billing. Treat any skipped or missing case as an incomplete run.

| Test | Cases | What must pass |
|---|---:|---|
| `TestLiveClosedReview` | 14 | All eight findings per call, evidence, the triggering finding, final action and manual timeout |
| `TestLiveScopeReview` | 14 | One exact destination, a bare JSON verdict, a reason in the requested language, ownership conflicts and untrusted instructions |
| `TestLiveContextReview` | 26 | Freeform decisions, operator policy, actual operation and supporting rule |

Run both structured suites together and verify all 28 cases. A cache hit,
fallback action or local shortcut cannot satisfy the live checks.

```sh
go test -count=1 -v -run '^TestLive(Closed|Scope)Review$' ./server
```

Run the freeform suite separately with
`go test -count=1 -v -run '^TestLiveContextReview$' ./server`.
The request checks also run offline with
`go test -count=1 -run '^Test(Synthetic(Context|Closed|Scope)Review|ReviewSessionIsolation)' ./server`.
With an isolated disposable PostgreSQL database, `TestScopeReviewOperatorBoundary`
checks that an allow recommendation leaves the entry pending with no DNS
lookup or connection. Its positive control uses a fake resolver and dialer.

For [OpenCode Go](https://opencode.ai/docs/console/go/), use
`https://opencode.ai/inference/go/openai/v1` with `session_header_mode` set to
`auto` and a model available on that plan. This enables the required
`x-opencode-session` header through the existing endpoint policy. Leaving the
mode unset or choosing `off` keeps automatic headers disabled. This test
configuration is independent of stored application profiles.

Closed review sends a custom operator policy only when complete. A policy over
8,000 characters and a model approval contradicting a literal removal in an
edit require manual confirmation and deny on timeout. A custom policy always
disables the routine workspace shortcut. Scope review routes incomplete text
to manual review before consulting a provider or cache. Limits in Unicode
code points are 160 for task name, 800 for goal, 400 for description and
500 for the declaration reason. A scope failure policy is identified by
`model_fallback` and `fail_action`. Only an operator can grant durable access.

## 3. Backup and restore

```bash
scripts/backup.sh                       # database dump only, 14 rotations
scripts/backup.sh --with-data --keep 30 # also archive the data/ bind mount
```

The dump runs inside the `postgres` compose service, so no host `psql` is needed. Restore into an empty database:

```bash
gunzip -c backups/safeguard-db-<ts>.sql.gz | docker compose exec -T postgres \
  sh -c 'exec psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"'
```

Back up the key directory as well: without it, JWTs cannot be verified and sealed
secrets cannot be decrypted. Keep it outside the database backup but under the same
access controls.

Schema migrations are forward-only (`db/migrations/`, rules in `db/db.go`): there are
no down migrations. An older binary refuses to start against a database that has a
migration it does not ship. To roll back an upgrade, take a dump before upgrading,
then restore that dump into an empty database and start the previous release.

When rehearsing a restore with v0.7.0, keep the SAFEGUARD server stopped if the restored
tasks and integrations must stay idle. This release has no read-only console mode.
During startup the server starts the scheduler, restores eligible tasks,
and starts tool discovery for enabled MCP servers with an empty tool cache.
To verify saved records without starting this work, inspect the restored PostgreSQL
copy in a read-only transaction.

## 4. Key rotation

- **`jwt.key`** — signing key for the 7-day HS256 session tokens. Replacing it
  invalidates every existing session; all users must log in again. Existing key files
  are never overwritten by startup (`loadOrCreateJWTKey`).
- **`secret.key`** (or `SAFEGUARD_SECRET_KEY`) — AES-256-GCM key for API keys, MCP env,
  task credentials and captured auth headers. Startup never overwrites an existing key.
  If it changes, values sealed under the old key cannot be decrypted (the code returns
  an error rather than leaking ciphertext as plaintext). Re-enter those secrets in the
  UI, or keep the previous key available until the migration is complete.

Plan a short maintenance window for either rotation.

## 5. Diagnostics and local verification

- `GET /api/health` — liveness, build version and provider health.
- `GET /api/logs`, `GET /api/logs/stream` — live backend log sink; the UI shows it under
  **System → Logs**. The startup snapshot line is here too.
- `scripts/verify.sh` — reproduces the CI checks locally (gofmt, build, vet, tests,
  web type-check and unit tests, shellcheck, python checks). `--full` adds `-race` and
  the web static build; `--go-only` / `--web-only` narrow the run.
- `./scripts/backup.sh --help` — backup options.

When Postgres is not configured, database-dependent tests skip themselves; that is
expected. Set `SAFEGUARD_PG_DSN` to run them. CI uses `go test -p 1 ./...` because test
packages share a Postgres service and use suffixed per-package databases
(`SuffixTestDatabase`).

## Rotating `jwt.key` and `secret.key`

Run `scripts/rotate-secrets.sh` whenever key material may have been exposed (for
example after running unisolated or after an incident):

```bash
# With PostgreSQL (re-encrypts all enc:v1:* rows and bumps auth.password_version atomically):
SAFEGUARD_PG_DSN="$SAFEGUARD_PG_DSN" scripts/rotate-secrets.sh --key-dir ./keys

# Inside Docker Compose:
docker compose exec safeguard /app/scripts/rotate-secrets.sh --key-dir /app/keys --dsn "$SAFEGUARD_PG_DSN" --safeguard-bin /app/safeguard
docker compose restart safeguard
```

What the script does:
1. Tightens `--key-dir` to `0700` and stages new `jwt.key` and `secret.key` files
   in the same directory with `umask 077` (`0600`).
2. Re-encrypts every sealed column and secret setting in PostgreSQL from the old
   `secret.key` to the new `secret.key` and increments `auth.password_version`
   inside a single database transaction **before** moving `secret.key` into place.
   If the database transaction fails, neither key file changes.
3. Atomically replaces `secret.key` and `jwt.key` via `mv` and `fsync`s the directory.
4. Invalidates all existing JWT sessions (both by replacing `jwt.key` and by
   incrementing `auth.password_version`). Restart SAFEGUARD immediately afterwards so
   the running server loads the new keys.
