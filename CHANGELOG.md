# Changelog

## v0.5.15

- When an account's access token is missing a permission a command needs, the CLI no longer just fails. It offers to grant it in the browser, check again, or exit. The browser opens the approval page with the token's current permissions plus the missing one already ticked. The CLI waits, stores the new token on the same account (the default account does not change), checks it again and continues. `apito migrate` checks both accounts before the tenant step, for example `tenants.read` on a SaaS destination. Without a terminal, or with `--yes`, it prints what is missing and `apito login <account>`.
- The approval page opens on the account's saved console URL when there is one.
- CI builds with Go 1.27.

## v0.5.10

- Removed `apito mcp serve` and the bundled Node MCP runtime. The engine serves MCP over HTTP at `<server>/mcp`; `apito mcp connect` and `apito mcp config` write a URL-only client config. Old configs that still launch `serve` get a message pointing at `apito mcp connect`. This also removes the stdio bridge that only understood `Content-Length` framing (MCP bug 20).

## v0.5.7

- `apito mcp serve` bridges stdio to the engine HTTP MCP endpoint. It does not start a separate `apito-mcp` server.
- Studio nginx forwards `$http_host` and `X-Forwarded-Port`, so the MCP token exchange resource stays `http://localhost:4055/mcp`.

## v0.5.6

- `apito sync` reads the destination access token before it writes. A CLI login token stops the sync and asks for a new login with the CLI sync preset, or a custom token that includes the missing capability. A dry run warns and still reads. `--yes` stops without a prompt.
- Schema sync drops engine-owned `system_` fields, so they are not added to the destination model.

## v0.5.5

- `apito sync` uses `--project` when it is set and does not open the project picker.
- `apito self-upgrade` stages the new binary and renames it over the running one, including the sudo path.
- `apito status` shows the local Studio container, image version, console and engine ports, which endpoints are live, and the admin email. The password stays hidden. A down or degraded Studio exits non-zero.
- `apito mcp connect` lists saved accounts and the same Local, Cloud, and Custom choices as `apito login`. The choice builds the MCP URL and prints one HTTP JSON config for Cursor, Claude, OpenAI, and VS Code. The deprecated `apito-mcp` package is not downloaded.

## v0.5.4

- Studio console env points the content explorer at `/secured/graphql`. The system explorer stays on `/system/graphql`.

## v0.5.3

- `apito create` sends `X-Use-Cookies: false` and exits non-zero when the project is not created.
- `apito sync` skips project fields this engine does not have, and the token hint appears only on 401 or 403. A missing account prints the login hint once.
- `apito mcp` uses the active account, or the only account, instead of the name `default`.
- `apito self-upgrade` writes the new binary beside the current one and renames it into place. `--yes` skips the prompt.
- `apito status` fails when the console on port 4055 is not answering.
- `apito start --db` accepts `--db-engine` and `--yes` without a terminal prompt.

## v0.5.2

- `apito start` checks public GHCR Studio tags. A pinned tag shows the current image version and asks before upgrade. Declining keeps the current image. A failed refresh uses the cached image.
- Start mounts an nginx config so the console stays on port 4055 and the engine keeps port 5055. Images through v0.1.8 otherwise bind nginx to the engine port.
- A busy 4055 or 5055 names the Docker container or process and asks to stop it, kill it, or skip.
- Anonymous CLI usage is off unless you answer yes. `DO_NOT_TRACK=1`, `APITO_TELEMETRY=0`, and `apito telemetry disable` keep it off.
