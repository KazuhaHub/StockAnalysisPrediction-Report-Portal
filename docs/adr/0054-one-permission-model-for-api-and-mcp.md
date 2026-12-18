# ADR 0054 — One permission model for the machine API and MCP

**Status: Accepted** (owner, 2026-12-18). Revises [ADR 0050](0050-mcp-server.md) (MCP server: Q2, "machine tokens on `/mcp`")
and the token scopes of the machine API (ADR 0002) and of app bridge tokens (ADR 0003). Uses a
declared migration step (ADR 0035).

## Context

Three credential kinds each define their own idea of "what this caller may do":

| Credential | Surface | Permission today | Data it sees |
|---|---|---|---|
| Machine token (`api_tokens`) | `/api/v1` | one of `all` / `ingest` / `query` | everything, every version |
| Account token (`account_tokens`: personal and OAuth) | `/mcp` | the unit's MCP level (`off` / `read` / `account`) plus the role's permissions | exactly what the account sees in the browser |
| App bridge token (in memory) | `/api/v1` through the host page | the manifest's scopes: `query`, `ingest`, `notify`, `extension.read`, `extension.manage` | the account that opened the app |

The two surfaces have already drifted. MCP can start runs and manage scheduled runs, and `/api/v1` cannot.
`/api/v1` can ingest, update tracking and read forecasts, and MCP cannot. Every new capability has to be
designed twice. The three scopes are also too coarse: a `query` token reads forecasts as well as reports,
and an `ingest` token can delete any report.

### How others do it (read 2026-12-18)

- **Linear:** the hosted MCP server takes the same OAuth tokens and API keys as the API. Read-only is a
  scope (`read`), so "the underlying token can't reach write APIs". Members keep their existing permissions.
- **Atlassian:** the remote MCP server uses OAuth 2.1, and every action respects the user's existing
  permissions. An API token is the optional machine path.
- **GitHub:** the MCP server takes the same PATs and OAuth tokens as the REST API. Fine-grained permissions
  are named per resource (Issues, Contents, Actions…) with a `read` or `write` level.
- **Stripe:** restricted keys set None / Read / Write per resource, and "write includes read". MCP takes
  OAuth (acting as the user) or a restricted key. Stripe is moving machine access to MCP onto a dedicated
  agent key type.

The common pattern: **one credential system and one permission vocabulary, defined by the product, used by
every surface.** A user credential acts within the user's own permissions. A machine credential is a
separate kind with grants an administrator chose. The surface (REST or MCP) is only the transport.

## Decision

### 1. One scope vocabulary: resource and level

Each resource has three levels: none, `read`, `write`. `write` includes `read`, as in GitHub and Stripe. A
scope is written `resource:level`, and a grant is a space-separated set, as an OAuth `scope` parameter is.

| Resource | `read` | `write` |
|---|---|---|
| `reports` | search, get, manifest, stock timeline, symbol lookup, `now` | ingest, delete |
| `tracking` | list tracking items | update a tracking item |
| `predictions` | read a report's forecast and the forecast list | — |
| `runs` | list run targets, list one's own runs, read a run | start and cancel a run |
| `schedules` | list and read scheduled runs | create, update, enable or disable, run now, delete |
| `notifications` | — | publish a notification (apps only) |
| `extensions` | read principals | send extension requests |

The registry is one Go table (`internal/app/scopes.go`). Every `/api/v1` route and every MCP tool names the
scope it needs in that table. A test fails if a route or a tool has none, so a new capability cannot reach
either surface ungated. A route and a tool that do the same thing call the same service function, so the
check exists in one place.

Administration (`/api/admin/*`) never becomes a scope (ADR 0050).

### 2. A credential is an identity plus a grant

**Effective permission = grant ∩ what the identity may do.** Data visibility comes from the identity alone.

- **Machine token.** Identity: the organization. Grant: the scopes an administrator ticked. Data: every
  report and every version, as today, because Dify is a trusted system acting for the organization.
  - Machine tokens cannot hold `runs:write` or `schedules:*`. A run needs an account: its quota, its
    unit's priority, its notifications and its "started by". Allowing them needs a service-account
    identity, which is out of scope here.
  - `notifications` and `extensions` stay app-only.
- **Account token** (personal or OAuth). Identity: the account. Grant: the scopes chosen when the token was
  created or the OAuth consent was given. The effective set is the grant ∩ the role's permissions
  (`run_batch` for `runs:write` and `schedules:*`, and the Scheduled tasks app open for `schedules:*`) ∩
  the unit's level. Data: exactly what the account reads in the browser, resolved on every request
  (ADR 0046).
  - The unit's level keeps its three values (`off` / `read` / `account`), and there is one per surface: `mcp_access`
    governs `/mcp` and `api_access` governs `/api/v1` (see "Separate switches"):
    - `off`: no account token works on that surface;
    - `read`: only `:read` scopes;
    - `account`: whatever the role allows.
- **App bridge token.** Identity: the account that opened the app. Grant: the manifest's scopes. Manifests
  may use the new names. The old names are accepted as aliases, so no published app breaks:
  - `query` → `reports:read tracking:read predictions:read`
  - `ingest` → `reports:write tracking:write`
  - `notify` → `notifications:write`
  - `extension.read` → `extensions:read`
  - `extension.manage` → `extensions:write`

  Because write includes read, a manifest that declares `extension.manage` alone also holds
  `extensions:read`. That is accepted: the manage scope is administrator-only, and an administrator who may
  manage an extension may read it.

  A restricted (external) account keeps the read scopes of an app it opens. The token names the account and
  the bridge sends no cookie, so every read answers under that account's own scope; nothing outside its unit
  is visible. Before this ADR the token carried no account, and those scopes were withheld instead.
- **Browser session cookie on `/api/v1`.** Unchanged: the account's full non-administrative permissions.

### 3a. Separate switches

The two surfaces share one vocabulary, one token store and one audit trail, but they are separate products and
an administrator turns each on on its own. (An earlier draft gated both with one switch and one unit level,
"API and MCP access"; that made it impossible to offer the assistant without also handing out scripted access,
or the reverse.)

- **Portal switches**, both in `meta`, both off by default: `mcp_enabled` for `/mcp` and `api_enabled` for account
  tokens on `/api/v1`. With a switch off, `/mcp` answers 404; an account token on `/api/v1` is refused with 403
  `access_off`. Machine tokens are not an account's access and answer to neither switch.
- **Unit levels:** `user_groups.mcp_access` and `user_groups.api_access`. Same values, same strict reading (a
  stored value outside the set is `off`), same inheritance (NULL inherits from the nearest unit that sets one;
  the root default is `off`). The lifetime bound and the allowed sign-in methods stay shared: they describe a
  credential, not a surface.
- **Token surfaces:** `account_tokens.surfaces` holds `mcp`, `api` or `mcp,api`. NULL means `mcp` only, which is
  what every token was before this ADR, so no existing token changes behaviour. An OAuth grant is always `mcp`
  only; the store refuses to write anything else and the reader ignores any other stored value. A personal token
  is created with `surfaces` (default `["mcp"]`); the account must be above `off` on every surface it names, and
  the lowest of their levels caps the token's own level and its grant. A token used on a surface it does not
  carry is refused with 403 `surface_not_allowed` (on `/api/v1`; `/mcp` gives the same code with its
  `WWW-Authenticate` challenge).
- **Effective grant** for an account token on `/api/v1`: token grant ∩ role ∩ the unit's `api_access`, gated by the
  API switch and the token's surfaces. On `/mcp` the same with `mcp_access`, the MCP switch and the surfaces.
  Internal reports stay hidden from account tokens on `/api/v1`.
- **`/api/me`** carries `api_available` beside `mcp_available`: the API switch is on, the account's `api_access` is
  above `off`, personal tokens are an allowed sign-in method and the account is not held at the enrolment wall.
- **`GET /api/scopes`** describes each surface for the account (`account` is `/mcp`, `account.api` is `/api/v1`), so
  a form offers a token for a surface only what that surface's level allows.

### 3. Both credential kinds work on both surfaces

This reverses ADR 0050's Q2. The surface is transport; the credential decides who and what.

- An account token is accepted on `/api/v1`, scoped to the account. A personal script then sees what its
  owner sees.
- A machine token is accepted on `/mcp`. `tools/list` shows only the tools its grant covers, and reads are
  organization-wide, as on `/api/v1`. Dify's agent nodes can then use the MCP server with the same token
  they already hold.

The MCP rule "a tool the caller cannot use is absent from `tools/list`" (ADR 0050) is kept and now reads
from the registry.

### 4. `/api/v1` gains what MCP already has

These endpoints are added, each calling the service function the MCP tool already calls:

- `GET /api/v1/run-targets`, `POST /api/v1/runs`, `GET /api/v1/runs/{id}`, `POST /api/v1/runs/{id}/cancel`.
  The existing `GET /api/v1/runs` keeps its meaning (batch labels). An account's own runs are
  `GET /api/v1/runs?mine=1`.
- `GET/POST /api/v1/schedules`, `GET/PATCH/DELETE /api/v1/schedules/{id}`,
  `POST /api/v1/schedules/{id}/run`.

A run started this way records `via = api` (the column added for the run queue in migration 0033).

### 5. Existing credentials keep working unchanged

| Old | New |
|---|---|
| machine `query` | `reports:read tracking:read predictions:read` |
| machine `ingest` | `reports:write tracking:write` |
| machine `all` | `reports:write tracking:write predictions:read` |
| account token | no stored grant means "everything the unit's level and the role allow", which is today's behaviour |

The old `all` covered every machine operation, so mapping it to every machine-grantable scope changes
nothing. Machine tokens could never start runs, and still cannot.

**Write includes read, but an existing credential is never silently widened.** Mapping the old `ingest` to
`reports:write tracking:write` would, under that rule, let every existing ingest token read reports, tracking
and the clock on `/api/v1`, and list tools on `/mcp`. It could not do either before, and nobody chose to give
it that. So a machine token whose stored `scope` is still `ingest`, never granted again through the grid, keeps
its old behaviour: it ingests, deletes and updates tracking, reads nothing on `/api/v1`, and has no MCP tool.
This is decided in the one authorization entry point (the principal's scope check), not per route, so a new
route or tool cannot forget it. A token granted through the grid stores `scope = 'custom'` and has the normal
rule. The admin token list marks the limit (`legacy_write_only`) so an administrator can see which tokens
still carry it. The limit is lifted by saving a grant on the token itself (`PATCH /api/admin/tokens/{id}`
with `scopes`, which stores `scope = 'custom'`), never by creating a replacement. A rename or an expiry change
sends no `scopes` and leaves the token legacy, and rotating the secret keeps it legacy too.

## Data model (approved by the owner 2026-12-18)

Migration step **0034**, shaped like 0027 and 0033: nullable columns only, `restoreRule{olderDumpOK: true}`.

- `api_tokens.scopes TEXT NULL` holds the canonical sorted grant.
  - The step backfills it from `scope` with the table above, inside the step's transaction.
  - `scope` is kept and no longer read once `scopes` is set. A token created after this step writes
    `scope = 'custom'`, so an older binary restored over this database refuses it (fail closed) instead of
    guessing.
  - Dropping `scope` is a later baseline decision, not part of this step.
- `account_tokens.scopes TEXT NULL`. NULL means "no narrowing", which is today's behaviour, so no
  backfill. New personal tokens and OAuth grants store what was chosen.

Two more nullable TEXT columns join the same step (owner-approved 2026-12-18, while 0034 is unreleased; no new
migration id): `account_tokens.surfaces` and `user_groups.api_access`. Neither is back-filled, because NULL is the
intended meaning (mcp only; inherit, with the root `off`). The step's verification checks that all four columns are
TEXT and nullable. An older dump restores as before; the Default OU's explicit `api_access = off` is written at boot
and at the end of a restore, like the other unit defaults.

No new table. The unit's `mcp_access` column keeps its name.

## Administration

- **Machine tokens** (Settings → API tokens): creating and editing are pages of their own
  (`/manage/tokens/new`, `/manage/tokens/:id/edit`), laid out after Cloudflare's "Create API Token": a template
  step (three presets, "Notification publisher" and "Custom token"), a configure step, a review in words and, on
  create, the secret shown once with a ready-made test command. The permissions are a list of lines, each a
  resource and a level; a resource appears once. The presets, the resources a machine token can hold and the
  levels each offers come from `GET /api/scopes`, and a choice that is off says why. The three presets are "Dify
  ingest" (today's `ingest`), "Read only" (today's `query`) and "Everything". Regenerating a key stays an action
  on the list.
- **Editing a machine token:** `PATCH /api/admin/tokens/{id}` takes any of `name`, `scopes` and `expires`;
  an absent field is unchanged and `expires: ""` means never. `scopes` is validated as on create. A
  notification publisher token (`notify:<name>`) is an identity, not a grant, so only its name and expiry
  change (400 `notify_grant_fixed` otherwise). `expires` is empty or `YYYY-MM-DD` (end of that day) or
  `YYYY-MM-DD HH:MM:SS`, on create as well as edit; anything else is 400 `invalid_expires`, because expiry is
  compared as text and a value in another shape could outlive every real time. A stored expiry that is not a
  time counts as expired. The edit page sends `scopes` only when the permissions changed or, for a legacy write-only
  token, when the administrator ticks the box that grants the access shown, and sends `expires` only when it
  changed. Audited as `token.update`, with the token id as the target on every token action.
- **Regenerating a key:** `POST /api/admin/tokens/{id}/rotate` issues a new secret, shown once, and the old
  one stops at once. Name, grant, expiry and the legacy marker stay; last use starts over. The swap is
  compare-and-swap on the current secret, so of two concurrent rotations the loser gets 409 `token_changed`.
  An expired token is refused with 409 `token_expired` until its expiry is extended. A token deleted
  meanwhile is 404 and writes no audit row. Audited as `token.rotate`, never with a secret.
- **Personal tokens** (Personal settings): the same grid, offering only what the account can use now. A token is made on the
  Connect page (surface `mcp`) or the API access page (surface `api`), and either form may add the other surface; the
  list shows each token's surfaces as tags.
- **Portal and unit controls** (Settings → API and MCP access): one switch per surface, and a level per surface on each unit.
- **Defaults are the backend's.** `GET /api/scopes` carries what a credential that names no grant holds at
  each level (`account.defaults.read`, `account.defaults.account`). The personal token form and the consent
  page tick exactly that and send `scopes` only when the person changed it, so what the grid shows is what is
  issued. The read default stays the library's reads (reports, tracking, forecasts); run and schedule reads
  are a choice, never a default.
- **OAuth consent page:** lists the scopes the client asked for, in words, and the account may untick any.
  A client asking for nothing gets today's default, with only the `read` scopes ticked when the unit's
  level is `read`.
- The `x-scope` markers in `openapi.json`, and the Dify tool schemas derived from it, carry the new names.

## Tests (each must fail before the code exists)

1. Every `/api/v1` route and every MCP tool declares a registered scope; an undeclared one fails the build test.
2. A machine `query` token after migration reads reports and forecasts, and gets 403 on ingest and delete.
   A machine `ingest` token ingests and updates tracking, and gets 403 on forecast reads.
3. A machine token with `reports:read` only is refused `GET /api/v1/predictions` with 403 `insufficient_scope`.
4. A machine token on `/mcp` lists only the read tools its grant covers, never `start_run` or a schedule tool.
5. An account token on `/api/v1` sees exactly what the account sees in the browser. A report outside its
   unit is 404, as in the browser.
6. An account token whose unit level is `read` is refused every `:write` scope on both surfaces, whatever
   its grant.
7. A personal token granted `reports:read` only cannot start a run over `/api/v1` or `/mcp`, even when the
   account can.
8. An app whose manifest says `query` gets the same answers as before the change (alias table).
9. `POST /api/v1/runs` records `via = api`; the same run started over MCP records `mcp`.
10. Migration 0034 maps `all`/`ingest`/`query` as tabled above, on SQLite and Postgres. A dump from before
    the step restores. A token created after the step is refused by the pre-step code path.
11. Grids: a machine token cannot be saved with `runs:write`, and a personal token cannot be saved with a
    scope its account lacks.
12. Separate switches: an account token on `/api/v1` is refused with 403 `access_off` while the API switch or the unit's
    `api_access` is off, whatever `/mcp` allows, and the other way round. A token with NULL surfaces works on `/mcp` and is
    refused on `/api/v1` with `surface_not_allowed`. An OAuth grant never carries `api`. Machine tokens answer to neither
    switch. Step 0034 adds both new columns idempotently on SQLite and Postgres, and its verification catches a missing
    or NOT NULL column.

## Consequences

- One table decides what every credential may do on both surfaces. A new capability is one registry entry
  plus its service function, then exposed by a route, a tool or both.
- ADR 0050's "MCP is for accounts only" is withdrawn. The OU's level still gates account tokens, and
  machine tokens on `/mcp` are opt-in per token through their grant.
- Runs by machine tokens stay impossible until service accounts exist; this ADR names that as the next
  step rather than inventing a half identity.
