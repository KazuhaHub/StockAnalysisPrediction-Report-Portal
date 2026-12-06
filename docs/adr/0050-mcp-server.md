# ADR 0050 — The portal as an MCP server

**Status: Accepted.** 2026-12-06; scope, credentials, OU governance and administration decided by the
owner that day, data model and the remaining questions delegated to this document. Builds on ADR 0002 (extension model), ADR 0022 (OU tree), ADR 0024
(report versions) and ADR 0046 (the OU policy model and its "re-resolve at use" rule). Distinct from
doc 183 section 11, Q10, which declined to relay an installed app's own MCP server; this ADR is about
the portal's own research library.

## Context

The machine API (`/api/v1/*`) is how other systems read the research library. Each client that wants
to use it as a tool needs a hand-written description of it: Dify has its own tool schemas, kept in
step with `openapi.json` by hand. The assistants readers now use (Claude Desktop and Claude Code,
Cursor, Dify's agent nodes, and others) all speak the Model Context Protocol (MCP). An MCP server
describes its own tools, so one endpoint serves every such client without a per-client schema.

Two things about today's API decide most of this design:

1. **A machine token has no reader behind it.** `api_tokens` rows carry a name and a scope
   (`all | ingest | query`), not an account. `v1CanRead` lets a token through without any OU or
   version check (`apiv1.go:458`): a `query` token reads every report, every version. That is right
   for Dify, a trusted system acting for the organization. It is wrong for a reader's personal
   assistant, which must see exactly what that reader sees in the browser, no more.
2. **A reader's access is resolved at each use** (ADR 0046): moving an account to another OU, closing
   a version grant or disabling the account takes effect on the next request, not when a credential
   expires.

So the question is not mainly the protocol, which is small, but whose identity an MCP call carries.

## Decision

### Endpoint and transport

- One endpoint, `POST /mcp`, using MCP's Streamable HTTP transport, at the protocol revision current
  when it is built. It is stateless: no session ID, no server-initiated messages. Every response is
  a single JSON body; the server never opens an SSE stream, so the gzip middleware's SSE exception
  (memory note on the v0.2.19 chat outage) does not come into play. `GET /mcp` answers 405, as the
  specification allows for a server that does not stream.
- The handler is the official Go SDK (`github.com/modelcontextprotocol/go-sdk`), not a hand-written
  JSON-RPC layer. The SDK is pinned like any other module; a protocol revision bump is a dependency
  update with its own PR.
- `/mcp` sits behind the same per-source request ceiling as `/api/v1/*` (`limits.go`).

### Scope: everything a signed-in person can do, except administration (owner decision 2026-12-06)

The rule is one sentence: **a capability a signed-in person has in the browser, outside
administration, is an MCP tool, with the same permission check, the same OU and app-access rules and
the same audit as in the browser.** Nothing under `/api/admin/*` becomes a tool (accounts, OUs,
roles, tokens, settings, webhooks, installing or configuring apps, storage cleanup, audit log).

Tools call the same service functions the browser's handlers call; they never make an HTTP request
to the portal itself, so a check cannot exist in one path and be missing in the other. Each tool's
input schema is strict (unknown fields are refused), and every result is capped in size so one call
cannot pull the library out in one answer.

A tool is listed to a caller only if the caller may use it: the OU's MCP level (below), the role
permission the browser action needs, and, for a built-in app's tools, the app being open for the
caller's OU (ADR 0048). A tool the caller cannot use is absent from `tools/list`, not listed and
then refused.

### Tool catalogue, in phases

**Phase 1 — read the library** (level `read`):

| Tool | Answers | Built on |
| --- | --- | --- |
| `search_reports` | Reports matching a symbol, keyword, type, kind or date range, newest first; id, title, date, type, version, never the body | the store query behind `GET /api/v1/reports` |
| `get_report` | One report's Markdown, with title, date, type and version; long bodies are returned in pages (`cursor`) | `GET /api/v1/reports/{id}` |
| `stock_timeline` | The dates and types of reports on one stock | the stock page's timeline query |
| `find_symbol` | Codes and names matching a partial code or name | `GET /api/v1/symbols` |
| `now` | The portal's clock: UTC instant and the panel-timezone date | `GET /api/v1/now` |

**Phase 2 — run analyses** (level `account`, role `run_batch`, the run app open for the OU):

| Tool | Does | Built on |
| --- | --- | --- |
| `list_run_targets` | The workflows the caller may run, with their inputs | the run dialog's target list |
| `start_run` | Submits one run (or a batch of rows) with the same priority, urgent tickets, run quota and schedule rules as the run dialog; returns at once | the batch submit path (ADR 0001, 0004–0008) |
| `get_run` | A run's state, queue position, and when finished the ids and titles of the reports it produced | the run queue and job rows |
| `list_my_runs` | The caller's own runs, newest first | "My tasks" (ADR 0047) |
| `cancel_run` | Cancels the caller's own queued or running run, as the browser's cancel does | the batch cancel path |

Scheduled tasks (create, list, pause, delete a recurring run) follow in the same phase under the
Scheduled tasks app's switch. Each write is audited exactly as the browser action is, with the
credential named in the row.

**Phase 4 — the rest of the reader surface** (each under the permission and policy the browser
already uses): favorites, notifications (list, mark read), reader export (submit, status, a
short-lived download link, ADR 0046), share links (create, list, revoke, ADR 0049, still under the
OU's share policy), forecasts the reader may see (ADR 0039), report editing (`report_edit`, ADR 0026)
and installed apps' own reader actions through the scopes their manifest declares (ADR 0003), never
more than the app bridge would grant.

Phase 3 is OAuth (below). MCP resources and prompts are not used; everything is a tool.

### Getting a run's result back

A run takes minutes, longer than any client holds a request open, and an MCP server cannot call a
client that has disconnected. So `start_run` never waits for the report. The result comes back by
whichever of these the client supports, all built on what exists:

1. **MCP tasks.** Where the client supports the protocol's task mechanism (a call that returns a task
   handle the client later polls for status and result), `start_run` answers with a task whose id is
   the run's job id, and the task's result is what `get_run` returns once the run has finished. No
   new storage: the job row is the task. This is the preferred path; it is checked against the
   protocol revision current at build time, since the mechanism is new.
2. **Polling `get_run`.** Every client can do this; the tool's description tells the model to call
   it again later, and the answer says roughly how long the queue ahead is.
3. **Portal notification.** When a run started through MCP finishes, the person gets the same
   in-portal notification a run started in the browser gives, so a person who walked away still
   learns the result.
4. **Webhook, for systems.** A server-to-server caller (Dify, a script) subscribes to the existing
   `batch.job.finished` event (ADR 0002) and is called back with the signed payload, which carries
   the report ids. MCP itself adds no callback URL parameter: a URL supplied in a tool call would let
   any credential holder make the portal call arbitrary addresses.

The server stays stateless and never opens an SSE stream (see Endpoint and transport).

### Identity: whose call this is

Every call resolves to exactly one of two principals, and the tools apply that principal's rules:

- **An account**, through one of its own credentials (below). The call reads what the account reads
  in the browser: the OU's read scope, its version grants (ADR 0024), the enrolment hold and the
  account's disabled state, all re-resolved on every call. A report the account cannot open is "not
  found", never "forbidden", so the tool does not confirm it exists.
- **A machine token with scope `query` or `all`.** The call reads what the machine API reads today:
  everything. This keeps Dify and other trusted systems working through MCP with the tokens they
  already hold. Machine tokens belong to no account and no OU, so the OU policy below does not apply
  to them; only the portal-wide switch does.

### Account credentials: both, personal tokens first (owner decision 2026-12-06)

An account's assistant proves who it is in one of two ways, built in this order:

1. **Personal access tokens.** The account creates a token under "My account", names it, picks its
   access level (no higher than its OU allows, see below) and a lifetime (no longer than its OU
   allows), and pastes it into the client as a Bearer header. This covers every client that lets
   you set a header (Claude Code, Cursor, Dify).
2. **OAuth 2.1, with the portal as authorization server**, as the MCP authorization specification
   describes: protected-resource metadata, authorization code with PKCE, the person signs in and
   approves the client in the browser. Clients that add an MCP server by URL alone (Claude Desktop,
   claude.ai connectors) need this. The consent page shows the access level being granted, capped by
   the OU like a personal token. Built second, in its own pull requests, after personal tokens ship.

Either way the credential is shown or issued once, stored only as a hash, listed under "My account"
with its client, level, last use and expiry, revocable there by its owner and by an administrator,
and refused on the next call once the account is disabled, moved to an OU that turns MCP off, or the
credential is revoked or expired.

### OU policy: who may use MCP, and with what access (owner decision 2026-12-06)

MCP for accounts is governed per OU, with the same model as reader export (ADR 0046) and share
links (ADR 0049): a nullable value per OU, NULL inherits, the nearest explicit value wins
(`nearestOUPolicy`), and the Default OU is the root and may not inherit. The console shows each OU's
own value, its effective value and the OU it comes from.

| Policy | Values | Root default |
| --- | --- | --- |
| MCP access | `off`; `read` (read tools only, whatever the account's role); `account` (every tool the account's role permits) | `off` |
| Longest credential lifetime | 1..365 days | 90 |

`account` is "follow the identity": a tool that writes is offered only to an account whose role
holds the permission the same action needs in the browser (editing a report needs `report_edit`,
starting a run needs `PermRunBatch`). `read` offers only the tools that change nothing (phase 1 and
the read halves of later phases), whatever the role, so an OU can let its members query the library
from an assistant without letting that assistant spend run quota or edit anything.

A credential's own level is the lower of the level it was created with and the OU's current level,
read at each call: switching an OU from `account` to `read` narrows every credential in it at once,
switching it to `off` stops them, and switching it back restores them up to the level each was
created with. A credential never gains a level it was not created with.

Administrators follow the policy like everyone else (as apps do since the ADR 0048 amendment); the
OU policy page never depends on MCP, so nobody locks themselves out.

### Audit and limits

Reads are not audited row by row, as `GET /api/v1/*` reads are not; the credential's
`last_used_at` is updated. Audited: creating, revoking and expiring a credential, an OAuth consent,
and every change to the OU policy. Each write tool, once one exists, is audited exactly as the same
action is in the browser, with the credential named in the row.

A portal-wide switch (a DB setting) turns `/mcp` on or off for everyone, machine tokens included.
It is **off** by default; when off, `/mcp` and the OAuth endpoints answer 404 like any unrouted path.

### Administration

MCP is managed in three places, each where the thing it governs already lives:

- **The OU policy pages** carry the two OU values (MCP access, longest credential lifetime), with own
  value, effective value and source OU, like export and sharing.
- **The account's page** (the dedicated user page that replaces the edit dialog) has an "MCP and API
  access" section: the account's effective MCP level and where it comes from, and every credential
  the account holds (name, kind, client, level, created, last used and from which address, expiry),
  with revoke one and revoke all. An administrator can revoke but never create or read a credential
  for someone else: a credential is only ever shown to the person who created it.
- **A portal-wide "MCP" settings page** under Accounts & security: the portal-wide switch, the
  endpoint URL to give to clients, whether machine tokens may use it, and a list of every account
  credential across the portal (filter by account, OU, kind, last use) for bulk revocation. Machine
  tokens stay on the existing API tokens page.

## Data model (approved 2026-12-06, owner delegated the layout)

Migration step `0027`, shaped like step `0013` (ADR 0046) and step `0026` (ADR 0049): nullable
columns and new tables only, every existing row unchanged, `restoreRule{olderDumpOK: true}`.

- Two nullable columns on `user_groups`: `mcp_access TEXT` (`off` / `read` / `account`, NULL
  inherits) and `mcp_token_max_days INTEGER` (NULL inherits). The Default OU's NULLs are filled at
  boot and on restore with `off` / `90`, as `ensureDefaultExportPolicy` does, so applying the step
  changes nobody's access. A value outside the set reads as `off` (fail closed).
- A new table for account credentials, separate from `api_tokens` so machine tokens stay ownerless
  and nothing that reads `api_tokens` changes:
  `account_tokens(id, username, name, kind, token_hash, token_prefix, level, client_id,
  created_at, expires_at, last_used_at, last_used_ip, revoked_at, revoked_by)`.
  `kind` is `personal` or `oauth`, so OAuth access tokens and personal tokens share one list, one
  revoke and one lookup. `token_hash` is unique; an index on `(username, revoked_at)` serves the
  account page. `expires_at` is required: there is no credential without an end. A revoked or
  expired row is kept 30 days for the account page and the audit trail, then removed by the existing
  cleanup loop.
- Phase 3 (OAuth) only, in its own later step: `oauth_clients(id, name, redirect_uris, created_at,
  last_used_at)` and `oauth_refresh_tokens(id, token_hash, account_token_id, expires_at,
  rotated_at)`, refresh tokens rotating on every use with reuse detection revoking the chain, as the
  OAuth 2.1 draft requires. OAuth access tokens live one hour; authorization codes live 60 seconds and
  stay in memory, so a restart in that minute only makes the person approve again.

## Decisions

- **Q1 (account credentials):** both, personal tokens first, OAuth second (2026-12-06).
- **OU governance:** per-OU on/off and access level, `read` or `account` ("follow the identity"),
  root off (2026-12-06).
- **Scope:** every non-administrative capability, built-in apps included; runs are started through
  MCP and their result returned by task, polling, notification or webhook (2026-12-06).
- **Administration:** OU policy pages, the account's own page, and a portal-wide MCP page (2026-12-06).
- **Q2 (machine tokens on `/mcp`):** yes, for `query` and `all`, read tools only, behind a separate
  switch on the MCP page that is on by default once MCP itself is on (2026-12-06, delegated).
- **Q3 (portal-wide default):** off (2026-12-06, delegated).
- **Data model:** as above (2026-12-06, delegated).

## Tests (each must fail before the code exists)

1. Without credentials `POST /mcp` answers 401 with the MCP authorization challenge header, never the
   SPA; `GET /mcp` answers 405; with the portal-wide switch off both answer 404. Fails open if any of
   these answers 200.
2. `tools/list` for a `read` credential returns exactly the five read tools, each with a strict input
   schema; a write tool appearing for a `read` credential fails the test (fails closed when write
   tools are added).
3. An account whose OU cannot read a version gets "not found" from `get_report` for a report of that
   version and does not see it in `search_reports`; moving the account to an OU that can read it makes
   it appear on the next call with the same credential. Fails if the first call returns the report.
4. OU policy: with the root `off`, a personal token cannot be created and an existing one is refused;
   setting a child OU to `read` lets its members create `read` tokens but not `account` ones; turning
   the child back to inherit (`off`) refuses those tokens on the next call; turning it on again
   restores them. An `account` token in an OU narrowed to `read` gets the read tool list.
5. A token's lifetime above the OU's longest lifetime is refused at creation.
6. A disabled account's credential, a revoked one and an expired one are each refused on the next call.
7. A machine `ingest` token is refused (scope); a `query` token reads every version (today's rule) and
   is unaffected by any OU policy.
8. Phase 2: an `account` credential without `run_batch`, or in an OU where the run app is closed,
    does not see `start_run` and is refused if it calls it anyway; with both, `start_run` spends the
    same run quota and urgent tickets as the run dialog (a second submit over quota is refused as in
    the browser), and the run appears in "My tasks" and the audit log naming the credential.
9. Phase 2: `get_run` on another account's run answers "not found"; on the caller's finished run it
    returns the produced report ids, and `get_report` reads them. Where the client asks for a task,
    the task's result equals that `get_run` answer.
10. A result over the size cap is paged, and the pages joined equal the report body.
11. Every tool and the policy resolution work on SQLite and Postgres (the `TEST_POSTGRES_DSN` suite).
12. An administrator sees an account's credentials on its page and can revoke them, but no response
    to an administrator ever contains a credential value or hash; the revoked credential is refused
    on its next call and the revocation is audited naming the administrator.
13. An end-to-end check in `scripts/e2e_check.py`: set an OU to `read`, create a personal token
    through the account API, call `tools/call` with it, revoke it, and see the next call refused.
