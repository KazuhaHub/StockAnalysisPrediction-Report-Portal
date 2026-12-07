# ADR 0049 — Report share links governed by OU policy

**Status: Proposed.** 2026-12-04. Builds on ADR 0022 (OU tree), ADR 0024 (report versions), ADR 0035
(migrations after a frozen baseline) and ADR 0046 (the OU policy model and the "re-resolve at use"
rule this one reuses).

The number 0049 was used once before, by a forecast proposal that was merged and then reverted; no
file or reference of it remains on `main`. This document is the only ADR 0049.

## Context

A reader who wants to show one report to someone without a portal account has two options today:
export it as PDF or Markdown and send the file, or paste the text. Both leave a copy that the portal
can neither withdraw nor trace, and both lose the charts.

A share link gives the same reach while the portal stays the place the report is read from: the link
can be given a lifetime, revoked, and counted, and it stops working when the person who made it loses
access to the report.

Sharing is also a way to move research out of the organization, so, like reader export, it is
something an administrator grants deliberately, per organizational unit.

This ADR covers one resource, a single report, and one audience, whoever holds the link. Sharing to
portal accounts and sharing application data are separate work; the table below is shaped so that
neither needs another table.

## Decision

### What a link is

A link is a capability: an unguessable token that lets its holder read one report, without an
account, until the link expires or is revoked. It grants nothing else: no other report, no other
version of the same report, no listing, no search, no export.

The link refers to the report; it stores no copy. Re-ingesting a report upserts the same row
(`symbol | date | subtype | title | version`), so a link shows the current text. `version` is part
of that key, so a link to the external edition never reaches the internal one.

### The rule checked on every open

A link is served only when all of these hold at the moment of the request:

1. The token matches a row that is not revoked and not expired. A link created without an expiry
   never fails this on time alone.
2. The report still exists and is not an internal plumbing type (`internalTypes`).
3. The sharer's account exists, is active (`users.active`) and has not passed its own
   `users.expires_at`.
4. The sharer may still share: an administrator (`PermManage`), or resolved `share_allowed` is true.
5. The sharer can still read the report: `viewerScopeSnapshot(sharer)` is re-resolved and applied.
   A `nil` scope is unrestricted; `denyAll` matches nothing.

Access is never frozen at creation. Revoking a version grant, moving the sharer into a restricted OU,
disabling the account or switching the policy off for the OU each withdraw every affected link at
once, without anyone having to find and revoke them.

Nothing shortens a link's lifetime automatically either: lowering `share_max_days` or the
portal-wide ceiling later leaves existing links as they are, links without an expiry included. The
console says so when such a value is lowered, gives the number of links that exceed the new bound,
and links to them filtered, where they can be edited or revoked in bulk.

The same holds in the other direction, and is deliberate: when the condition that withdrew a link is
put back (sharing switched on again, an account re-enabled, a version granted again), the link works
again, however old it is. An administrator who wants a withdrawal to be permanent revokes. The
confirmation for switching sharing off for a unit offers exactly that: a checkbox, on by default, to
revoke the links the change withdraws.

Every failure of 1 to 5, and every error while evaluating them, answers the same response:
`404 {"error":"share_unavailable","code":"share_unavailable"}`. An unknown token, an expired link, a
revoked link and a withdrawn link are indistinguishable from outside, whether or not the link has a
passcode: the five rules are evaluated before the passcode is looked at (see "Order of checks").

### Token

- 32 bytes from `crypto/rand`, base64url, 43 characters.
- The database stores only the SHA-256 of the token, hex encoded. A database dump or backup therefore
  contains no working link.
- Consequence: the URL is shown once, when the link is created. It cannot be shown again; the sharer
  creates another link. This is deliberate and the dialog says so.

### URL shape and transport

The shared URL is `https://<portal>/s#<token>`. The token travels in the URL fragment, which a
browser never sends to a server. It follows that the token does not appear in access logs, proxy
logs or a `Referer` header, with no log scrubbing to maintain.

The SPA route `/s` reads the fragment, moves the token into `sessionStorage` for that tab, and
replaces the address with a bare `/s` (`history.replaceState`), so the token is not left in the
browser's history and a reload of the tab still works. It then calls `POST /api/share/open` with the
token in the JSON body. Using `POST` also means a link-preview crawler that fetches the page does
not open the link and does not inflate the view count.

`POST /api/share/open` reads no session cookie and no Bearer token; the response is identical for a
signed-in and an anonymous caller and carries `Cache-Control: no-store`.

The headers that matter to crawlers and to outbound links belong on the HTML document, not on the
JSON. The SPA shell served for `/s` therefore carries `Referrer-Policy: no-referrer` (overriding the
`same-origin` that `securityHeadersMiddleware` sets for every other page),
`X-Robots-Tag: noindex, nofollow` and `Cache-Control: no-store`.

### What the page shows

The response is a closed list of fields:

`title`, `symbol`, `name`, `date`, `version_label`, `body`, `shared_by` (the sharer's display name),
`expires_at`, `share_id`.

Not included, and not reachable from the page: predictions and forecast verification, live quotes,
the timeline, other versions, comparison, export, any link into the signed-in portal.

Charts that are part of the report body are rendered in the browser as on the reading page
(ADR 0020), with one difference: the shared page never calls the session-only chart cache
(`/api/mermaid-cache`). Left on, that call would fail for an anonymous visitor and, for a visitor who
happens to be signed in, would write cache rows under the visitor's own account.

For the same reason `/s` is mounted as its own root, beside the application and not inside it. The
application root wraps every route in `SiteProvider` and `AuthProvider`, which call `/api/site` and
`/api/me` on mount; a shared page inside them would send a signed-in visitor's session to the portal
and behave differently for them. The shared root takes language and light or dark from the browser.
The shared page makes no request to the portal other than `POST /api/share/open` and static assets.

The page carries a visible watermark: sharer display name, share id and the open time. This is a
deterrent and a tracing aid for screenshots, not a protection; the ADR claims no more for it.

### Passcode (optional)

A sharer may set a passcode of 6 to 72 bytes; the dialog offers a generated one of 10 characters. The upper bound is
bcrypt's input limit, stated in bytes because a passcode may not be ASCII. It is stored as a bcrypt
hash at cost 12, the cost the portal uses for account passwords.

- A servable link that has a passcode, opened without one: `401 passcode_required`.
- Wrong passcode: `401 passcode_invalid`.
- Five wrong passcodes for one link within 15 minutes: `429 passcode_locked` until the window ends,
  for a correct passcode too.

Two costs of the lock are accepted and stated. Someone holding the link can keep legitimate readers
out by guessing wrongly on purpose; the remedy is a new link. It does not go unnoticed: the sharer's and
the administrator's lists mark a link that is locked now (`locked`, read from the guard), and a lock
writes one `share.lock` audit row per link per day, which the administrator sees in the link's
history. And the lock bounds the rate of
guessing, not the total: over a long or unlimited lifetime a short passcode that a person chose can
eventually be found. That is why the dialog generates one by default, and why a passcode is an
addition to the token, never a replacement for keeping the link private.

#### Amendment: a passcode can be viewed again (owner-approved schema, step 0028: `shares.passcode_sealed TEXT`, nullable)

A passcode is a convenience gate in front of a link, not a credential: it is shared next to the link, in
the same message, and the sharer needs it again when they re-send the link. So whoever may manage the
link, its sharer or an administrator, can read the passcode back later. It is stored sealed
(`shares.passcode_sealed`, nullable) with the envelope encryption used for other stored secrets
(`sealSecret`, a data key wrapped by `secret_key`), bound to the row by `"share:<id>"` and `"passcode"` as
the authenticated context, so a sealed value copied to another link does not open. The visitor's check is
unchanged and still runs against the bcrypt hash; the sealed value only feeds the display. The link's
**token stays hash-only and shown once**: nothing here makes a link's address recoverable.

- Written with the hash, in the same statement or transaction, on create, set and replace; cleared with
  it. If the passcode cannot be sealed (no `secret_key`, a keyring that does not open) the request fails
  with a 500, as every other `sealSecret` caller does, and nothing is stored: a hash with no readable
  passcode is the state this amendment ends, and storing one quietly would not say so.
- Read by `GET /api/shares/{id}/passcode` (the sharer, under the same authorisation as editing the link)
  and `GET /api/admin/shares/{id}/passcode` (an administrator). Answer `{passcode}` with
  `Cache-Control: no-store`. A link with no passcode answers 409 `share_no_passcode`; a revoked one 409
  `share_revoked`; one with a hash but no value that opens (made before step 0028, or sealed under a key
  that is gone) 409 `passcode_unrecoverable`, and the page tells the sharer to set a new passcode. No list
  or row carries the passcode or its seal.
- Every reveal writes a `share.reveal` audit row, `{"by":"owner"|"admin"}`, never the value.
- Older links are not back-filled: their passcode exists only as a hash and cannot be recovered.
- Revoking a link clears `passcode_sealed` in the same statement that sets `revoked_at` (single revoke,
  bulk revoke, the policy sweep and the restore sweep). A revoked link's passcode can never be revealed,
  so the sealed value would only linger in the database and in its backups. The reveal read also filters
  on `revoked_at IS NULL`, so a revoke that lands mid-request answers `share_revoked`.
- The data key is obtained before any transaction opens (`Server.dek` may read or create the keyring,
  and a single-connection SQLite pool would deadlock behind an open transaction); create seals inside
  its transaction with that key already in hand (`sealWithDEK`, pure crypto).

These answers confirm that the token is valid and the link servable. That is acceptable: the caller
already holds the token, which alone is 256 bits.

### Order of checks and limits

On `POST /api/share/open`, in this order:

1. **Per-address damping.** 60 requests per minute per client address, using the existing
   `rateLimiter`. The address is `clientIP(r, s.trustedNets)`, the function the login throttle uses;
   an IPv6 address counts by its /64. This limiter drops its whole table under a flood of distinct
   keys, so it is flood damping only; nothing below relies on it.
2. **Token lookup.** SHA-256 of the token, one indexed read. No row → 404.
3. **Per-link open budget.** 120 opens per minute per link; over → 429. It is counted here, before
   the rules, because rule 5 resolves the sharer's scope in a read transaction over the OU tree, and
   that work must not be available without a ceiling to whoever holds a link.
4. **Rules 1 to 5.** Any failure → 404.
5. **Passcode**, when the link has one: locked → 429; over 10 verifications per minute → 429;
   absent → 401; bcrypt compare; wrong → count the failure, 401.
6. **Serve**, increment `views`, set `last_opened_at`, audit.

A 429 from step 3 can be seen for a link that has ended, so it tells the caller that the token once
named a link. The caller holds that token already; a made-up token never reaches step 3.

Steps 3 and 5 use a new in-memory guard keyed by share id, not `rateLimiter`. An entry is created
only after step 2 found a row, so the guard holds at most one entry per existing row, is never
flushed under load, and cannot be reset by sending new addresses or random tokens. `rateLimiter`
could not carry the lock in any case: its only operation counts every call, and the lock must count
failures alone. A restart clears the guard, which only shortens a lock; an outside caller cannot
cause one.

bcrypt is reached only with a valid token for a servable link that is not locked, and at most 10
times per minute per link. A request with an unknown token costs one hash and one indexed read.

Behind a reverse proxy the per-address limit and the audit address are only as good as the
`trusted_proxies` setting: without it every visitor appears as the proxy. The portal already detects
and reports that state (`proxyHint`); the per-link guard does not depend on addresses and is
unaffected.

Creating links: 30 per hour per account (`rateLimiter`, keyed by username), and at most 200 live
links per account. Live is counted in the database as
`revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now)`, so a link without an expiry
counts. A create over the cap answers `429 share_limit`.

### Limits an administrator can change

The numbers above are defaults. They are portal-wide settings stored in `meta` and read on each
request as the login and machine-API limits are (`settingInt`), and add no schema. The lifetime
ceiling needs a small wrapper, because `settingInt` accepts one contiguous range and this setting is
-1 or 1..3650, with 0 invalid.
Each rate and count has a floor and a ceiling, so it can be tuned but not switched off. The one
exception is the lifetime ceiling, which is a policy choice and not a flood protection, and may be
lifted altogether.

| Setting | Default | Range |
|---|---|---|
| Opens per client address per minute | 60 | 10..600 |
| Opens per link per minute | 120 | 10..1200 |
| Wrong passcodes before a link locks | 5 | 3..10 |
| Passcode lock, minutes | 15 | 5..1440 |
| New links per account per hour | 30 | 1..500 |
| Live links per account | 200 | 1..5000 |
| Days an ended link is kept | 30 | 7..365 |
| Longest lifetime anyone may set | 90 days | 1..3650 days, or no limit (stored as -1) |

A change applies to the next request, with no restart. The admin read returns resolved values, so
the form shows what the portal is doing even when nothing was ever saved.

"No limit" on the last setting is what makes a link without an expiry possible at all. It is off by
default. For a non-administrator it has to be chosen twice: here for the portal, and in the policy of
the reader's unit. An administrator is bounded by the portal setting alone, and is the person who
sets it. A stored value that is not -1 or within 1..3650 is read as the 90-day default, never as no
limit.

A link without an expiry is still subject to rules 2 to 5 on every open, so it stops when the sharer
loses access to the report, leaves, or loses the right to share; and it can be revoked like any
other.

A lifetime is how long a link runs before someone has to renew it; it is not a bound on a link's
total age. A sharer may extend their own link, an expired one included, as often as they like, each
time by at most their effective maximum, each time only while they may still share and still read
the report, and each time leaving a `share.update` audit row. A unit limited to 7 days therefore has
links that need a person's attention every week, not links that are gone after a week.

Saving follows the Security page's limits: a value outside its range answers 400 `bad_limit` and
saves nothing, and a change is audited as `policy.change`, target `share` / `limits`, with
`{"limits": after, "from": before}`. The limits have their own endpoint because they are saved from
the Share links page; the Security page gains a link to it inside its limits block.

Not configurable, because each is a property of the design and not a tuning knob: passcode length, the passcode verification budget that bounds bcrypt work, the
audit ceiling per link per day, and the token size. Per-unit behaviour stays in the two policy
values; limits are not per-unit.

### Policy: two OU columns

Filled in from `docs/ou-policy-feature-template.md`.

| Field | Decision |
|---|---|
| Feature | Report share links |
| Policy key | `share` |
| Owner ADR | this document |
| Typed value | `share_allowed` bool; `share_max_days` int, 1..3650, or -1 for no limit |
| Parent inheritance | unset inherits from the immediate parent, continuing to the nearest explicit ancestor |
| Actual tree versus fallback | the actual OU tree, resolved exactly as reader export policy is (ADR 0046) |
| Enforcement points | link create, link open, the policy read that decides whether the UI offers sharing |
| Applicable population | every non-administrator account |
| Resolution mode | nearest explicit value (`nearestOUPolicy`), both columns |
| Unset meaning | inherit from the nearest explicit ancestor |
| Explicit zero | `share_allowed = 0` means not allowed; `share_max_days` has no zero. No limit is -1, a value that cannot arise from an unset column, a failed scan or a zero baseline; 0 is invalid and is read as 1 |
| Top-level Default OU | `share_allowed = 0`, `share_max_days = 7` |
| Unassigned account | Default OU |
| Global ceiling | the portal-wide "longest lifetime" limit (default 90 days), for everyone including administrators. The effective maximum is the smaller of the unit's value and the ceiling, with "no limit" larger than any number |
| Sticky | No. An administrator may allow sharing for one sub-OU and not for its parent |
| Administrators | not governed by `share_allowed`; bounded by the portal-wide ceiling |
| Corrupt or out-of-range value | treated as not allowed / 1 day, with a diagnostic log line |
| OU query fails, parent missing, cycle | fail closed: create answers 403, open answers 404 |
| Unknown or out-of-range stored value | `share_allowed` other than 0 or 1 is read as not allowed; `share_max_days` that is 0, below -1 or above 3650 is read as 1; never broader |
| Feature value query fails | fail closed, as above; the console shows the value as unavailable and disables saving |
| Existing storage reused | no; no existing column has these semantics |
| Write DTO | `{"allowed": bool \| null, "max_days": int \| null}`, `null` meaning inherit, absent meaning unchanged, `-1` meaning no limit. For these two policy values, in every request and response, `null` means only "unset, inherit" and `-1` means only "no limit": the admin read's `own` and `effective`, the write, and the reader's policy read use the same two spellings. Other fields keep their own documented meaning of `null` (`expires_at`, `revoked_at`, `last_opened_at`, `passcode`) |
| Validation errors | `share_days_range` (not -1 and not within 1..3650), `ou_not_found` |
| Proposed-state preview | the console shows, before saving, the effective values the unit and its descendants would get and the number of live links that switching off would withdraw; computed by the same resolver, with no write |
| No-op | a save that changes nothing writes no audit row |
| Bulk descendant impact | the audit detail of a policy change records the count of descendant units whose effective value changed |

Lifecycle: moving an account or an OU, or changing a parent's policy, takes effect on the next create
and the next open, because both resolve the policy at the time of the request. Deleting an OU follows
the OU console's existing rule; no share-specific step is needed. Deleting an account deletes its
share rows with the rest of its per-username state, so a later account reusing the name inherits no
links.

A policy change is audited as reader export policy changes are: `group.change` on the OU, with
`{"field","from","to"}`.

Restore: restoring a backup revokes every link in it that is not already revoked, expired ones
included, since an expired link can be extended. A backup cannot know which of
its links were revoked afterwards, and the audit rows that would say so are replaced by the restore
as well, so there is no way to pick out the revived ones; bringing all of them back would silently
undo deliberate revocations. The restore path sets `revoked_at` on every share row where it is NULL and writes
a `share.revoke` audit row with `{"by":"restore"}` for each, so a link's own history shows why it
ended. This runs only on restore, not at
boot. Sharers create new links; the policy values are restored as they were. An account or an API
token comes back from a restore as it was; a link does not, because its whole purpose is to be
handed to someone outside the portal.

Rollout: the step ships with sharing off for every unit, so applying it changes nothing for any
account. An administrator first allows it for one unit and checks the console and the shared page
there before widening. To back out, switch `share_allowed` off at the units that have it: every
link stops at the next request and no data has to be removed. Rolling the binary back is a
different operation with a different cost (see Rollback).

### Schema (owner-approved 2026-12-04)

One migration step, `restoreRule{olderDumpOK: true}`, both drivers. Its number is the next free one
when the implementation lands; on `main` as of this writing that is `0026`. The approval covers the
shape below, not the number. The frozen baseline
(`baseSchemaStmts()`) is untouched.

```sql
CREATE TABLE shares(
    id             <pk>,
    token_hash     TEXT    NOT NULL,
    resource_type  TEXT    NOT NULL,
    resource_id    BIGINT  NOT NULL,
    created_by     TEXT    NOT NULL,
    created_at     TEXT    NOT NULL,
    expires_at     TEXT,
    revoked_at     TEXT,
    passcode_hash  TEXT,
    views          INTEGER NOT NULL DEFAULT 0,
    last_opened_at TEXT
);
CREATE UNIQUE INDEX idx_shares_token    ON shares(token_hash);
CREATE INDEX        idx_shares_creator  ON shares(created_by, created_at);
CREATE INDEX        idx_shares_resource ON shares(resource_type, resource_id);

ALTER TABLE user_groups ADD COLUMN share_allowed  INTEGER;
ALTER TABLE user_groups ADD COLUMN share_max_days INTEGER;
```

Column semantics, one meaning per representation:

- `resource_type` is a closed Go enum. This ADR defines one value, `report`; `resource_id` is then
  `reports.id`. An unknown value is never served.
- `revoked_at` NULL means not revoked. `passcode_hash` NULL means no passcode. `expires_at` NULL
  means the link has no expiry.
- `share_allowed`: 1 allowed, 0 not allowed, NULL inherit. `share_max_days`: 1..3650, -1 no limit, NULL inherit.
- Instants are RFC 3339 UTC, the form `audit_log.at` uses, so `expires_at` compares correctly as
  text on both drivers. The local civil time that `nowStr` writes is not used.

Applying the step changes nobody's access: every new column is NULL, every OU inherits, and the
Default OU's baseline is "not allowed". `ensureDefaultSharePolicy` writes that baseline (`0 / 7`) at
boot and on restore, next to `ensureDefaultExportPolicy`, not in the step, so an older dump still
restores.

Rollback: an older binary does not ignore the step. It refuses to start on a database whose ledger
records a step it does not know (ADR 0035), so going back to an older binary means restoring the
backup taken before the upgrade. That database has no share table, and so no link. Nothing is
exposed by rolling back. To stop sharing without rolling back, switch it off in policy.

What is deliberately not stored:

- No copy of the report text.
- No plaintext token and no token prefix; the share id identifies a link in the UI and in the
  watermark.
- No per-link free-text note, and no `revoked_by`: who revoked is in the audit log.
- No access-log table; see Audit.

### Retention

A share row is deleted once it has been expired or revoked for the configured retention, 30 days by
default. A link without an expiry is kept until it is revoked. The sweep rides the cleanup ticker
unconditionally, as the application platform's retention sweep does (`platformRetentionTick`), on
its own cadence of once a day. It is not a storage-console target: those ship switched off, and a table
that is new with this feature has no upgrade behaviour to protect.

A link's audit rows are kept under the audit log's own retention, which an administrator controls
in the storage console.

Deleting a report deletes its share rows in the same transaction, on both paths that delete reports:
`DeleteReport` and the cleanup path `deleteReportChunk`. Rule 2 already refuses such a link, so this
is tidiness, not the guard.

### Audit

Seven actions, target type `share`, target id the share id:

| Action | When | Detail |
|---|---|---|
| `share.create` | link created | `{"report_id","expires_at","passcode":bool}` |
| `share.update` | lifetime or passcode edited | `{"by","field","from","to"}`; a passcode change records only `set`, `replaced` or `cleared`, never a value |
| `share.revoke` | link revoked | `{"by":"owner"\|"admin"\|"policy"\|"restore"}`; `policy` is the revoke chosen when sharing is switched off for a unit |
| `share.delete` | row deleted by an administrator | `{"report_id","created_by","state"}`, so the row can be identified after it is gone |
| `share.lock` | a link locks after wrong passcodes | `{"report_id"}`, actor empty, `ip` set; at most once per link per day |
| `share.read` | link served | `{"report_id"}`, actor empty, `ip` from `auditIP` |
| `share.reveal` | a passcode is read back (amendment above) | `{"by":"owner"\|"admin"}`; never the value |

An edit that changes nothing writes no audit row.

`share.read` follows the `<object>.<verb>` convention `report.read` set. It is written once per
link, per client address, per panel-timezone day, and for at most 50 distinct addresses per link per
day; an IPv6 address counts by its /64. Past 50, one row with `{"overflow":true}` is written and no
more that day. Every served open still increments `views` and sets `last_opened_at`.

The open endpoint is reachable without an account, so a row per request, or per address without a
ceiling, would let anyone holding a link grow the audit table without bound. With the ceiling, one
link adds at most 51 rows a day, and the log still answers what it is for: from where was this link
read, and on which days. The de-duplication state lives in the per-link guard (at most 50 addresses
per link), so it is bounded by the number of links; a restart can produce duplicate rows up to the
same daily ceiling.

The ceiling has a cost: someone holding a link can spend its 50 addresses for the day, after which
other readers that day are recorded only by the overflow row and by `views`. That is accepted: the
alternative is a table an outsider can grow at will, and the overflow row is itself the signal that
a link is being read from an unusual number of places.

Failed opens are not audited: they are indistinguishable from scanning and are bounded by the
limits above.

## API

Reader endpoints, cookie session, `requireUserJSON`:

- `GET /api/shares/policy` → `{allowed, max_days}`, the effective maximum after the ceiling, `-1`
  when there is no limit; an administrator gets `allowed: true` and the ceiling.
- `POST /api/shares` `{report_id, days | never: true, passcode?}` → `201 {id, token, expires_at}`,
  `expires_at` being `null` for a link without an expiry. `never` is accepted only when the caller's
  effective maximum is "no limit", and answers 422 `share_days` otherwise. The only
  response that ever contains the token. Order of checks: policy not allowed → 403 `share_disabled`;
  `days` outside 1..max → 422 `share_days` with `limit`; report not readable by the caller, missing
  or an internal type → 404; live-link cap → 429 `share_limit`.
- `GET /api/shares?report_id=` → the caller's own links: `{id, report_id, title, created_at,
  expires_at, revoked_at, has_passcode, locked, views, last_opened_at, state}` where `state` is one of
  `live`, `expired`, `revoked`, `withdrawn` (rule 2 to 5 fails now). A `withdrawn` row carries no
  `title`: the caller may no longer be allowed to read that report, and its title is part of it.
- `POST /api/shares/{id}/revoke` → own links only; another account's id answers 404, never 403.
- `GET /api/shares/{id}/passcode` → `{passcode}` for own links, under the authorisation of an edit (a
  caller who may no longer share answers 403 `share_disabled`); see "Passcode" for the 409 codes.

- `PATCH /api/shares/{id}`, same body as the admin edit → own links only, same rules as the admin edit below
  with the caller's resolved `max_days` as the bound, and only while the caller is still allowed to
  share and can still read the report. This includes extending the caller's own expired link.

Admin endpoints, `requireAdminJSON`; see "Admin console" for their behaviour:

- `GET /api/admin/shares` → every link, paged, sorted and filtered on the server. Rows have the
  reader list's shape, `locked` included, plus `created_by` and the sharer's OU. Parameters: `q`,
  `state` (`live`, `ended`, `all`), `ou` (that unit and its descendants), `sharer`, `report_id`,
  `passcode`, `opened`, the three date ranges, `sort`, `page`.
- `GET /api/admin/shares/{id}` → one link with its sharer, report and current state.
- `GET /api/admin/shares/{id}/history` → that link's audit rows, newest first.
- `PATCH /api/admin/shares/{id}` `{days?: int, never?: true, passcode?: string | null}` → edit
  lifetime or passcode. At most one of `days` and `never`. `days` always counts from the time of the
  request: the new `expires_at` is now + `days`, for a live link and for an expired one alike.
  `never` removes the expiry, under the same condition as at create. `passcode` is a string to set
  or replace it and `null` to remove it. A revoked link answers 409 `share_revoked`.
- `GET /api/admin/shares/{id}/passcode` → `{passcode}`, `Cache-Control: no-store`; 409
  `share_no_passcode`, `share_revoked` or `passcode_unrecoverable` as described under "Passcode".
- `POST /api/admin/shares/{id}/revoke`.
- `DELETE /api/admin/shares/{id}` → ended links only; a live link answers 409 `share_live`.
- `POST /api/admin/shares/bulk` `{action: "revoke"|"delete", ids: [...]}` → at most 500 ids, one
  transaction, answering `{changed, skipped}`. An id with no row answers 404 and changes nothing. A
  `revoke` skips links that have already ended and counts them in `skipped`. A `delete` containing a
  live link answers 409 and changes nothing.
- `GET /api/admin/shares/limits`, `PUT /api/admin/shares/limits` → the eight limits, resolved; see
  "Limits an administrator can change" for errors and audit.
- `GET /api/admin/shares/policy`, `PUT /api/admin/shares/policy/{ou}` → own value, effective value
  and source OU per column, in the template's read shape.

Public endpoint, no authentication:

- `POST /api/share/open` `{token, passcode?}` → 200 with the closed field list, or 404 / 401 / 429 as
  above.

Error bodies carry `{"error": code, "code": code}` plus the limit fields, so the SPA can translate
them.

## Interface

- **Shared page** `/s`: outside the auth gate and outside `AppLayout`. A passcode prompt when
  required, and one message for every unavailable link.
- **Reader**: a Share dialog on the report page and a My shares page; see "Reader side" below.
- **Administrator**: one Share links page under management; see "Admin console" below.

All copy goes through `t()` in `zh-CN`, `zh-TW` and `en-US`. Every surface follows
`docs/frontend-guidelines.md`, is verified at 320, 375, 768 and 1280 px, in light and dark, with
side panels open and with reduced motion, and is shown running on `preview/all` before its pull
request.

## Admin console

### Design rules

The console is assembled from templates the management area already has. It adds one shared
component, described under the table:

| Need | Existing template |
|---|---|
| Per-OU policy next to the feature it governs | `PolicyPage` scope rail (`OUPolicyWorkspace`), as Versions, Security and Forecast use |
| Inherited values | `InheritField`, as reader export policy uses |
| The list | `CardTable` with the `TableView` column menu; cards on phones |
| Less-used filters | the audit console's filter panel interaction (one "Filters" button, a row per condition, Apply) |
| State | `StatusTag` (colour, icon and words) |
| Full record | a detail drawer, as jobs use |
| Destructive actions | `Confirm`, with the button naming the action |

The audit filter panel as it stands knows four text fields with "is" and "is not", and keeps its
time range in a separate control. This console needs choices and date ranges as well. The panel is
therefore generalised into a shared component with typed conditions (text, choice, date range), and
the audit console moves onto it in the same change. That is new shared UI and is the only piece;
copying the panel instead would leave two to drift.

Three rules keep the page simple for an administrator:

1. **The first screen answers one question: which links work right now.** The list opens on live
   links, newest first. Ended links are one click away, not mixed in.
2. **One obvious action per row.** A live link can be revoked. Everything else is in the row menu or
   the drawer.
3. **No second place to look.** Policy, links and history for sharing are all on this page; the OU
   detail page links here instead of repeating it.

The layout follows what administrators already know from comparable consoles: a single list of
shared links with search, a state switch and a revoke action per row, as in Dropbox's and Box's
admin shared-link lists and Notion's published-pages list; and per-unit switches in a tree, as in
Google Workspace's service settings, which the portal's OU policy pages already mirror.

### Page

`/manage/shares`, in the Access group of the management navigation next to API tokens: the page is
about who can reach reports, which is what that group holds. Its navigation entry carries
`readerPage` pointing at My shares, `related` entries for users, versions, exports and audit, and a
`manage.description.shares` key, which the navigation's discoverability test requires. Requires
`PermManage`.

The page is a `PolicyPage` with a new member in its section union. Global scope renders the page's
children; an OU scope renders through `renderOU`, as the run-defaults page does.

```
+-------------+---------------------------------------------------------------+
| Global      |  Share links                                                  |
| ----------- |  [ Search report or person...      ]  (Live|Ended|All) [Filters]|
| v Research  |  ------------------------------------------------------------ |
|     Desk A  |  [] Report            Shared by     State   Expires   Opened   |
|     Desk B  |  [] 600519 Q3 review  Li Wei        Live    in 5 d    12 . 2h  | Revoke  :
|   External  |  [] 000001 Outlook    Chen Yu       Live    in 2 d    never    | Revoke  :
|             |  ...                                                           |
+-------------+---------------------------------------------------------------+
```

**Scope rail (left).** The same rail as every other policy page. Beside it, two tabs (amended
2026-12-06): **Links**, the default, and **Policy & limits** (`?tab=policy`), so the list an
administrator comes for is not pushed down by settings tuned rarely. The rail's choice holds across
both tabs; only the active tab is mounted, and leaving an unsaved policy for the other tab asks
first. A later tab can hold outside sharing channels.

- *Global*: Links shows every link in the portal. Policy & limits holds the eight portal-wide limits
  in an open card, each with its default and allowed range shown, saved through the page's
  `SettingsSaveBar`. The Security page's limits block links to that tab instead of repeating them.
- *An OU*: Links shows the links whose sharer is in that OU or below it; Policy & limits shows the
  unit's compact policy card. The card holds two `InheritField` controls, "Allow share links" and "Longest lifetime", each
  showing own value, effective value and source OU, and one line: "N live links in this unit and below".
  The card is a settings editor like reader export policy: it registers its draft
  (`usePendingSettings`) and saves through `SettingsSaveBar`. When the draft switches sharing off,
  Save first asks for confirmation naming how many links the change withdraws, with the checkbox to
  revoke them (on by default). That number is not
  the list's row count. It is the links that are servable now and would stop: it leaves out links by
  administrators, links already unavailable, and links in descendant units that set their own
  "allowed". The server computes it with the policy resolver, as the proposed-state preview.

The scope is in the URL (`?scope=ou&ou=<id>`), as on the other policy pages. Choosing an OU is the
OU filter; there is no separate one.

**Toolbar.** Three controls, in this order:

- *Search*: report title or symbol, sharer name, or a share id.
- *State*: Live (default), Ended, All. "Ended" covers expired and revoked; the row's tag says which.
  On a phone this folds to a Select (`useNarrow`).
- *Filters*: opens the filter panel with the conditions that are rarely needed: sharer, report,
  passcode, never opened, no expiry, and date ranges (created, expires, last opened) with RangePicker presets.
  The button shows a count when any are applied.

Search, state, scope, filters, sort and page are all in the URL, so a view can be bookmarked and
linked to. Changing scope, state, search or filters returns to the first page. A filtered empty
result says it is the filters and offers to clear them.

**Columns.** Five headlines, plus the pinned action column:

| Column | Shows |
|---|---|
| Report | title, with symbol and version label beneath |
| Shared by | display name, with OU beneath |
| State | `StatusTag`: Live, Expired, Revoked, or Unavailable with the reason on hover. A live link that is locked now shows a lock icon beside the tag, with "Locked after wrong passcodes" on hover, here and on My shares |
| Expires | relative ("in 5 days"), exact time on hover; "Never" for a link without an expiry, which sorts after every dated link on both drivers (the order is spelled out in the query, since the drivers place NULL differently) |
| Opened | view count and last-opened time; "Never" when zero |

Sortable by expires and opened; default order is newest created first. Created time and passcode are
available from the column menu. The share id is an identifier and appears in the drawer only.

"Unavailable" is the display name of the computed `withdrawn` state: the link is neither expired nor
revoked but rules 2 to 5 fail now, for example the sharer lost the version grant. It is resolved for
the rows of the page being shown. It is not a filter, because that would resolve every sharer's
scope for every row of the table.

**Row actions.** A live link shows one button, Revoke, and a menu with Edit. An ended link shows the
menu only, with Extend (expired links) and Delete. Clicking anywhere else on the row opens the
drawer.

**Selection.** Selecting rows replaces the toolbar with "N selected", Revoke and Clear selection.
Delete appears there only when every selected link has ended.

**First visit.** Sharing is off for every OU until an administrator allows it, so the Global list
starts empty. That empty state says so and points at the scope rail: "No share links yet. Sharing is
off by default; choose a unit on the left to allow it."

### Detail drawer

One drawer, three blocks, top to bottom:

1. **Summary**: report (links to the report), sharer (links to the account), state, created,
   expires, passcode yes/no, views, last opened, share id. When the link is unavailable, an alert
   states the failing rule in words.
2. **Actions**: Edit, Revoke, or for an ended link Extend and Delete.
3. **History**: the link's `share.*` audit rows as a timeline (created, edited, opened by IP and
   day, revoked), read through `idx_audit_target`, with "Open in audit log" leading to the audit
   console filtered to target type `share` and this id. The id alone would also match a group or a
   token with the same number; the audit API already accepts a target type, and the console's
   filter gains it.

The drawer never shows the URL. The token is not stored, so an administrator cannot recover or reuse
somebody else's link, and the drawer says that in one line rather than leaving the administrator
looking for it.

### Actions

| Action | Offered on | Effect |
|---|---|---|
| Edit | live link | one dialog, two fields: lifetime (presets 1, 7, 30, 90 days, capped by the effective maximum, plus "Never" when no limit applies) and passcode (keep, set new, remove) |
| Extend | expired link | the same dialog with the lifetime field only; the same URL works again |
| Revoke | live link | the link answers 404 from the next request; final |
| Delete | ended link | removes the row; its audit history stays |

- A live link has exactly one destructive action. Delete is offered only once a link has ended, so
  an administrator never has to choose between two ways of stopping a link.
- Revocation is final. Nothing un-revokes a link, in the console or by restoring a backup: a link
  withdrawn on purpose must not come back, and a new one is cheap.
- Extending is possible until retention removes the row (30 days after expiry by default).
- The token, the report and the sharer cannot be edited. A different report or sharer is a
  different link.
- Bulk revoke and bulk delete run in one transaction and write one audit row per link; the
  confirmation names the count.

### Ways in

- Report page, for an administrator: the Share dialog's link list shows everyone's links for the
  report, with "Manage all" leading here filtered to the report.
- Audit console: a `share.*` row links to the link's drawer.

### Reader side

The reader's surface is deliberately smaller than the administrator's.

- **Share dialog** on the report page (`PopoverOrSheet`: a popover on desktop, a sheet on a phone).
  Lifetime presets bounded by the reader's `max_days` (with "Never" only when no limit applies), an
  optional passcode, and Create. After
  creation the URL is shown once with Copy and the sentence that it cannot be shown again. Below,
  the reader's links for this report with state, views, and Edit and Revoke.
- **My shares**, a user-menu page: the same `CardTable` with Report, State, Expires and Opened, the
  Live / Ended / All switch, and Edit and Revoke. No scope rail, no filter panel, no delete; a
  reader's ended links disappear by retention.

## Guard tests

Each guard fails toward refusing the read.

| Guard | Asserts |
|---|---|
| Uniform refusal | unknown, expired, revoked and withdrawn tokens, each with and without a passcode on the link, produce the same status, the same body and the same header names and values apart from `Date` |
| Withdrawn rows hide the title | the reader list returns no `title` for a link whose report the caller can no longer read |
| Report deleted | after `DeleteReport`, and after the cleanup path deletes the report, the link answers 404 and its row is gone |
| Shared page is self-contained | rendering a shared report with a chart, with a valid session cookie present, issues no request other than `POST /api/share/open` and static assets: no `/api/me`, no `/api/site`, no chart cache |
| Shell headers | `GET /s` answers `Referrer-Policy: no-referrer` and `X-Robots-Tag: noindex, nofollow`; another SPA route keeps `same-origin` |
| Token leaves the address | after load the address bar and history entry are `/s` with no fragment, and a reload still shows the report |
| Scope withdrawn | after the sharer's version grant is revoked, or their OU becomes restricted without the audience, the link answers 404 |
| Account disabled or deleted | the link answers 404; a recreated account of the same name has no links |
| Policy switched off | create answers 403; an existing link answers 404. Saved with "revoke" on, the links are revoked and stay 404 when sharing is switched back on; saved with it off, switching back on restores them |
| Scope or policy read error | the open answers 404 and never a body |
| Closed field list | the 200 response's key set equals the list above; an added field fails the test |
| No plaintext token | after create, no column of the row and no audit detail contains the token |
| Session independence | the open response is identical with and without a valid session cookie |
| Version isolation | a link to one version cannot be made to return another version of the same analysis |
| Internal types | a plumbing report type cannot be shared and is not served |
| Lifetime bound | `days` above the effective maximum, or above the ceiling for an administrator, answers 422 |
| No expiry needs both switches | for a non-administrator `never` answers 422 unless the portal ceiling and the caller's unit are both "no limit"; for an administrator it depends on the portal ceiling alone; with both, the link is created with a NULL `expires_at` and still opens a year later on a moved clock |
| No expiry still ends | a link without an expiry answers 404 once the sharer is disabled, loses the report, or loses the right to share, and is not removed by retention until revoked |
| Ceiling wins | a unit value above the portal ceiling resolves to the ceiling |
| Passcode lock | the sixth wrong passcode inside the window answers 429, and so does a correct one |
| Lock survives a flood | 5,000 opens from distinct addresses with random tokens do not clear a link's lock or its failure count |
| bcrypt is gated | an unknown token, a locked link and an over-budget link each perform no bcrypt comparison |
| Passcode bounds | a passcode under 6 bytes or over 72 bytes is refused at create and at edit |
| Retention runs by default | with every storage-console target off and retention at N days, a link ended N+1 days ago is deleted by the daily sweep and one ended N-1 days ago is not, for the default and for a changed N |
| Zero is never "no limit" | a stored `share_max_days` of 0, and a resolver baseline of 0, both resolve to 1 day; a corrupt portal ceiling resolves to 90 days |
| One spelling | for `share_max_days` and the portal ceiling, every request and response uses -1 for no limit, and null appears only as inherit |
| Live cap counts no-expiry links | an account at the cap with only links without an expiry is refused another |
| Never sorts last | sorting by expiry puts links without an expiry after every dated link on SQLite and on Postgres |
| Renewal is bounded per step | extending a link by more than the effective maximum answers 422; extending within it succeeds repeatedly and writes one `share.update` each time |
| Lock is audited once | repeated locks of one link in a day write one `share.lock` row |
| Audit ceiling | repeated opens from one address in a day write one row; 200 distinct addresses write 50 rows and one overflow row; `views` counts every open |
| Admin gate | every `/api/admin/shares*` route answers 403 to a signed-in non-administrator and 401 without a session |
| No token in admin responses | no admin or reader list, detail or history response contains a token or its hash |
| Revocation is final | editing a revoked link answers 409 and leaves it revoked; no endpoint clears `revoked_at` |
| Edit counts from now | a PATCH with `days: 7` sets `expires_at` to seven days after the request, for a live link and for an expired one |
| Edit bounds | an edit above the resolved maximum (sharer) or above the ceiling (administrator) answers 422 and changes nothing |
| Delete needs an ended link | deleting a live link answers 409 and the link still opens |
| Delete keeps history | after delete the link answers 404 and its audit rows, plus one `share.delete`, are still readable |
| Bulk is atomic | a bulk request containing an id with no row, or a delete containing one live link, changes no row; a revoke containing ended links changes the live ones and reports the rest as skipped |
| OU scope | the `ou` parameter returns links of that unit and its descendants and no others |
| Policy-off confirmation | the count shown before saving equals the number of seeded links that answer 200 before the save and 404 after it, with an administrator's link, an unavailable link and a link in a descendant unit that allows sharing itself all seeded and none counted |
| Restore revokes | restoring a backup that holds a live link leaves it answering 404, with a `share.revoke` row carrying `by: restore` for that link; booting without a restore revokes nothing |
| Backup across the step | a dump taken before the step restores, with sharing off everywhere and no share rows |
| Scope work is bounded | opens past the per-link budget answer 429 without resolving the sharer's scope |
| Audit link is typed | the drawer's audit link returns rows for the share and none for a group or token with the same id |
| Page resets | changing scope, state, search or a filter returns the list to page one |
| One template | the page uses `PolicyPage`, `CardTable`, `StatusTag` and `Confirm`; the existing guard tests (`statusTags`, `confirmations`, `loadingStates`, locale parity) cover it |
| Filters agree with state | each filter and their combination return exactly the seeded rows that match, on both drivers |
| Limits are bounded | each limit refuses a value below its floor or above its ceiling with 400 `bad_limit` and keeps the stored value |
| Limits apply live | lowering the per-link limit takes effect on the next open with no restart; a portal that never saved limits reports the defaults |
| Both drivers | the store paths run on SQLite and, with `TEST_POSTGRES_DSN`, on Postgres |
| Reachability | `scripts/e2e_check.py` creates a link, opens it without a cookie, revokes it and gets 404 |

## Alternatives considered

- **Token in the path (`/s/<token>`).** Simpler to read, but the token then reaches every access log
  and proxy between the reader and the portal, and each of those needs scrubbing. Rejected.
- **Snapshot of the report at share time.** Doubles the stored text for every link and leaves a
  second copy to retract when a report is corrected or deleted. Rejected.
- **Dedicated `report_shares` table.** Saves one text column and costs a second table when another
  resource becomes shareable. Rejected.
- **Storing the token so the URL can be shown again.** Convenient, but every backup would then hold
  working links to restricted research. Rejected.
- **View-count limit per link.** Messaging apps and mail scanners open links on their own; even with
  the `POST` design the number is too easy to exhaust by accident. Deferred until asked for.
- **An audit row per open.** Unbounded growth driven by unauthenticated callers. Rejected in favour
  of the daily row plus the counter.

## Out of scope

Sharing with portal accounts or OUs, sharing a set of reports, sharing application data, PDF
download from the shared page, and any machine (`/api/v1`) surface for links.
