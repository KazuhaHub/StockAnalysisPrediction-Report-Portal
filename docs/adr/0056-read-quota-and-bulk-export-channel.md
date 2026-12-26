# ADR 0056 — Daily read quota and a sanctioned bulk channel

**Status: Accepted** (owner, 2026-12-26). Builds on ADR 0022 (OU tree), ADR 0046 (reader report export),
ADR 0050 (MCP server) and ADR 0054 (one permission model for the machine API and MCP). Needs a
declared migration step (ADR 0035). The owner approved the column and the side table on 2026-12-26.

## Context

On 2026-12-26 one reader account read 4,460 distinct reports in a day, about a quarter of the
library, through its own MCP token: a script on a cloud host walking report ids in order, 3,244
reads in one hour. The account's earlier days were between 1 and 32 reads an hour. Nothing was
bypassed. The account was signed in, had consented to the OAuth client, and every read is in the
audit log. The portal simply has no limit on how much one account may read.

Two different things are wanted, and they must not be confused:

- **MCP is a sanctioned channel.** A reader asking an assistant about a stock is the intended use.
- **Taking the library out in bulk is not ordinary reading**, whichever channel carries it, and
  **wrapping the browser session as a private machine interface** (a copied session cookie in a
  script, a self-made MCP server in front of the web API) is not a sanctioned channel at all.

The second cannot be told apart from a browser by inspection: a script holding a valid session and
sending browser headers is, to the server, a browser. What the server can always count is how much
an account reads. So the design rests on a per-account limit that no disguise avoids, and adds a
proper way to take reports in bulk so that readers with a real need are not pushed into scripting.

The owner's constraints (2026-12-26): readers must not be over-restricted; whether a limit applies
and how large it is are an administrator's choice; a unit can be exempt; the default is 300 a day.
Web reads over the two weeks before the incident peaked at 91 distinct reports for one account in
one day, so 300 is out of reach of ordinary reading.

## Decision

### 1. Daily read quota

**What is counted.** Distinct reports whose body was served to an account in one panel-timezone
day. Reading a report a second time the same day is free, so re-opening, paging through a long
report over MCP and exporting a report to PDF after reading it cost nothing extra. Lists, search
results, timelines and symbol lookups are not counted: they carry no body.

The stock page's hover and neighbour prefetch does carry a body, so it counts, as it has always
been written to the audit log as a read. Serving it uncounted would hand a script the header that
switches the quota off; the 91-a-day peak the default was set against already includes it.

**Which channels.** Every channel that acts as an account shares one counter: the browser session
API, account tokens on `/mcp` and on `/api/v1`, and app bridge tokens (they act as the account
that opened the app). Machine tokens are not counted: they belong to the operator's own
integrations (the Dify workflows read reports before generating), not to a reader. Share links are
not counted against anyone who opens them; they keep their own guard (ADR 0049). Creating a link
charges the report to its sharer like a read, so a link is not a way around the limit. Administrators (`PermManage`)
are not governed, as in ADR 0046.

**Limit reached.** The read that would be the account's `limit + 1`th distinct report is refused
with 429 `{"error":"read_quota","code":"read_quota","limit":N,"used":N,"resets_at":"<UTC>"}`.
Reports already read that day stay readable. Over MCP the tool answers with the same facts in
words and names the export tool. The reader page shows the reason, when the quota resets and a
link to Export when the unit allows it.

**Before the limit.** From 80% the SPA shows a one-line notice once a day, and MCP tool results
carry a short trailing note. Nothing is refused before the limit.

**If the counter cannot be read or written**, the read is served and the failure logged. A broken
counter must not take reading down; the audit row is still written, so nothing is lost for review.

### 2. Policy: one OU value, inherited

One nullable column on `user_groups`, resolved with the nearest-explicit-value resolver the other
OU policies use:

| column | type | meaning |
|---|---|---|
| `read_daily_quota` | INTEGER | NULL inherit, 0 unlimited, N > 0 at most N distinct reports per user per day |

The Default OU may not inherit and is normalised to 300 at boot and on restore, as
`ensureDefaultExportPolicy` does for export. Bounds: 0, or 10..100000. The console is a
"Reading limit" section beside reader export on the admin Export page: the OU tree, one
`InheritField` with a "no limit" switch and a number, showing own value, effective value and
source OU. A policy change is audited like the other OU policy edits.

"Whoever has the permission is not limited" is therefore a unit set to no limit, not a new role
permission: who may take data in bulk follows the organisation, and reader export already works
this way.

### 3. Counting store

**A side table**, `report_reads_daily(username, day, report_id)`, primary key on all
three, `day` the panel-timezone civil date. A read does one `INSERT … ON CONFLICT DO NOTHING` and,
only when the row is new, one `COUNT(*)` for `(username, day)`. Rows older than 7 days are removed
by the existing cleanup loop. Deleting an account deletes its rows. The table travels in a backup
like any other; a restore therefore keeps the day's counts.

The once-a-day signals of section 6 are marker rows in the same table (`report_id` 0 and -1, which
no report has), inserted with `ON CONFLICT DO NOTHING`: the insert that wins emits. Counts exclude
them.

**Rejected: counting from `audit_log`.** No new table, but the audit log's retention is an
administrator's cleanup setting, its detail is JSON, and a quota check would have to scan the
largest table in the database on every read. Not recommended.

The count and the insert are one transaction serialised per account (the account's user row is
locked on Postgres; SQLite has one connection), as a reader export's quota check is. Unserialised,
fifteen parallel requests on one token were served some 2,000 reports against a limit of 300.

### 4. Bulk export over MCP

Reader export (ADR 0046) is the sanctioned bulk channel, with its own switch, per-export maximum
and daily quota per unit. It becomes reachable from an assistant, so a client with a real bulk need
has no reason to loop over `get_report`:

- `start_export` — the report filter the reader export page takes; Markdown ZIP only. Answers the
  task id, the count and what remains of today's export quota. Refusals carry ADR 0046's codes.
- `get_export` — status, progress and, once done, a download link.
- `list_my_exports`, `cancel_export`.

The tools are listed only when the caller's unit allows export and the token may act (ADR 0054's
`account` level; a read-only token cannot start one). **The download link** is the existing file
endpoint with a signed, single-task query credential valid for 15 minutes, minted on each
`get_export` call: an MCP client has no session cookie to send, and a link that lived as long as
the file would be a share link by another name. Each download is audited as `export.download`
with `"via":"mcp"`.

An export does not consume the read quota. It has its own, and one audit row per export describes
what left far better than thousands of read rows.

### 5. The browser session API answers browsers

Cookie-session `/api/*` requests must carry `Sec-Fetch-Site: same-origin` (or `none` for a
top-level navigation to a download). A request with another value, or with a session cookie and
no fetch metadata at all, is refused 403 `session_api_browser_only`. Bearer requests are
untouched. Every browser the SPA supports sends these headers; a script has to learn to forge
them. This is a speed bump and is recorded as one: it stops the copied cookie in `requests`, and
it makes any later bypass a deliberate act against a stated rule rather than an accident. It does
not stop browser automation, which the quota bounds.

### 6. Signals to administrators

- `read.quota_reached`: one audit row per account per day, with the count, the channel and the
  address of the read that hit the limit, and one `read.quota_reached` event. The portal has no
  inbox that every administrator receives unasked: the event reaches whoever routed it to their
  inbox or to a webhook, like the other operational events.
- `read.quota_near`: one audit row at 80%, no notification.

Pattern detection (sequential ids, even spacing) is deliberately left out. With a quota in place
its only extra value is catching extraction that stays under the limit, and at 300 a day the
library takes two months to walk; revisit if that is seen.

### Not in this ADR

Watermarking report bodies and exports per account, and terms of use that name automated
collection. Both are worth doing and neither changes anything above.

## Phases

1. Quota: step, counter, enforcement on all three channels, policy console, notices, audit,
   notification.
2. MCP export tools and the signed download link.
3. Fetch-metadata check on the session API.

Each phase ships alone. Phase 1 changes what an unlimited account could do yesterday, so its
release note says so in reader terms.

## Acceptance conditions (each becomes a test)

Which way each guard fails is stated, since a quota that fails the wrong way is either an outage
or no quota.

1. The step adds exactly the column and the table on both drivers; an older dump restores; a fresh
   database and a restored dump resolve the Default OU to 300.
2. A child OU inherits; an override wins; 0 resolves to unlimited; the source OU is reported; NULL
   on the Default OU is refused; out-of-bounds values are refused.
3. Parallel requests on one account never serve more distinct reports than the limit. The 300th distinct report is served and the 301st refused, on each of: session API, `/mcp`,
   account token on `/api/v1`. A read on one channel counts on the others.
4. A report already read today is served after the limit is reached, on every channel.
5. Search, timeline and symbol lookup are served after the limit is reached.
6. A machine token and an administrator are never refused. A share link open changes no counter.
7. The day boundary is the panel timezone's, not UTC.
8. Counter failure: the read is served and an error is logged (**fails open**).
9. `read.quota_reached` is written once per account per day however many refusals follow, and one
   event is raised. A request for several reports that does not fit in what remains is refused
   without it: the account has not reached its limit.
10. MCP: the export tools are absent when the unit disallows export or the token is read-only;
    `start_export` enforces ADR 0046's limits; another account's task id answers not found.
11. The signed link serves the file within 15 minutes and is refused after, for another task id,
    and once export is switched off for the unit (**fails closed**).
12. A session-cookie request without `Sec-Fetch-Site`, or with `cross-site`, is refused; the same
    request from the SPA and a Bearer request are served (**fails closed** for the cookie).
13. Deleting an account removes its counter rows.

## Consequences

Reading gains a ceiling ordinary readers never meet and an administrator sets per unit, including
"none". Bulk need has a channel that is granted on purpose, bounded and audited in one row. A
script behind a browser session is refused where it is naive and bounded where it is not. One
column and one small table join the schema through the migration ledger; the frozen baseline is
unchanged.
