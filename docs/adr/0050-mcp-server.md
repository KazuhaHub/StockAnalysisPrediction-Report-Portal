# ADR 0050 — The portal as an MCP server

**Status: Accepted.** 2026-12-06; scope, credentials, OU governance and administration decided by the
owner that day, data model and the remaining questions delegated to this document. Builds on ADR 0002 (extension model), ADR 0022 (OU tree), ADR 0024
(report versions) and ADR 0046 (the OU policy model and its "re-resolve at use" rule). Distinct from
doc 183 section 11, Q10, which declined to relay an installed app's own MCP server; this ADR is about
the portal's own research library.

**Revised by [ADR 0054](0054-one-permission-model-for-api-and-mcp.md).** Machine tokens are accepted on
`/mcp` for the tools their grant covers (Q2 and test 7 below are withdrawn), the tool list now reads from
the scope registry, and an account credential may also be used on `/api/v1`.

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

**Phase 2 — run analyses** (level `account`, role `run_batch`; shipped
2026-12-06, see "Phase 2 as built"):

| Tool | Does | Built on |
| --- | --- | --- |
| `list_run_targets` | The workflows the caller may run, with their inputs | the run dialog's target list |
| `start_run` | Submits one run (or a batch of rows) with the same priority, urgent tickets, run quota and schedule rules as the run dialog; returns at once | the batch submit path (ADR 0001, 0004–0008) |
| `get_run` | A run's state, queue position, and when finished the ids and titles of the reports it produced | the run queue and job rows |
| `list_my_runs` | The caller's own runs, newest first | "My tasks" (ADR 0047) |
| `cancel_run` | Cancels the caller's own queued or running run, as the browser's cancel does | the batch cancel path |

**Scheduled tasks** (create, list, pause, run now, delete a recurring run) follow under the Scheduled tasks
app's switch, with every write audited and the credential named in the row (see "Scheduled tasks as built").

| Tool | Does |
| --- | --- |
| `list_schedules` | The caller's scheduled tasks, with cadence, state and next fire |
| `get_schedule` | One task with its template and recent fires (run ids for `get_run`) |
| `create_schedule` | A standing run on a daily, weekly or monthly cadence, in the panel time zone |
| `update_schedule` | Changes the fields given |
| `set_schedule_enabled` | Pauses or resumes a task |
| `run_schedule_now` | Queues the task's run now and returns its run id |
| `delete_schedule` | Deletes a task and its fire history |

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
   protocol revision current at build time, since the mechanism is new. **Not available in the pinned
   SDK (v1.9.0), so not built; see "Phase 2 as built".**
2. **Polling `get_run`.** Every client can do this; the tool's description tells the model to call
   it again later, and the answer says roughly how long the queue ahead is.
3. **Portal notification.** When a run started through MCP finishes, the person gets the same
   in-portal notification a run started in the browser gives, so a person who walked away still
   learns the result.
4. **Webhook, for systems.** A system that needs to be called back (Dify, a script) does not use
   MCP: it receives the existing `batch.job.finished` event (ADR 0002), a webhook an administrator
   configures, with the signed payload carrying the report ids. MCP adds no callback URL parameter: a
   URL supplied in a tool call would let any credential holder make the portal call arbitrary
   addresses.

The server stays stateless and never opens an SSE stream (see Endpoint and transport).

### Identity: whose call this is

Every call is made by **an account**, through one of its own credentials (below). The call reads
what the account reads in the browser: the OU's read scope, its version grants (ADR 0024), the
enrolment hold and the account's disabled state, all re-resolved on every call. A report the account
cannot open is "not found", never "forbidden", so the tool does not confirm it exists.

Machine tokens (`api_tokens`) are refused on `/mcp`. A system already has the machine API
(`/api/v1/*`) and outbound webhooks for everything it does; a second entrance for the same
credential would double the surface to secure and test for no new capability. MCP exists for a
person's assistant, so every MCP call has a person, an OU and a role behind it.

### Account credentials: both, personal tokens first (owner decision 2026-12-06)

An account's assistant proves who it is in one of two ways, built in this order:

1. **Personal access tokens.** The account creates a token on the connect page (`/connect`), names it, picks its
   access level (no higher than its OU allows, see below) and a lifetime (no longer than its OU
   allows), and pastes it into the client as a Bearer header. This covers every client that lets
   you set a header (Claude Code, Cursor, Dify).
2. **OAuth 2.1, with the portal as authorization server**, as the MCP authorization specification
   describes: protected-resource metadata, authorization code with PKCE, the person signs in and
   approves the client in the browser. Clients that add an MCP server by URL alone (Claude Desktop,
   claude.ai connectors) need this. The consent page shows the access level being granted, capped by
   the OU like a personal token. Built second, in its own pull requests, after personal tokens ship.

Either way the credential is shown or issued once, stored only as a hash, listed on the connect page's "Connected & tokens" tab (`/connect?tab=manage`)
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
| Longest credential lifetime | 1..365 days, or 0 = no limit | 90 |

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

Reads are not audited row by row, as `GET /api/v1/*` reads are not, with one exception: `get_report`
writes the same `report.read` row the browser writes when a report body is opened (once per read, on the
first page, not once per page), because the body is what an auditor asks about. The credential's
`last_used_at` is updated, at most once a minute per credential; the latest source address seen inside
that minute is kept in memory and is what the next write records, so a client that changes address on
every call cannot turn the update into a write per call.

Audited: creating and revoking a credential (including a revocation by the system, below), an OAuth
consent, and every change to the OU policy. **Expiry is not audited**: it is the passage of time, not an
act, and the credential keeps showing its `expires_at` and an "expired" status until the 30-day cleanup.
Each write tool, once one exists, is audited exactly as the same action is in the browser, with the
credential named in the row.

Limits on `/mcp`: the per-source ceiling of `/api/v1/*`, applied before authentication, and a ceiling of
120 calls a minute per credential, applied after it (a fixed built-in default, not a setting). A
cross-origin browser request is refused with 403 (`http.CrossOriginProtection`, which lets requests with
no `Origin` and no `Sec-Fetch-Site`, that is every non-browser client, through): the endpoint answers
only to a Bearer credential a page cannot attach, and this keeps it that way if a client ever sends one.

### Credential lifecycle (review of phase 1, 2026-12-06)

- **Creating a token asks for step-up**, like registering a passkey or enrolling TOTP
  (`requireStepUp`): a stolen session cookie must not buy a credential that outlives the session.
  Listing and revoking need no proof, since ending access is always allowed.
- **A credential is issued under a secret and ends with it.** Changing the password (own change, reset
  by e-mail link, or set by an administrator) and cutting the account's SSO binding revoke every MCP
  credential of the account, each with an audit row by the system naming the reason (`password_change`,
  `password_reset`, `password_set`, `identity_unlinked`). **Signing out everywhere does not touch
  credentials**: they are not sessions, they are listed on the account's page and revocable one by one
  or all at once, and ending them as a side effect would break an assistant the person still wants.
- **A restore revokes every credential.** A backup cannot know which tokens were revoked after it was
  taken, and the audit rows that would say so are replaced by the restore, so none may come back live.
  Every credential that is not already revoked is revoked on the restore's transaction, revoked by
  `restore`, with one `mcp_token.revoke` row per token (`{"by":"restore"}`), exactly as share links are
  (ADR 0049). The rows stay, so the account page shows what ended and why.
- **The live-token cap is enforced where the row is written** (count and insert in one transaction), so
  concurrent creations cannot exceed it.

A portal-wide switch (a DB setting) turns `/mcp` on or off for everyone.
It is **off** by default; when off, `/mcp` and the OAuth endpoints answer 404 like any unrouted path.

### Administration

Phase 1 shipped the endpoint, the tools and the administration **API**; the UI described below followed
in its own change. Every operation is available through the endpoints under `/api/me/mcp/*` and
`/api/admin/mcp/*`, which is also what `scripts/e2e_check.py` drives. The screens: the connect page (`/connect`, reached from the workbench; its "Connected & tokens" tab,
`/connect?tab=manage`, lists and revokes tokens and connected assistants), and the console page `/manage/mcp`, which carries the OU policy
(own value, effective value and source unit, in the scope rail beside the share links and export policies)
and the portal-wide switch, address and token list. The account's page has the "MCP and API access" section.

MCP is managed in three places, each where the thing it governs already lives:

- **The OU policy pages** carry the two OU values (MCP access, longest credential lifetime), with own
  value, effective value and source OU, like export and sharing.
- **The account's page** (the dedicated user page that replaces the edit dialog) has an "MCP and API
  access" section: the account's effective MCP level and where it comes from, and every credential
  the account holds (name, kind, client, level, created, last used and from which address, expiry),
  with revoke one and revoke all. An administrator can revoke but never create or read a credential
  for someone else: a credential is only ever shown to the person who created it.
- **A portal-wide "MCP" settings page** under Accounts & security: the portal-wide switch, the
  endpoint URL to give to clients, and a list of every account
  credential across the portal (filter by account, OU, kind, last use) for bulk revocation. Machine
  tokens stay on the existing API tokens page.

### Phase 2 as built (2026-12-06)

- **One submit function.** The run dialog's handler was split: `submitRun` (batch_submit.go) holds the
  priority, urgent-ticket, run-window, active-run cap, allow-list, same-day reuse, quota and schedule rules
  and the `run.submit` audit row; `cancelRun` holds the cancel and its `run.cancel` row; `runTargetsFor`
  is the dialog's workflow list; `runTaskJSONs` is the tray's shaping of a run. The browser handlers are
  thin wrappers and `start_run`, `cancel_run`, `list_run_targets` and `list_my_runs` call the same
  functions, so a rule cannot exist in one entrance and be missing in the other. The audit row differs
  only by `via: "mcp"` and `token_id`.
- **Availability.** A run tool is listed when the credential's effective level is `account` and the
  account's role holds `run_batch`, both read on every request; that is exactly what the browser's Run
  analysis button checks. The per-unit workflow allow-list still applies on every call. The run tools do
  **not** depend on the batch console app (`builtin:batch`) being open for the unit: that app is the
  console's own entry, not the run entry point (owner decision, 2026-12-06; an earlier draft gated on it).
  A workflow is offered and startable only when it can serve a run or batch surface: its app mode is not
  an agent-chat app (which never posts a report; `targetServesSurface`, the server twin of the browser's
  `surfaceSupportsMode`) and its surface setting lists `run` (one row) or `batch` (several).
- **Narrower than the browser, deliberately.** Rows are validated against the workflow's declared inputs
  before submit (a model has no form to stop it); a workflow must be listed for the account and allow the
  surface the call uses (`run` for one row, `batch` for several); at most 50 rows and 8000 bytes a value
  (the schema's `maxLength` would count characters, the server counts bytes, so the limit is stated in the
  description) and a request body of at most 64 KiB; no
  explicit numeric priority (`normal`, `urgent`, `idle` only); no file inputs; and `get_run` and
  `cancel_run` reach only the caller's own runs even for an administrator.
- **A run's reports** are the reports whose `run_id` label equals the Dify run id of one of the run's items
  (`batch_items.run_id`), filtered through the caller's own read scope, so a report the account cannot open
  is absent. This link is best-effort and unverified: nothing enforces that a workflow publishes under the
  run id it was started with (ADR 0022 calls the label "fragile, unenforced"), a chat-mode item has no
  Dify run id at all, and a later ingest of the same report key overwrites `reports.run_id`, so a
  re-generated report moves to the newer run. When a finished run has no linked report the answer says the
  reports could not be linked and points at `search_reports` by symbol and date; it only says to check
  again while the run is still going. The reports of all items are read with one `run_id IN (...)` query
  per chunk of ids, stopping at 50.
- **Retries are not idempotent.** A `start_run` whose answer was lost submits again if repeated, and spends
  quota again. The tool description and docs/mcp.md tell the model to look at `list_my_runs` first. A
  client-supplied idempotency key would need a stored column, so none is offered.
- **Cancel.** `cancel_run` reports `cancelled: true` only when the call itself moved the run to cancelled
  or cancelling (`CancelBatchJobChanged`); a run that finished in between, or was already cancelling,
  answers `cancelled: false` with a note and writes no `run.cancel` audit row. The browser's cancel shares
  `cancelRun`, so it has the same rule; its response is unchanged.
- **Times.** Every instant the run tools return, `run_at` included, is UTC RFC 3339.
- **Tasks decision.** `github.com/modelcontextprotocol/go-sdk` v1.9.0 (the pinned version) has no task
  support in either the server or the protocol types, so `start_run` is not task-capable and none is
  advertised. Delivery is by polling `get_run`: the tool descriptions say a run takes minutes and to ask
  again after about `poll_after_seconds`, a hint that grows with the runs ahead (60 s plus 30 s each, at
  most 300 s) and is the time to `run_at` for a scheduled run, clamped to 60-900 s. Revisit when a bump of the SDK brings the
  mechanism; the job id is already the natural task id.
- **Notification.** The in-portal notification on finish keys on the job's owner (`notifyJobDone`), not on
  how it was submitted, so a run started through MCP notifies like a browser run. MCP offers no
  e-mail option; the account's routes decide as for any run.
- **Scheduled tasks were left out of phase 2** because the browser wrote no audit row for them and did not check
  the workflow allow-list at create; they are built below.

### Scheduled tasks as built (2026-12-06)

Recurring tasks (ADR 0018) are managed through seven more tools, listed only to a caller who may use the
schedule feature: `list_schedules`, `get_schedule`, `create_schedule`, `update_schedule`,
`set_schedule_enabled`, `run_schedule_now` and `delete_schedule` (`delete_schedule` is annotated
destructive; the two reads are read-only). They are not the OAuth phase; the catalogue's "Phase 3" below
stays reserved for that.

- **One service layer.** The recurring handlers were split as the run handlers were: `recurringFor`
  (owner or administrator), `createRecurring`, `updateRecurring`, `setRecurringEnabled`, `runRecurringNow`
  and `deleteRecurring` (recurring_service.go) hold the validation (`validateRecurring`), the store write and
  the audit row. The browser handlers are thin wrappers and the tools call the same functions; browser
  responses are unchanged.
- **Gate.** A schedule tool is listed when the run tools are (an `account` credential whose role holds
  `run_batch`, the gate of the browser's recurring routes) **and** the Scheduled tasks app
  (`builtin:recurring`) is open for the account's unit, read through the same `appOpenForKey` the browser's
  feature gate uses on every request. An OU with the app closed does not list the tools and refuses a call
  to one, as the browser answers 403 `app_closed`. As in the browser, closing the app governs interactive
  access only: schedules that already exist keep firing.
- **Ownership.** `recurringFor` is the browser's rule: a non-administrator reads and changes only their own
  schedules, and someone else's, a deleted one and an unknown id all answer "not found". An administrator
  reaches any schedule, exactly as in the browser's console, unlike `get_run` and `cancel_run`, which stay
  own-only; the run a `run_schedule_now` queues belongs to the schedule's owner, and the answer says so
  when `get_run` cannot read it for the caller.
- **Narrower than the browser, deliberately.** A schedule's workflow must be one the account may run on the
  scheduled-task surface (the unit's allow-list applied, an agent-chat app excluded; `targetServesSurface`
  with `recurring`), and its rows are validated against the workflow's declared inputs, as `start_run`
  requires; the same row caps apply (50 rows, 8000 bytes a value). `run_schedule_now` re-checks the
  workflow, since the allow-list can have narrowed since the schedule was made, and refuses if the account
  may no longer run it. Priority is `normal` or `idle` only; an edit that does not mention priority keeps
  what the schedule has, so an administrator's pinned priority survives an edit through MCP.
  `update_schedule` takes only the fields to change and cannot change the enabled state (that is
  `set_schedule_enabled`); `create_schedule` creates it enabled unless `enabled` is false.
- **Run-now meets the submit rules.** The tool and the browser's run-now button share `runRecurringNow`. For a
  non-administrator it applies the checks `submitRun` applies, factored out of it (`checkRunGovernance`:
  run window, active-run cap and the allow-list for the `recurring` surface; `checkRunQuota`), and refuses with
  the same answer: the browser's status codes and bodies, `mcpSubmitError`'s wording over MCP. It
  deliberately leaves out same-day reuse, because a run-now is a deliberate re-run. The cadence's own
  fires are held to the owner's run quota only (ADR 0018 amendment): see "Cadence fires and the run quota".
- **Edits.** The field update no longer writes `enabled` (`UpdateRecurringFields`); the flag is changed only
  through `SetRecurringEnabled`, and an edit applies one only when it differs from the task as read, so
  an edit does not undo a concurrent toggle. A request that does not mention priority keeps the stored
  priority and base for every caller. A change of cadence to weekly or monthly needs its day. Only what
  changed is validated against the MCP limits. `SetRecurringEnabled` and `DeleteRecurringTask` report rows
  affected: a missing task is "not found" and writes no audit row; setting the state a task already has
  writes none either (`changed: false`).
- **Target discovery.** `list_run_targets` takes `surface` (`run` by default, or `recurring`), the list
  `create_schedule` and `update_schedule` accept.
- **Time.** The cadence is in the panel time zone, not UTC. Every tool description says so and every result
  carries `timezone` (the IANA name; when none is set, the server's own zone by name, and its UTC offset only if the host has none). `at_time` is `HH:MM` in that
  zone, `weekday` is 0 (Sunday) to 6, `next_run` is the panel-zone wall clock as the browser shows it,
  `next_run_utc` and the instants `created_at` and `fired_at` are UTC RFC 3339. `last_fired` is the
  scheduler's period stamp, a panel-zone date.
- **Fires.** `get_schedule` lists up to ten recent fires, each with the run id to pass to `get_run`.
- **Audit decision.** Both the browser and MCP schedule changes are audited, because a standing instruction
  that spends run quota every day deserves the same trail regardless of origin. New actions, in the
  Runs category, target type `schedule`, target id the schedule id: `schedule.create`, `schedule.update`,
  `schedule.enable`, `schedule.disable`, `schedule.run` (a manual run now, with the `job_id`) and
  `schedule.delete`, and `schedule.skip` (see below). The detail names the schedule, its workflow, cadence, enabled state, owner and the row
  count, never the rows (a template can carry a whole prompt). A change through MCP adds `via: "mcp"` and the
  `token_id` of the credential, as the run rows do. The cadence's own fires are not audited: they are the
  schedule working, and the run queue records the jobs. This adds no table or column; it only introduces
  audit action names (and their console labels in the three locales).

### Cadence fires and the run quota (owner decision, 2026-12-06)

A cadence fire queues runs on the owner's behalf, so a schedule must not be a way around the run quota.
`recurringTick` therefore checks the owner's run quota (`checkRunQuota`, the check `submitRun` and run-now
use) with the task's row count before it creates the job, when the owner is a non-administrator whose
account exists. Only the quota is checked: the run window, the active-run cap and the allow-list stay as they
were for a cadence fire. The quota is decided before the period is stamped, and a policy that cannot be read
is an error, not a refusal: the period stays unstamped, nothing is audited, the error is logged and the next
tick retries it. When the quota refuses, no job is created, the period is still stamped (the stamp is
written before the fire, so the task is not retried every tick and the next period fires normally), one
`schedule.skip` audit row is written (actor `system`, in the owner's OU, detail `reason: quota_exceeded`, the
quota numbers, the owner and `via: "schedule"`) and one log line. An administrator owner, and an owner whose
account no longer exists, fire as before. `get_schedule` lists up to ten `recent_skips` from those rows. The
owner is not notified in the portal: the notification subsystem is an event pipeline with routing, channel
revisions and source cycles built around job completion, and a new event type would be a subsystem change,
not a reuse; the audit row is the record.

## Phase 3 as built: OAuth 2.1 (2026-12-07)

A person adds the portal to claude.ai, Claude Desktop, ChatGPT, WorkBuddy, Cherry Studio or a similar
client by pasting only `https://<portal>/mcp`, then signs in and approves in the browser. Step `0029`
adds the two tables approved above and nothing else.

Endpoints, all public routes, all answering 404 while the portal-wide MCP switch is off, all with the
per-source request ceiling of the machine API:

- `GET /.well-known/oauth-protected-resource` (and the `/mcp` path variant), RFC 9728. The 401 from `/mcp`
  carries `resource_metadata="<base>/.well-known/oauth-protected-resource"`.
- `GET /.well-known/oauth-authorization-server`, RFC 8414: S256 only, public clients only
  (`token_endpoint_auth_methods_supported: ["none"]`), `authorization_code` and `refresh_token`.
- `POST /oauth/register`, Dynamic Client Registration (RFC 7591). Open, because a client has no account
  yet, so it is bounded instead: 20 registrations per source per hour (a source is the whole address for
  IPv4 and the /64 for IPv6), a name of at most 100 characters with control and format characters removed,
  and 20000 clients in all. At the cap the oldest clients that were never used and hold no live grant are
  evicted to make room, so a flood of throwaway clients displaces only its own kind; the registration is
  refused only when every client is in use. A client that is not used within a day of registering is purged
  by the daily cleanup (an idle one after 180 days). A confidential client (`token_endpoint_auth_method` other than `none`) is refused.
- `GET /oauth/authorize` validates the request (registered client, exact redirect match, `code_challenge`
  with `S256` only, RFC 8707 `resource` equal to this portal's `/mcp`, compared by host and path so a proxy
  that hides https does not break it), holds it in memory for ten minutes and sends the browser to the consent
  page. Every fault, in the client, the redirect, the response type, PKCE or the resource, is shown on the
  consent page with an error code. Nothing is redirected to the client's address before a signed-in person has
  chosen: the only redirects there are the answers to Allow and Deny (including `access_denied`), and the
  address used is the registered value. At most 10 pending requests per client and 20 per source are kept;
  past either bound, or the table's own bound, the oldest request in that scope is dropped.
- `/oauth/consent` is a page of the SPA behind the normal sign-in. A person who is not signed in is sent
  to the sign-in page and returned (only `/oauth/` paths are remembered). The page names the app and the
  host it will be sent back to, offers the levels the OU allows, says how long the connection lasts and
  how to disconnect, and offers Allow and Deny.
- `POST /oauth/token`: `authorization_code` (PKCE verified, single use, bound to its request and redirect;
  a replayed code ends the grant it created, including a replay that arrives between the grant being
  written and the code being bound to it) and `refresh_token`. A code is spent only by an attempt that
  names the right client and redirect and carries the right PKCE verifier, so somebody who merely saw the
  code cannot burn it with a junk verifier. `POST /oauth/revoke` (RFC 7009). The `state` kept for a pending
  request is at most 512 bytes and the `resource` 1024; longer values are sent to the consent error page, so
  a pending request cannot hold more than a few kilobytes however the table is filled.

**Redirect addresses.** A client registers its redirect URIs, and each is checked exactly. Three kinds:
a web client registers an `https` address, matched exactly; a client running on the same computer
registers `http://127.0.0.1`, `http://[::1]` or `http://localhost` and may use any port at request time
(RFC 8252, section 7.3), since it cannot know its port in advance; an installed app registers a custom
scheme, matched exactly. A private-use scheme is accepted whether or not it is a reverse domain name
(RFC 8252, section 7.1 recommends one, so a dotted scheme such as `com.example.app:/callback` is preferred,
but it is not required). Owner decision 2026-12-07: colleagues use Tencent WorkBuddy, whose redirect scheme
cannot be verified (it is closed source), and a bare `workbuddy://` must not be refused; Cursor's
`cursor://anysphere.cursor-retrieval/...` is bare as well. The risk a bare scheme carries, that any program on
the computer can claim it, applies equally to a dotted one, and the harm the reviewer combined with it, a
handler launched without consent, is closed by the authorization flow itself: a redirect to the client's
address happens only after a signed-in person clicks Allow or Deny on the consent page, and the page names
the scheme beside the app name ("returned to the app «workbuddy»") the way it names an https host. A denylist
stays as the second layer, matched on the whole scheme and on its first label, case-insensitively, and it is
extended whenever a scheme with a system handler comes to light: `javascript`, `data`, `file`, `vbscript`,
`blob`, `about`, `filesystem`, `view-source`, `intent`, `shell`, `cmd`, `powershell`, `mshta`, `res`, `smb`,
`ftp`, `ldap`, `ws`, `wss`, `chrome`, `chrome-extension`, `moz-extension`, `steam`, `tel`, `sms`, `mailto`,
`search-ms`, `jnlp`, `itms-services` and every `ms-*` (which covers `ms-settings` and `ms-msdt`). Plain `http` is accepted only for loopback. A fragment or user information in a
redirect is refused. Claude and ChatGPT register `https` addresses, and Cherry Studio, Codex and Gemini CLI
register loopback addresses.

**Grants.** A grant is one `account_tokens` row of kind `oauth` plus a chain of refresh tokens. The access
token lives one hour and the row's id is the grant's stable identity, so the account page lists one
"connected app" per connection, not one row an hour. A refresh replaces the access token in place and
issues a new refresh token; presenting a refresh token that was already used ends the whole grant
(OAuth 2.1 reuse detection) and writes `oauth.refresh_reuse`, except that a refresh token spent within
the last 60 seconds is only refused with `invalid_grant`: a retry after a lost response, or two processes
refreshing at once, is not theft. A spent row is kept for the grace window plus a day for that decision,
then removed on its own clock (its expiry would never come under a no-limit policy). A client and a person hold at most one
live grant per pair: approving again replaces the earlier one. Authorization codes and pending requests
are in memory only (60 seconds and ten minutes), so a restart in that window makes the person approve
again; refresh tokens and clients are in the database.

**Lifetime (owner decision 2026-12-07): sliding idle expiry.** Each refresh issues a new refresh token
with `expires_at = now + the OU's current mcp_token_max_days`, read again at refresh time. With the
no-limit setting the grant lasts until it is revoked. Access tokens stay at one hour. Lowering the OU's
limit takes effect at the next refresh, and a refresh token that has been idle longer than the new limit
since its last rotation is refused. The grant's status and expiry in the lists come from the live
refresh token, not from the one-hour access token, and the same rule decides whether a grant counts as
live for the per-account cap, the active filter and the per-unit counts: not revoked, with an unrotated and
unexpired refresh token, and not idle for longer than the unit's window as it stands now (the access row
expires an hour after the last use, so the window is measured from there, in SQL as `mcpIdleCut`, the same
rule the refresh applies). A grant issued under no limit and idle past a window set later is therefore not
counted, listed as active, or kept from the retention purge, though its stored refresh expiry says never. The consent page says it in plain words: it stays
connected while you use it, and after N days unused you are asked again. The window is turned into a
duration in one place (`mcpGrantWindow`), through `normalizeMCPTokenMaxDays`.

**Consent is a credential change.** Approving a connection asks for the same step-up proof as creating a
personal token, except that a sign-in completed in the last five minutes counts as the proof, so the flow
sign in, consent, Allow does not ask twice. The portal already records when each session started
(`user_sessions.created_at`); the decision endpoint reads it for the request's own session, with no schema
change, and a session older than five minutes, or none, is asked for the proof as before. A legacy cookie upgraded
on the request itself (its new session row is written at that moment) never counts as a recent sign-in. The decision endpoint refuses a cross-origin request. The approved level is capped by
the OU (`read` or `account`) and re-evaluated on every call, like any account token. A grant is refused
on the next call when the account is disabled, moved to an OU that turns MCP off, or the grant is
revoked. Password change or reset, SSO unlink and a backup restore end every grant, as they do for
personal tokens. Audit rows: `oauth.consent` (approval, with client and level), `mcp_token.create` when
the code is exchanged, `mcp_token.revoke`, and `oauth.refresh_reuse`. Registration is logged, not audited
(it has no account).

**Public URL and proxies.** The issuer and every address in the metadata come from the Public URL setting
(a database setting, Manage, General) when it is set; otherwise from the request, believing a forwarded
scheme only from a trusted proxy. Behind a TLS-terminating proxy that is not trusted the portal sees
http, and clients refuse an http issuer, so the portal-wide MCP page shows a warning when the issuer it would
publish is http on a host that is not loopback, telling the administrator to set the Public URL.

**Not built: Client ID Metadata Documents (CIMD).** The authorization specification lets a client use an
HTTPS URL as its client id and have the server fetch it. That makes the portal fetch an address chosen by
a stranger, which needs an SSRF guard (private ranges, redirects, DNS rebinding, size and time limits) that
this repository does not have for unauthenticated callers. Dynamic Client Registration covers every client
named above, so CIMD stays out until a client needs it.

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
  account page. `expires_at` is required and never NULL (a permanent token stores a sentinel, see the amendment). A revoked or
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
- **Q2 (machine tokens on `/mcp`):** no (reversed by ADR 0054). Systems keep the machine API and webhooks; MCP is for
  accounts only (2026-12-06).
- **Q3 (portal-wide default):** off (2026-12-06).
- **Data model:** as above (2026-12-06, delegated).

## Tests (each must fail before the code exists)

1. Without credentials `POST /mcp` answers 401 with a `WWW-Authenticate: Bearer` challenge
   carrying the `resource_metadata` parameter that points at the published protected-resource metadata, never the SPA; `GET /mcp` answers 405; with the portal-wide switch off both answer 404. Fails open if any of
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
7. Every machine token (`ingest`, `query`, `all`) is refused on `/mcp` with 401, whatever its scope. (Withdrawn by ADR 0054.)
8. (shipped) Phase 2: an `account` credential without `run_batch` does not see `start_run` and is refused if it calls it anyway; with it, `start_run` spends the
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
13. (shipped) Scheduled tasks: the schedule tools are listed only when the run tools are and the Scheduled tasks
    app is open for the unit; a non-administrator reaches only their own schedules (another's answers like an
    unknown id); create, read, update, pause, resume, run now and delete work through MCP, and every one of
    them, and the browser's equivalents, writes a `schedule.*` audit row (through MCP with `via` and
    `token_id`); validation errors and a workflow outside the caller's set are tool errors that change
    nothing.
14. An end-to-end check in `scripts/e2e_check.py`: set an OU to `read`, create a personal token
    through the account API, call `tools/call` with it, revoke it, and see the next call refused.

## Amendment: no limit, and the connect page (owner decision 2026-12-07)

- **No limit.** `mcp_token_max_days` accepts `0` meaning "no limit". It is an explicit value, so it wins over
  an inherited one exactly as a number does, and a unit below it may set a number again. The admin policy card
  offers a "No limit" choice with a warning. No schema change: the column is the same nullable integer.
- **Permanent tokens.** In a unit with no limit a personal token may be created with `"never": true` (not
  together with `days`; in a unit that limits the lifetime it is refused with `mcp_never_over_policy`).
  `expires_at` stays NOT NULL: a never-expiring token stores one sentinel, `9999-12-31T23:59:59Z`, and the
  single helper `isNeverExpires` is the only place that recognises it. Every display says "Never"; the audit
  detail records `days: "never"`.
- **Lowering a limit reaches existing personal tokens, at use.** The effective expiry is
  `min(expires_at, created_at + current max days)` (`effectiveMCPTokenExpiry`), evaluated on every call and in
  every status shown, so nothing is rewritten: tightening the limit ends tokens that now exceed it, and raising
  it again restores them. A `created_at` that cannot be read fails closed. "Live" means the same thing
  everywhere: the 20-token cap, the live counts and the administrator's active filter apply the identical rule
  (`mcpLiveSQL` for one account, `mcpClampedSQL` across units). The clamp covers `kind='personal'` only.
  OAuth grants are governed by their own sliding idle window on the refresh token plus one-hour access
  tokens, and for them 0 means the grant never idles out.
- **Availability and the connect page.** `/api/me` carries `mcp_available` (portal switch on and the unit's
  level above `off`). The SPA shows MCP UI to an account only when it is true; the administrator's MCP console
  and policy cards stay visible. The account-facing page is `/connect`, reached from the workbench tile in the
  top-bar launcher, and holds the address, a per-client guide, and token create, list and revoke.

## Amendment: sign-in methods per unit (owner decision 2026-12-07)

An organizational unit chooses which ways in its members' assistants may use: a personal token, OAuth, or both.

- **Storage.** Migration step `0030` adds one nullable column, `user_groups.mcp_auth_methods TEXT`, with the
  values `token`, `oauth` and `both`. NULL inherits from the parent. Like the other MCP columns it is read
  strictly (`ouMCPAuthMethods`): a stored value outside the set reads as `none`, which allows neither method,
  so a damaged column fails closed instead of inheriting something broader. The Default OU's NULL is filled
  with `both` at boot and on restore by `ensureDefaultMCPPolicy`, so applying the step changes nobody's access
  and an older dump restores as is. The setting resolves through `ou_policy.go` like `mcp_access`: the nearest
  explicit value, not sticky (a sub-unit may allow a method its parent does not).
- **Turning a method off deletes nothing, and pauses no clock.** Existing credentials of that method are
  refused at use time, judged by the account's current unit, and work again if the method is turned back on,
  provided they have not expired or gone idle meanwhile: a personal token keeps ageing toward its expiry, and
  an OAuth grant's idle window keeps running, so a grant left suspended past that window is refused at the next
  refresh and removed by the retention sweep like any idle grant. This matches mainstream practice and keeps
  one rule for time. The `/mcp` endpoint
  answers a refused credential with the same 401 `invalid_token` as an unknown token and says nothing about
  why. The policy is the one already resolved per request, so the check costs nothing extra.
- **Creation.** `POST /api/me/mcp/tokens` answers 403 `mcp_token_method_off` when the unit does not allow
  personal tokens (after `mcp_off`, so a unit with MCP off still reports that). For OAuth, `GET /oauth/authorize`
  sends every request, signed in or not, to the consent page as usual: nothing is redirected to the client before
  a person chooses, and nobody who is not signed in learns anything about any unit's policy. The sign-in-gated page's request
  endpoint answers 403 `mcp_oauth_method_off`; the page explains why and offers a "Return to the app" button,
  which sends `access_denied` back to the client through the ordinary Deny decision. (An immediate
  `access_denied` redirect from the authorize endpoint was tried and dropped: it broke the rule that no
  redirect reaches the client before a person chooses, told any client the visitor's sign-in state and unit
  policy, and needed its own rate limiting.) The token endpoint refuses both the code exchange and a refresh with
  `invalid_grant`; a refused refresh does not rotate or spend the refresh token, so re-enabling resumes the
  chain while it is still inside its idle window.
- **Status and counts.** A credential whose method is off still exists and is listed, with the status
  `suspended` (`StatusFor`). It is not live: the 20-credential cap (`mcpLiveSQL`), the per-unit live count and
  the administrator's active filter (`mcpSuspendedSQL`, the cross-unit twin) leave it out. Suspension is not
  retention: it is never a reason to purge, and it is separate from the lifetime clamp (`mcpClampedSQL`),
  which the cleanup loop does use. An account whose unit the policy snapshot does not know is treated as
  suspended too, as the endpoint refuses it. Because suspended credentials are not live, toggling the methods
  token, then oauth, then both can leave an account with more than 20 live credentials (up to 40); this is the
  same effect as raising a lifetime limit, which also makes ended-looking credentials live again, and is
  accepted.
- **Admin API and audit.** The policy JSON (`/api/me/mcp/tokens`, the administrator's per-account view, the
  per-unit entries) carries `auth_methods`. `PUT /api/admin/mcp/policy/{ou}` accepts `auth_methods` as
  `"token"`, `"oauth"`, `"both"` or null for inherit (refused for the Default OU with
  `default_cannot_inherit`; any other value is `mcp_auth_methods_value`; `none` is not an input). A change is
  audited like the other fields, as `group.change` with `field: "mcp_auth_methods"`, `from`, `to` and the
  number of descendant units whose effective value changed.
- **Connect page.** With tokens off the page hides the token switch and the create button, and marks
  token-only assistants unavailable with the reason; with OAuth off it opens the token path directly for an
  assistant that has one and marks OAuth-only assistants unavailable. Suspended credentials stay in the list
  with their status and can still be revoked.
