# CLI — Current

## Now (2026-12-14) — Phase 1 onboarding, --dry-run, and help fixes

`key_cmd.go` defaults `--role` to `"api"` (with `--duration 8760h`); `sync_schema.go`, `sync_content.go`, and `sync_functions.go` skip interactive `survey` prompts in `--dry-run` mode so non-TTY runs exit 0; `cloud_cmd.go` sets `Hidden: true` on `backup` and `restore`; `README.md` drops unshipped `tenant`/`client` lines and dead `.knowledge` link. `go test -count=1 ./...` and macOS binary build/help check pass; `install.sh` retry+redirect fallback exercised. Note pre-existing uncommitted `sync_apply.go`/`sync_schema.go` WIP in tree. Ask before commit/tag/push/`./command.sh save`.

## Now (2026-11-09) — plugin push version first

Interactive `apito plugin` → push shows `Version` with the next patch filled in (`0.1.0` → `0.1.1`). Enter keeps it. A newer `major.minor.patch` replaces it. The commit message is next. That version is written to `config.yml` and `sdk.Init`, then committed, tagged, and pushed. `plugin push -m` still bumps by patch, `--minor`, or `--major`. Local `./cli` needs `go build -o cli .`. Uncommitted. Ask before `./command.sh save`.

## Now (2026-11-06) — unsigned upload warning

A refused multipart upload prints that hosted Apito keeps `PLUGIN_ALLOW_LOCAL_UPLOAD` off. The CLI does not turn the flag on. Local `./cli` was rebuilt. The warning and the deploy confirmation fix are uncommitted and untagged. Ask before `./command.sh save`.

## Now (2026-11-01) — plugin project enable

`apito plugin activate`, `deactivate`, and `upsert` call `upsertPlugin` for `--project`. `plugin update` posts `/system/plugin/:id/update`. `go run . plugin activate hc-eps-payment-plugin --account local --project suchok_wb8ed` succeeded. Catalog update of that id returned `PLUGIN_NOT_FOUND`. Rebuild `./cli` before using the installed binary. Uncommitted. Ask before `./command.sh save`.

## Now (2026-10-29) — CLI v0.5.7

Commit `c87c3f9` on `main`, tag **v0.5.7**, pushed. GitHub release succeeded.
`apito mcp serve` only bridges stdio to the engine HTTP endpoint. It does
not start `apito-mcp`. `studio.nginx.conf` forwards `$http_host` and
`X-Forwarded-Port`. The next `apito start` from this binary writes that
config. Studio image `v0.1.14` already contains the same nginx change. Ask
before `./command.sh save`.

## Now (2026-10-27) — CLI v0.5.2

Commit `40d170a` on `main`, local tag **v0.5.2**, not pushed. `apito start` checks GHCR, asks before replacing a pin, mounts nginx so the engine keeps port 5055, and asks before taking a busy 4055 or 5055. Live test with `/tmp/apito-v052` restarted `ghcr.io/apito-io/studio:v0.1.8` because that tag is the newest published Studio image. Console and engine returned 200. `/admin` returned 404, which the ready check accepts. `studio_version` stayed `v0.1.8`. Telemetry prompt was declined. Ask before push or `./command.sh save`.

## Now (2026-10-25) — Studio nginx no longer takes the engine port

`apito start` mounts `studio.nginx.conf` over the image nginx config. Nginx listens on 4055 and proxies to the engine on 5055. A rebuilt `./cli start` against `ghcr.io/apito-io/studio:v0.1.8` answered console 200, `/admin` 404 from the engine, and engine 200. Container listeners were nginx `0.0.0.0:4055` and the engine `:::5055`. No `address already in use`. The published image itself still has nginx on 5055; the mount covers that. Uncommitted. Ask before `./command.sh save`.

## Now (2026-10-25) — Studio start checks ports, then pings

`apito start` checks host ports 4055 and 5055 before it replaces the container. A busy port names the container or process and asks to stop it, kill it, or skip. Skip does not start Studio. After the container starts, it pings `http://localhost:4055`, `http://localhost:4055/admin`, and `http://localhost:5055`, and prints those URLs only when they answer. Focused port tests passed. The published `ghcr.io/apito-io/studio:v0.1.8` image still has nginx on 5055 proxying to 5051, so a fresh container fails the ping: the engine also binds 5055 and exits with `address already in use`. The local `studio-oss` nginx and Dockerfile already move nginx to 4055 and the engine to 5055, but that change is uncommitted and is not in the published image. Uncommitted. Ask before `./command.sh save`.

## Now (2026-10-24) — Studio image upgrade check

`apito start` now checks public GHCR Studio tags on every run. Empty/`latest` config continues tracking `latest`; pinned tags such as `local` prompt before upgrading to the newest semver tag. The prompt shows the current image version: a release tag as-is, or the pin plus its build date when the pin is not a release. Confirmed upgrades pull first, persist `studio_version`, and start the new image. Declining, registry errors, and failed upgrade pulls keep the current cached image when available. A rebuilt `./cli start` offered `local → v0.1.7` on the binary from before that current-version line and was not answered. `~/.apito/config.yml` still has `studio_version: local`. The local image was built 2026-10-12 and has no release label. `go test ./...` passed. `go vet ./...` still reports pre-existing unreachable code in `stop.go`. Uncommitted. Ask before `./command.sh save`.

## Now (2026-10-19) — CLI v0.5.0

Tagged **v0.5.0**. `apito login` stores a `cli_login` token that reads the project list and published schema. `apito types` generates from that schema. `cli_sync` remains the explicit sync preset. Needs an engine that mints `cli_login` and allows pure introspection with `schema.read`.

## Now (2026-10-18) — Cloud HTTP MCP URL

`apito mcp config --transport http` for a Cloud account prints `https://api.apito.io/mcp`. The token URL is `https://api.apito.io/oauth/token`. Uncommitted. Ask before `./command.sh save`.

## Now (2026-10-18) — README copy only

The README lists SQLite, PostgreSQL, MySQL, MariaDB, and MongoDB, with DynamoDB, Oracle, and Cassandra coming soon. Local URLs are console `4055` and engine `5055`. The license line is Apache-2.0 for the CLI and AGPL-3.0 for engine, console, and Studio. No CLI code changed. Uncommitted. Leave `.memory` out of the public commit. Ask before `./command.sh save`.

## Now (2026-10-13) — HTTP MCP is opt-in

`apito mcp config --transport http` prints `{ "type": "http", "url": "…" }` with no token. The host picks Cloud, local `http://localhost:4055/mcp`, or the custom origin. `apito mcp serve --transport http` exchanges the stored `apt_` grant for `mct_` and forwards Content-Length frames. Default serve still requires Node. `APITO_MCP_RUNTIME=node` forces that runtime. `go test` covered endpoint resolution, token-free config, the bridge, and the existing stdio edition test. Uncommitted. Ask before `./command.sh save`.

## Now (2026-10-13) — remote MCP URL/OAuth plan

The next MCP mode is token-free HTTP configuration: clients receive an Apito URL and complete OAuth authorization-code + PKCE in the browser. Cloud defaults to `https://mcp.apito.io/mcp`; local Studio is `http://localhost:4055/mcp`; custom uses the supplied Apito-compatible host. `kind` is optional context and defaults to Cloud.

This must preserve `apito mcp connect`, `mcp serve`, and stdio configs while reusing the existing `mcp_assistant` approval/mint flow. Multiple HTTP connections use distinct `mcpServers` names mapped from named CLI accounts; standard URLs remain clean and `kind` is inferred from the endpoint. The final `mcp serve` path will be a Go stdio-to-HTTP bridge to the engine; the Node bundle remains a temporary rollback path. Remote OAuth credentials remain resource-bound and separate from the stdio `mcp_accounts` store. No CLI implementation was started in this planning pass. Do not `./command.sh save` until asked.

## Now (2026-10-13) — MCP connect

- `apito mcp connect` approves Local, Cloud, or Custom in the browser and stores an `mcp_assistant` token apart from the CLI token. Local uses engine `5055` and console `4055`.
- `apito mcp update` downloads the versioned `server.mjs` bundle into `~/.apito/mcp` after a SHA-256 check. `apito mcp serve` uses that cache and Node.js, and it does not refresh on every start.
- Generated MCP config launches `apito mcp serve` and contains no token. Serve fails closed without an explicit project. Removing the local credential does not revoke the server token.
- The release workflow is in `apito-mcp/.github/workflows/mcp-runtime.yml`. No runtime archive is published until that tag workflow runs.
- Engine controller tests, `go test ./...` in the CLI, the stdio bundle smoke test, and the docs above are updated. Not committed. Do not `./command.sh save` until asked.

## Now (2026-10-12) — unified CLI contract

- One Apache binary. `apt_` tokens stay in `~/.apito/credentials.yml` (mode `0600`). `config.yml` keeps a reference.
- `apito login` asks for Local, Cloud, or Custom. Local calls the engine on `http://localhost:5055`, then opens the console at `http://localhost:4055/cli`. Cloud opens the console URL from `https://api.apito.io`. Custom asks for a URL and an `apt_` token. There is no `apito account add`.
- Project, key, MCP, gen/types, tenant, client, backup, and restore are registered. Self-hosted servers fail closed on tenant, client, backup, and restore. Restore reports that it is not enabled while the host gate is off.
- Contract: `.knowledge/features/cli-contract.md`. README and architecture notes match that contract.
- `go test ./...` passed, including the fake-server matrix. Not tagged. Ask before commit and `./command.sh save`.

## Now (2026-10-12) — unified commands

- One binary. Tokens live in `~/.apito/credentials.yml` (mode `0600`), not in `config.yml`.
- `apito login` is a browser device flow for Cloud and a prompted `apt_` token for a local URL.
- `apito project`, `key project`, `mcp`, `gen` / `types`, `tenant`, `client`, `backup`, and `restore` are registered. Cloud-only commands error with the capability sentence when the server does not offer them.

## Now (2026-10-11) — Fair Source copy

- Dump catalog confirm word is `tenants`, not `pro_tenants`.
- Sync messages say a schema change is staged as a draft until the console publishes.
- README documents local-to-Cloud sync and the GHCR images. License section stays Apache 2.0. `go build` succeeded. Not tagged. Ask before `./command.sh save`.

## Now (2026-10-11)

- **`apito sync` v0.4.17** — cardinality changes stage through the engine relation migration. Needs engine **v2.5.0** or newer. Sync still does not publish.
- **`apito dump` v0.4.16** — `schema_hash_version` gate. Needs engine **≥v2.4.40**.
- `handover.go` is local only and is not in the tag.

## Last Updated
2026-11-09
