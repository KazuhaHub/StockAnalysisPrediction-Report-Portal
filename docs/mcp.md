# Using the portal from an MCP client

The portal can act as a Model Context Protocol server, so an assistant such as Claude Code or Cursor
can search and read the research reports an account is allowed to read and, for an account that may run
analyses, start and follow them. The design and its reasoning
are in [ADR 0050](adr/0050-mcp-server.md). This page covers setup.

## What it offers

`POST /mcp` speaks Streamable HTTP in stateless mode and answers with a single JSON body. There is no
session and no event stream. It exposes five read-only tools to every token:

| Tool | Purpose |
|---|---|
| `now` | The portal clock: UTC instant, business date and time zone |
| `find_symbol` | Look up a stock by code or name |
| `search_reports` | Search reports by symbol, text, date range, type or kind (at least one filter) |
| `get_report` | Read one report body, in pages of at most 32 KiB, following `next_cursor` |
| `stock_timeline` | A stock's reports grouped by date |

Every call is checked against the account behind the token, exactly as the browser would. A report the
account cannot read is reported as "not found". Result sizes are capped (search 50 rows, symbol lookup
30, timeline 90 dates).

Everything below is also available in the web UI: administrators use **Accounts & security, MCP**
(`/manage/mcp`) for the switch, the unit policy and every account's tokens, and each account creates its
own tokens on the connect page (`/connect`, **Workbench, Connect an AI assistant**). The new token and the lines to paste into Claude Code or
Cursor are shown once, when it is created.

## Running analyses

Five more tools are listed to an account whose token has the `account` level and whose role holds the
`run_batch` permission, which is what the portal's Run analysis button needs. Whether the unit has the batch
console app open does not matter. A tool the account cannot use is absent from the tool list, not listed and
then refused. They call the same functions as the portal's run dialog and "My tasks" tray, so every rule of
the browser applies: the unit's run window, active-run cap, workflow allow-list, run quota (per the
configured period) and urgent tickets. Only workflows that can serve a run or batch are offered: an
agent-chat app is never listed, and a workflow whose surfaces allow only a single run refuses a call with
several rows.

| Tool | Purpose |
|---|---|
| `list_run_targets` | The workflows the account may run, each with its inputs, plus the run quota and urgent-ticket balance |
| `start_run` | Submit one run (one row) or a batch (up to 50 rows); returns at once with the run id and queue position |
| `get_run` | A run's state, queue position, errors and, when it is done, the reports it produced that the account may read |
| `list_my_runs` | The account's own runs, newest first, in pages |
| `cancel_run` | Cancel one of the account's own queued, scheduled or running runs |

`start_run` takes `target_id`, `rows` (one object per run, keyed by the workflow's input keys), and optionally
`priority` (`normal`, `urgent` or `idle`), `run_at` (an RFC 3339 time to start no earlier than),
`max_retries` and `concurrency`. A call carries at most 50 rows, 8000 bytes (UTF-8, not characters) per
value and 64 KiB of request body in all. It checks the rows against the workflow's declared inputs first (known keys,
required inputs filled, a select's value among its choices); a workflow that needs a file cannot be run
through MCP. Asking for `urgent` spends an urgent ticket as in the dialog; when none is left, or the urgent
lane is off, or the unit does not allow urgent runs, the run is queued at its normal priority and the answer
says so.

`start_run` is not idempotent. If the answer to a call never arrived (a timeout, a dropped connection), look
at `list_my_runs` before calling it again: repeating it submits the run twice and spends the run quota twice.

A run takes minutes, longer than a client holds a request open, so the tool never waits. Ask again with
`get_run` after about `poll_after_seconds` until `done` is true; the answer then lists the ids and titles of
the reports the run produced, and `get_report` reads them. The link from a run to its reports is
best-effort: a report belongs to a run when it was published under the run's Dify run identifier, which the
portal cannot verify a workflow does (a chat-mode run has none), and ingesting the same report again
overwrites that label. A report the account cannot read is left out. When a finished run lists nothing,
`get_run` says the reports could not be linked; use `search_reports` with the symbol and date. The
portal also notifies the account in the portal when the run finishes, exactly as for a run started in the
browser. The server does not use the protocol's task mechanism, because the SDK the portal pins does not
implement it, and it takes no callback URL (a system that must be called back uses the `batch.job.finished`
webhook).

A run started through MCP is recorded as `run.submit` in the audit log with the same fields as a browser
submit plus `via: "mcp"` and the `token_id` of the credential; `cancel_run` records `run.cancel` the same
way. Only the account's own runs can be read or cancelled through MCP, an administrator's included; another
account's run answers "not found".

## Scheduled tasks

Seven more tools manage the account's scheduled tasks (a run fired every day, week or month). They are
listed to an account that can use the run tools **and** whose unit has the Scheduled tasks app open, the same
condition the portal's own scheduled-tasks page needs. With the app closed for the unit the tools are absent
and a call is refused; schedules that already exist keep firing.

| Tool | Purpose |
|---|---|
| `list_schedules` | The account's scheduled tasks, with cadence, whether each is enabled and when it fires next |
| `get_schedule` | One task with its run template and its recent fires; each fire's `run_id` works with `get_run` |
| `create_schedule` | Create a task: `name`, `target_id`, `rows`, `freq` (`daily`, `weekly`, `monthly`), `at_time`, plus `weekday` (weekly), `monthday` (monthly), `priority` (`normal` or `idle`), `max_retries`, `concurrency`, `enabled` |
| `update_schedule` | Change the fields given; the others stay. The enabled state is not changed here |
| `set_schedule_enabled` | Pause or resume a task |
| `run_schedule_now` | Queue the task's run immediately and return its run id; poll `get_run` as for `start_run` |
| `delete_schedule` | Delete a task and its fire history (cannot be undone) |

**Times are in the portal's panel time zone, not UTC.** `at_time` is `HH:MM` in that zone, `weekday` is 0
(Sunday) to 6, `monthday` is 1 to 31 (clamped to short months), and every result carries `timezone` naming
the zone. `next_run` is wall-clock time in that zone and `next_run_utc` the same instant in UTC; other
instants (`created_at`, a fire's `fired_at`) are UTC.

The workflow must be one the account may run on the scheduled-task surface, so a workflow outside the unit's
allow-list, or an agent-chat app, is refused, and the rows are checked against the workflow's inputs as
`start_run` checks them. A non-administrator sees and changes only their own tasks; someone else's task, or
a deleted one, answers "not found". Each fire queues a run that counts toward the run quota like any other. A cadence fire is held to the owner's run quota only (not the run window, the active-run cap or the
allow-list): a non-administrator owner who is over quota gets no run that period, the period is used up (the next one
fires normally), and a `schedule.skip` audit row records it; `get_schedule` lists these as `recent_skips`. An
administrator owner is never skipped. `run_schedule_now`,
a deliberate extra run, meets those rules for a non-administrator exactly as `start_run` does and is refused
with the same wording; it skips only the same-day reuse of an existing report. Use
`list_run_targets` with `surface` set to `recurring` to see the workflows a schedule accepts. `update_schedule`
keeps the stored priority unless you give one, needs `weekday` or `monthday` when it changes the cadence
to weekly or monthly, and checks the workflow and rows only when you change them, so a task made in the
portal with more rows than a call may carry can still be renamed. `set_schedule_enabled` reports
`changed: false` when the task already had that state, and writes no audit row.

Creating, changing, pausing, resuming, running now and deleting a task are all recorded in the audit log
(`schedule.create`, `schedule.update`, `schedule.enable`, `schedule.disable`, `schedule.run`,
`schedule.delete`; plus `schedule.skip`, written by the portal for a fire withheld over quota), whether the change came from the browser or from MCP; a change through MCP adds
`via: "mcp"` and the `token_id` of the credential. The rows of the template are not written to the log.

## Enable it

1. An administrator turns the portal-wide switch on (`PUT /api/admin/mcp/settings`). It is off by
   default, and while it is off `/mcp` answers 404.
2. An administrator sets the access level of each organizational unit (`PUT /api/admin/mcp/policy/{ou}`):
   `off`, `read` or `account`, and the longest token lifetime in days (1 to 365, or 0 for no limit). A unit that sets
   nothing inherits from its parent; the Default unit starts at `off` and 90 days. `GET
   /api/admin/mcp/policy` shows the resolved values and where each comes from.
3. An administrator chooses which sign-in methods a unit allows with `auth_methods` in the same request: `token`
   (personal tokens only), `oauth` (connect by address only), `both`, or null to inherit. The Default unit
   starts at `both`, so a portal behaves as before until a unit narrows it. In the portal this is the
   "Sign-in methods" field of a unit's MCP policy.

   Turning a method off deletes nothing. Credentials of that method stop working at once and are listed as
   *suspended*; they work again if the method is turned back on, unless they expired or sat idle past their
   window in the meantime (suspension does not pause those clocks). An account in a unit that does not allow
   tokens cannot create one (`mcp_token_method_off`), and in a unit that does not allow OAuth the consent
   page says so and the token endpoint answers `invalid_grant`. Suspended credentials do not count toward
   the 20-credential limit or the administrator's active list.

## Create a token

A signed-in user creates a personal token with `POST /api/me/mcp/tokens`. Creating a token is a
credential change, so it asks for the same re-proof as registering a passkey: send the account password
(or a current second-factor code) in the `X-Step-Up-Proof` header, or complete the step-up with the
identity provider first. An account may hold at most 20 live tokens.

```json
{"name": "laptop", "level": "read", "days": 30}
```

The response carries the token once, in the form `rpm_...`. The portal stores only a hash, so a lost
token cannot be shown again; revoke it (`DELETE /api/me/mcp/tokens/{id}`) and create another.
`GET /api/me/mcp/tokens` lists the account's tokens and when each was last used. Administrators can
list and revoke the tokens of any account but never see a token value.

Tokens end with the secret they were issued under. Changing, resetting or setting the account's password,
and unlinking its SSO identity, revoke all of its tokens (recorded in the audit log as done by the
system, with the reason). Signing out everywhere does not: tokens are not sessions and are revoked on their
own. Restoring a backup revokes every token.

A token is checked again on every call. It stops working when it is revoked or expires, when the
account is disabled or expired, or when the account's unit no longer allows MCP. The level in force is
the lower of the token's level and the unit's current level. Machine API tokens are not accepted.

### Tokens that never expire

In a unit whose lifetime limit is "no limit" (`0`), the token request may carry `"never": true` instead of
`days`; the token then has no end date and is shown as "Never". Lowering the unit's limit later still applies
to it: a token is only honored until its creation time plus the unit's current limit. The same page in the
portal, `/connect`, walks through connecting each assistant and creates, lists and revokes tokens.

## Connect by address only (OAuth)

Clients that only ask for an address need no token. The connect page (`/connect`) has a guide for each of
these, grouped as chat apps and developer tools, with the common ones featured and the rest behind a
"More" toggle:

- Chat apps: Claude, ChatGPT, WorkBuddy, Cherry Studio, Gemini (US-only, 18+, personal Google account,
  English only), Mistral Le Chat, Perplexity, Chatbox, Msty Studio, Open WebUI, LM Studio, AnythingLLM.
- Developer tools: Claude Code, VS Code (Copilot), OpenAI Codex, Cursor (Grok Build), Gemini CLI, Trae,
  Cline, Qwen Code, Kimi CLI, CodeBuddy, Windsurf, JetBrains IDEs (AI Assistant), Zed, Roo Code, Kilo Code,
  Kiro, Warp, opencode, Goose, Visual Studio, Android Studio (Gemini) and GitHub Copilot CLI.
- Any other MCP client: each group ends with a protocol-level guide (Streamable HTTP, OAuth 2.1 with
  discovery from the address, or an `Authorization: Bearer` header).

A client that has only one sign-in path (for example LM Studio, token only, or Chatbox, OAuth only) is
marked unavailable on the connect page when the unit disallows that method.
 Paste `https://<portal-host>/mcp`. The client finds the rest by itself, opens
the portal in the browser, you sign in and choose Allow, and the client is connected at the level your
unit allows (`read` or `account`). Approving asks for your password or a second-factor code, like
creating a token.

The connection stays alive while it is used: each use renews it, and if it is not used for as long as
your unit's token lifetime (90 days by default), you are asked again. A unit with no limit never asks again: the connection lasts until it is disconnected. On the connect page, **Connected & tokens**
(`/connect?tab=manage`) lists each one with its level and last use, and Disconnect ends it at once.
Administrators see and disconnect them in the same list as tokens. Nothing is pasted, so there is
nothing to leak.

If an app reports that it cannot sign in, check the address it was given: the portal publishes https
addresses in its metadata only when the Public URL is set (Manage, General) or the proxy in front of it is a
trusted proxy that forwards the scheme. Without either, the portal-wide MCP page shows a warning that the
address apps would be sent to is plain http.

For the technical side, the portal publishes `/.well-known/oauth-protected-resource` and
`/.well-known/oauth-authorization-server`, registers clients at `POST /oauth/register`, and supports the
authorization code flow with PKCE (S256), refresh tokens that rotate on every use, and
`POST /oauth/revoke`. All of it answers 404 while the portal-wide switch is off.

## Configure a client

The URL is `https://<portal-host>/mcp` and the credential goes in an `Authorization` header.

Claude Code:

```sh
claude mcp add --transport http report-portal https://portal.example.com/mcp \
  --header "Authorization: Bearer rpm_your_token"
```

Cursor (`~/.cursor/mcp.json`):

```json
{
  "mcpServers": {
    "report-portal": {
      "url": "https://portal.example.com/mcp",
      "headers": { "Authorization": "Bearer rpm_your_token" }
    }
  }
}
```

## Limits

Each token may make 120 calls a minute, run tools included (a built-in value), on top of the per-source request ceiling the
machine API has. A browser page on another origin is refused with 403: the endpoint is for clients that
send the header themselves. `last used` on a token is updated at most once a minute.

A reverse proxy in front of the portal must pass the `Authorization` header through and must not
buffer or rewrite the response body.
