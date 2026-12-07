---
type: feature
title: Apito Sync
description: Schema, functions, and content synchronization between configured accounts and projects
resource: sync.go
tags: [cli, sync, schema, functions, graphql]
timestamp: 2026-07-16T00:00:00Z
---

# Apito Sync

## Purpose

`apito sync` copies **schema** (models, fields, relations), **functions** (Logic function draft source + metadata), or **content** (model rows) between two configured accounts/projects using system GraphQL and access tokens. When the server supports schema staging, schema applies as **drafts** — publish from Console. **CLI never publishes schema.**

## Flows

- **Setup**: `apito account create` → server URL + cloud sync key per account.
- **Run**: interactive order is **FROM account → FROM project → TO account → TO project**, then sync type (`schema` → `functions` → `content`). Flags: `--from` / `--to` / `--type`.
- Project picker lists all `listProjects` memberships; after pick, sync validates the token can resolve that project via `currentProject`.
- **Schema path**: introspect → diff (`sync_diff.go`) → plan → apply (`sync_apply.go`, merge helpers).
- **Filesystem schema** (`--from filesystem --type schema --dir <blueprint>`): load portable `schema.json` (+ optional `config.yml`), reject secrets, sanitize engine-owned fields, reuse the same diff/apply/draft staging path. Export with `--to filesystem`.
- **Functions path**: `projectFunctionsInfo` (incl. `active_revision_hash`) → diff by name (`sync_function_diff.go`: add/update/deploy) → multiselect → upsert and/or `deployFunctionToProject`. Orchestration in `sync_functions.go`.
- **Content path**: model selection → paginated copy with relation awareness (`sync_content.go`). Content is **not** supported from filesystem — use an SDK seed script after Console publish.
- **Dry run**: `--dry-run` shows plan; `--yes` skips confirmations.
- **Apply guards (schema)**: right before sending, sync re-reads `schemaVersioningStatus`; if the destination draft moved since planning (changeset ID or pending-op count) it aborts with nothing sent. During apply, an `add_field` failing with "already exists in draft" triggers a draft read (`schemaPreview`); if that exact field path is in the draft, another client is staging into the same draft and the run **stops** (no further changes sent). Ctrl-C stops after the change in flight (second Ctrl-C exits 130). Every interrupted run prints a summary with each unsent change as `not attempted` (relations are sent last, so they're named explicitly), warns not to publish, and returns an error. After a clean run, foreign ops in the draft (pending ops grew by more than this run staged) trigger a warning.

## Filesystem schema (Blueprints)

```bash
apito sync --from filesystem --to <account> --type schema --dir ./blueprints/newspaper-cms --dry-run
apito sync --from filesystem --to <account> --type schema --dir ./blueprints/newspaper-cms --yes
```

Layout:

```text
{dir}/
  schema.json   # { "models": [...] } OR { "id","name","schema":{"models":[...]} }
  config.yml    # optional: name, project_type, tenant_model, per_tenant_separate_database
```

**Rejected** in portable Blueprints: `tokens`, `api_keys`, `project_secret_key`, org IDs, database credentials, and similar secret/credential keys.

**Sanitized** before sync: `system_*` fields, repeated-row `_id` leaves.

**Profile check:** when `config.yml` is present, `project_type` (+ per-tenant DB flag) must match the destination project profile (`general` / `saas-shared` / `saas-per-tenant`).

Default dir when `--dir` omitted: `~/.apito/temp/schema`.

## Functions sync

Reuses the shipped engine lifecycle GraphQL (no new ops). Transfers **draft source + metadata**; the destination engine mints its own callable secret and creates a new revision in its own artifact store when publishing — revision binaries are never copied between engines.

**Diff kinds:** add / update (draft drift) / **deploy** (draft equal but destination live `active_revision_hash` missing or ≠ `sha256(source)` while source has an `active_revision_id`).

**Apply:**

- `deploy` → `deployFunctionToProject` only (no upsert).
- `add` / `update` → upsert draft; then deploy if `--deploy` **or** the source function is published (`active_revision_id` set).
- `projectFunctionsInfo` returns `active_revision_hash` (enriched from the active revision row) so the CLI does not N+1 `listFunctionRevisions`.

Three directions:

- **Project → project** (default): both sides are remote accounts. Diff by function name (add / update / deploy / capability drift), multiselect, upsert and/or deploy. Prints the destination `active_revision_id`. **No disk / `--dir` involved** — GraphQL reads draft `source` from the system DB and upserts it to the destination system DB.
- **Project → filesystem** (`--to filesystem`): export each function to `{dir}/{name}/meta.json` + `source.ts`. Default dir: `~/.apito/temp/functions` (override with `--dir`). The REST secret is stripped unless `--include-secrets`. `active_revision_hash` may be kept as informational; `active_revision_id` is not.
- **Filesystem → project** (`--from filesystem --to prod`): scan the dir, validate meta/source (folder name must equal `meta.json.name`), upsert (+ `--deploy` or published-source auto-deploy when meta still carries a revision id — normally stripped on export).

Flags: `--dir` (optional; defaults to `~/.apito/temp/functions` for filesystem sides), `--deploy` (also publish after upsert for draft-only sources), `--include-secrets` (copy `rest_api_secret_url_key` instead of regenerating). Reserved account name is **`filesystem`** (not `local` — a configured account named `local` is a normal remote localhost engine). At least one side must be a remote account.

Function definitions are tenant-agnostic — for SaaS, pass a tenant at invoke/test time (MCP `tenant_id` / `X-Apito-Tenant-ID`), not at definition-sync time.

### Local on-disk format

```text
{dir}/
  {functionName}/
    meta.json      # name, description, capabilities, trigger_type, language,
                   # graphql_schema_type, runtime_config, request/response, env_vars
    source.ts      # draft Deno/TS source
```

## Main files

- `sync.go`, `sync_graphql.go`, `sync_schema.go`, `sync_schema_merge.go`, `sync_schema_fs.go`
- `sync_diff.go`, `sync_apply.go`, `sync_content.go`, `sync_plan.go`
- Functions: `sync_functions.go`, `sync_function_fs.go`, `sync_function_diff.go`
- Tests: `sync_apply_stop_test.go`, `sync_concurrent_e2e_test.go`, `sync_interrupt_unix_test.go`, `sync_diff_test.go`, `sync_apply_test.go`, `sync_schema_merge_test.go`, `sync_schema_fs_test.go`, `sync_select_test.go`, `sync_functions_test.go`

## Dependencies

- Engine `/system/graphql` + sync token auth
- Global [naming-engine](../../.knowledge/features/naming-engine.md)
- Engine [schema-change-versioning](../engine/.knowledge/features/schema-change-versioning.md)

## Invariants

- Validate project profiles match before apply (driver/type compatibility).
- Schema sync on pro never bypasses versioning — stages drafts, not live DDL directly.
- A cardinality change (1:1, 1:N, N:1, N:N) is staged with `previewSchemaRelationTransition` and `stageRelationTransition`, using the live edge's model and `known_as` and the engine's exact acknowledgement. Both stored relations must be present; sync does not guess a missing one. `upsertConnectionToModel` stays for new relations and same-shape direction repairs. The engine rejects a storage-changing upsert. Sync still does not publish; Console publish runs the migration. Requires engine v2.5.0 or newer.
- Use canonical naming from engine — sync merge relies on stable model/field IDs.
- **One writer per draft.** Sync plans against live + draft once; it never keeps applying after it detects another client staging into the same draft, and never applies when the draft moved between plan and apply. A partial run never exits 0 or looks complete — unsent changes are listed as `not attempted`.

## Common bugs

- Missing account or token → configure via `apito config` / account create.
- Picking a project not in token `project_ids` → clear error after select (regenerate token with that project).
- Destination with schema staging: forgetting Console publish after sync → API still on old schema.
- Content sync without schema parity → relation FK violations.
- Many fields fail with "a field with identifier … already exists in draft" on models that were just created, then the run is cut off before relations (udbhabon/Shilpo `sync-logs.log`, 2026-11-30) → a second writer (MCP agent/another sync) staged into the same draft mid-run. Now stops at the first real collision. Recovery: stop the other writer, discard the draft in Console, re-run `apito sync`.

## Tests

- `sync_apply_stop_test.go` (second-writer stop, nested false positive continues, draft-read failure continues, Ctrl-C stop + summary, draft-changed check, foreign-op count), `sync_interrupt_unix_test.go` (real SIGINT → graceful stop), `sync_concurrent_e2e_test.go` (real `runSchemaSyncFromModels` over HTTP against an in-memory fake engine: clean run, mid-run second writer, draft changed before apply, foreign ops)
- `sync_diff_test.go`, `sync_apply_test.go`, `sync_schema_merge_test.go`, `sync_schema_fs_test.go` (Blueprint parse/sanitize/secret reject + sample-blog load), `sync_functions_test.go` (diff kinds + local fs round-trip)

## Related

- Global: [introspection-codegen-pipeline](../../.knowledge/features/introspection-codegen-pipeline.md)
- [auth-and-tokens](../engine/.knowledge/features/auth-and-tokens.md)
