# ADR 0025 — Site announcements: rows with an order, a window and an audience

## Context

The portal could show exactly one announcement. It lived in five `meta` keys —
`announcement_enabled` / `_popup` / `_level` / `_title` / `_content` — was edited on one form at
Manage → 站点 → 公告, was published by `siteSettingsJSON`, and was rendered by one component
mounted on the home page alone. That shape has four limits an operator hits in order:

- **One at a time.** A maintenance window and a data-source incident cannot both be up, so the
  second one overwrites the first and the first is simply lost.
- **No order.** With one message there is nothing to order; with several, which one a reader sees
  first is a decision somebody has to be able to make.
- **One popup switch for the whole feature.** "Interrupt people about this" is a property of a
  message, not of the portal.
- **Home only, everyone always.** A notice about the run queue is most useful to somebody looking
  at the run queue, and a notice about one client's data feed is of no use to anybody else.

There is also a disclosure the redesign has to deal with rather than inherit. `GET /api/site` is
registered with **no auth wrapper** (`server.go`) because the login page reads it for the brand
title and logo before anyone has signed in — and the SPA polls it every 60 seconds, including on
`/login`. The announcement text rode along on that payload. With one message meant for everybody
that was untidy; with a message that can be addressed to one OU it is the disclosure itself,
because *who is being told what* is exactly what a targeted announcement reveals.

## Decision

### An announcement is a row, not a setting

`announcements(id, level, title, content, ord, enabled, popup, dismissible, scope, audience,
starts_at, ends_at, created_at, created_by, updated_at)`, plus a side table
`announcement_grants(announcement_id, principal)`. Both are declared in `baseSchemaStmts()` and
arrive on existing databases through `createBaseTables` / `ensureColumns` — additive only, no
hand-written migration, per the project's standing schema rule.

The `display` column was added later, and it is the first change here to go through the migration
ledger (ADR 0035, `migration0005`) rather than the frozen baseline: `display TEXT`, nullable with no
default. It replaces the `popup` boolean as the thing the reader obeys — `strip` (band only), `popup`
(dialog only), `both` — because "band", "popup" and "band and popup" are three states and a boolean
can hold two. `popup` is **kept and kept in sync** (`popup = display != strip`) for one release line,
so a binary rolled back across this change still shows a row where it did; a row written before the
column existed carries NULL, and `displayFrom` derives its mode from `popup`, which makes a
pre-migration backup load untouched rather than needing a back-fill.


The whole column set is declared from the first release that has the table, including the columns
whose write paths open in later phases. A column costs nothing here, and declaring it late would
mean a second DDL change plus a second `ensureColumns` pass for no gain.

`ord` is a sort key and **nothing else**: identity is always `id`. That is what lets the reader key
"don't show again" on `(id, wording)` and therefore lets an operator drag rows around without
re-interrupting everybody who had already dismissed something.

### The reader feed leaves the public endpoint

`GET /api/announcements`, behind `requireUserJSON`, answered with `writeJSONIfChanged` so the
60-second poll settles into an empty-bodied 304. The five keys leave `siteSettingsJSON`, whose key
set is now pinned by a test — the way this regresses is not somebody re-adding
`announcementTitle`, it is somebody adding a sixth field that "obviously" belongs with the
branding.

The reader payload carries `id, level, title, content, display, dismissible, scope, endsAt` and
deliberately **not** `audience`, `grants`, `ord` or `enabled`. Telling a reader that a targeted
announcement exists, even without naming its target, discloses the shape of the OU tree.

`endsAt` is the one piece of scheduling state the reader gets, and it is there for a specific
reason: `startVisiblePoll` stops asking in a hidden tab, so without it a tab left open behind
others would keep painting an incident banner for hours after it was scheduled to come down.

### Audience resolves as a union along the OU chain

Principals reuse the existing encoding — `g:<id>` for an OU, `u:<name>` for one account, built by
`groupPrincipal` / `userPrincipal` — so there is one spelling of "who" in this codebase, not two.

**Resolution is the union of every OU on the reader's chain, and this is the opposite of
`GrantedVersions`.** Both are right for what they model, and the difference must be stated plainly
because anyone reading the grant table will otherwise assume the wrong one:

| | version_grants (ADR 0024) | announcement_grants |
| --- | --- | --- |
| Models | a **right** | a **broadcast** |
| Resolution | nearest ancestor OU with rows wins | union of every OU on the chain |
| Why | a child OU with its own grants must not silently inherit the root's | a notice sent to a parent OU has to reach the subtree, and a child OU having its own must not suppress the company-wide one |

Three consequences are load-bearing:

- **Default-deny is written out**, not inferred. Not an empty `IN ()` (a syntax error on both
  drivers), and never "no filter, so no narrowing" — `ownerScope.where` returns *un-narrowed* for a
  nil scope, so copying that shape in this direction would be a full disclosure.
- **The Default OU is refused as an audience.** `groupChain` always appends it and every
  unassigned account resolves to it, so granting it matches everybody — including every external
  tenant beneath it. `audience='all'` already says that, out loud.
- **Principals are normalized on save.** A hand-typed `u:Alice` stored verbatim would never match
  the lower-cased principal the read path builds: an announcement nobody receives, with nothing
  anywhere to say why. Existence is checked with `UsernameTaken`, which folds case the same way
  `userPrincipal` does, rather than with an exact-match `GetUser`.

The audience is **not** resolved through `viewerScope` / `isRestricted`. Those cost ~19 queries for
a restricted user on an endpoint polled once a minute per visible tab — but the real reason is that
they return "unrestricted" for every admin and every internal account, so deriving an audience from
them would broadcast a targeted announcement to precisely the people it was not addressed to. This
is the ADR 0024 lesson (read permission derived from run permission) in a new place.

**Admins are not exempt from the audience filter**, which is the one deliberate departure from this
codebase's usual "an admin is never narrowed". An announcement is a message, not a permission: an
admin who is not in 华东 does not need 华东's outage popup on every page, and training them to
ignore the band costs more than the diagnostic value.

That exemption is what makes **`GET /api/admin/announcements/preview?principal=…` a requirement
rather than a nicety**, and why it ships with the audience rather than after it. A targeted
announcement fails *silently*: the admin who wrote it cannot see it, and the people who should have
received it do not know to expect it, so "addressed correctly" and "addressed to nobody" look
identical from the console and nobody files the bug. The preview calls `visibleFor` — the same
function the reader's own request calls, over a synthetic principal set — so it cannot drift from
the real answer. A preview that can disagree with what readers actually get is worse than none.
Previewing an OU builds that OU's whole ancestry, because a notice sent to a parent reaches the
subtree; `groupAncestry` is shared with `groupChain` rather than reimplemented beside it.

The rest of the diagnosis lives where it belongs: the management list shows every row with its
audience unconditionally, naming the groups and accounts rather than printing principal strings.

**Audience is mutable from outside this subsystem.** Moving an account between OUs changes what it
receives, and the three paths that do it behave differently: the single-user path audits but does
not bump `session_rev`, the SSO path bumps `session_rev` and kills every session, and the bulk
`set_group`/`clear_group` path audited *nothing at all* — the bulk form of a policy change leaving
no trail, which is the shape of gap only noticed while investigating. That one is fixed here; the
`session_rev` divergence is left alone, because the audience is evaluated at read time on every
request and no OU snapshot is stored on the announcement, so a moved account's feed corrects itself
within one poll either way.

**There is no ceiling on the number of announcements.** A hard limit refuses a save at the moment an
operator most needs to broadcast, to prevent a problem — readers ignoring an overcrowded band — that
refusing does not actually solve. The console warns instead, above five **live** announcements
(enabled and inside their window, not the draft pile, because that is the number readers face), and
the reader side folds the overflow behind a counter. If a runaway script ever makes volume a real
risk, the answer is a rate limit on creation, not a cap on the total.

**An announcement can lose its last recipient after it is saved.** The save path refuses to create a
targeted announcement with an empty audience, but deleting the OU it named produces exactly that
state afterwards: still enabled, still "live", reaching nobody and reporting nothing. Two things
answer it, and both are needed because they cover different paths:

- The console reports **`unreachable`** as a status in its own right, red, with a tooltip saying
  what to do. This is the safety net — it catches the state however it arose, including an account
  deletion, a hand-edited database, or an API caller.
- **`DELETE /api/admin/groups/{id}` refuses with 409 `group_has_announcements`** when the delete
  would orphan an announcement, until the caller passes `?orphans=disable` or `?orphans=keep`.
  `GET /api/admin/groups/{id}/announcements` is the preflight the console reads to show which
  announcements are affected and which of them stop reaching anyone — an OU that is one of several
  recipients orphans nothing, and saying so is the difference between an informative dialog and a
  scary one.

The refusal is at the **API**, not only in the console, and that placement is the decision. A
dialog alone would leave the silent path open to every script that deletes an OU — the same class of
gap as the bulk group-move that recorded no audit line. Neither `disable` nor `keep` is applied by
default: picking one for the operator is picking whether a published announcement quietly stops or
quietly lies, and that is theirs to choose.

Account deletion deliberately does **not** block. An OU is the targeting unit and its deletion is
rare and high-impact; account deletion is routine, already carries a long list of consequences, and
has a bulk path. The `unreachable` status covers it.

**Deleting the thing a principal names must take its grants with it.** Usernames are reusable and OU
ids are reassigned by the database, so a left-behind row is inherited by whoever holds that name or
id next — announcements addressed to somebody who left. `announcement_grants` is therefore swept in
both `Store.DeleteUser` and `Store.DeleteUserGroup`, beside `report_viewers` and `version_grants`.

The guard for this is structural rather than a third hand-written case:
`TestEveryPrincipalTableIsSweptOnDelete` reads `baseSchemaStmts`, finds **every** table with a
`principal` column, seeds a row in each, and deletes an account and an OU. A fourth principal table
added later fails there on the day it is added rather than on the day somebody notices the wrong
person is reading something. (The pre-existing `orphan_test.go` is a hand-written list of table
names, which is exactly the shape that would have let this one through.)

### Time bounds are UTC instants

`starts_at` / `ends_at` are RFC3339 **instants**, compared in UTC, rendered in the reader's own
clock like every other instant in the app (`lib/datetime.ts`). Storing the operator's civil string
would let the panel-timezone setting silently change what a stored row means.

This is the one feature here nobody asked for that is in the first release anyway. With one
announcement, forgetting to take an incident banner down is embarrassing. With several, it is a
screen of stale warnings, and a band that is stale is a band nobody reads — which forfeits the
whole feature. The list also flags an enabled, end-less announcement that has not been touched in
14 days, for the operator who will not set a window.

**An announcement whose end time passes is switched off, and its window is kept.** Before this the
row stayed enabled and the reader feed merely filtered it out, so the console showed a switch that
was on for something nobody could see. `announcementExpiryLoop` now sweeps once a minute and sets
`enabled=0` on every enabled row past its end, writing one `policy.change` line per row with the
`system` actor. Readers notice nothing new — the feed still filters by window on every request, so
the minute between the end and the sweep shows them nothing — and `updated_at` is left alone, as for
the list switch, so an edit dialog open across the sweep does not turn into a stale-save conflict.

The window stays because it is the record of when the announcement ran: a switched-off row with a
past end is listed as **ended**, not as an unpublished draft. Clearing it at the sweep would have
made the two indistinguishable, and would have turned a later re-enable into an end-less
announcement without anyone deciding that. The window is cleared only when somebody turns the row
back on, and the two paths differ on purpose:

- **The list switch** (`PATCH`) shows no window, so switching an ended row on clears its window in
  the same write and says so in its tooltip; the audit line carries the window it had. Keeping the
  window would have the next sweep switch the row off again within a minute. Unlike a plain flip of
  the switch this write bumps `updated_at`, because it changes when readers see the row: an edit
  dialog opened before it must be refused as stale rather than write the old window back. Its WHERE
  repeats the end it read, so a new window another admin saved in between is never wiped (409).
- **The edit form** shows the window, so there an enabled save whose end has passed is refused with
  `announcement_window_ended`, on the server and in the form, and the operator moves or clears it.

The form edits the two ends with two separate pickers rather than one range picker. Either end is
optional on its own, and a range picker could neither commit an end with no start nor clear one end
without the other.

### PATCH for the inline switches; whole-set reorder

Two handler shapes differ from `links`, which is otherwise the template.

**The list's inline switches use `PATCH` of one field.** A whole-row `PUT` is what LinksPage does
and it is safe there, because a link row carries nothing but decoration. Here it would write back
the title, body and audience the browser loaded minutes ago — a disclosure change wearing the
costume of a convenience. For the same reason `Grants` is `*[]string` on the update input: omitted
means *leave the audience alone*, so no partial save can silently empty it.

**Reorder replaces the whole order and refuses an id set that is not exactly the current one**
(409). One check covers two failures: concurrent admins half-overwriting each other, and a page
whose GET failed sending "replace the entire order" from a list it never rendered — the v0.4.35
lesson, one row multiplied by N. It is modelled on `apiRunPresetReorder`, not on `apiLinkLayout`,
which discards `readJSON`'s error and every store error and answers `ok` regardless while the page
swallows it with `.catch(() => {})`.

`updated_at` is `RFC3339Nano` rather than the store's usual `RFC3339` because the editor sends it
back as an optimistic-concurrency token. At second precision two saves inside the same second carry
the same token, and the stale one wins by being second.

Reordering is **not** audited: it is presentation, `links` reordering is not audited either, and a
log line per drag buries the changes an operator actually searches for. Content and switch changes
record `AuditPolicyChange` under `target_type="announcement"`; audience changes record
`AuditGrantChange` with before/after, written after the change lands.

### Dismissal is keyed on (id, wording), in the browser, per reader

The old scheme was one localStorage key holding one FNV hash: it could express one announcement, it
was shared by everybody who used the browser, and `JSON.parse` of it throws.

The replacement is a per-username map from `id` to `{sig, at}`, where `sig` hashes only what the
announcement *says* — level, title, body. So fixing a typo re-notifies (the behaviour all three
locales already promised), while changing the audience, the window, the scope, or the order does
not disturb anyone. Deliberately not `updated_at`, which moves on all of those.

**The signature is computed in the browser, not sent by the server**, and that is what makes the
one-time migration exact rather than approximate: the legacy value came from this same function
over this same shape, so the stored dismissal matches by construction. A Go-side hash would have
had to reproduce `JSON.stringify` plus UTF-16 iteration byte for byte, and a near miss would have
re-fired the popup for every user on upgrade day — the exact thing the migration exists to prevent.

**Garbage collection is by age and count, never by "absent from the current payload".** That
shortcut is wrong in a way that only shows up in production: the feed filters by enabled, by window
and by audience, so "absent" has four meanings and only one is "deleted". An announcement switched
off for a day, one whose window closed overnight, or a reader whose OU moved and moved back, would
all have their dismissals erased and be re-interrupted the next morning.

**"Readers can close it" governs the band, and is read when a dismissal is consulted.** A band
closed while the switch was on used to stay hidden after an operator turned it off, so the readers
who had already closed it, exactly the people the operator was trying to reach again, never saw it.
Off now means no close button and every stored band dismissal ignored. They are ignored rather than
erased, for the same reason garbage collection never trusts the current payload: switching it back
on restores what each reader chose. Nothing is stored while it is off, and a band closed from a
stale payload comes back when the next poll says it may not be closed. The admin console reloads its
own shell's feed after every change, not only its ETag, so an operator who checks their edit sees
the new payload.

**The popup has a switch of its own** ([ADR 0042](0042-separate-strip-and-popup-dismissal.md)). The
band switch was never extended to the popup, because rows default to off and that would have
re-interrupted every reader on every load for every existing popup. Instead `dismissible` was renamed
`strip_dismissible`, and `popup_dismissible` was added, NULL reading as dismissible. Off removes
"don't show again", ignores stored popup dismissals, and keeps "got it" for the page load only.

### One popup dialog per batch, not one popup per announcement

Every eligible announcement is offered in ONE dialog at a time, stacked as the same rows the strip
draws, in the operator's order. An earlier version fired the first eligible and advanced to the next
on close, which made a reader dismiss two modals in one sitting and left popup switches below the
first decorative for that load; the management list had to label those switches to explain a setting
that was silently ignored. One dialog removes both problems: every switch fires, and there is one
answer for one interruption. A two-pane version (titles in a sidebar, the picked one beside it) was
tried and rejected — with two or three short rows to read, a picker is a click the reader does not
need, and the dialog read as a settings panel rather than as a notice.

### Scope is two values, drawn on one surface, with two exclusions

`home` (the home page, the fallback for anything unrecognized) and `app` (every page behind the
login). There is deliberately no path-prefix third value: it would bypass the exclusions below — a
`/chat`-scoped row would render on the mobile chat page whose header is `display:none` precisely
because that surface is stripped to the thread and composer.

**Scope decides WHERE, not HOW.** The strip draws every in-scope row as one list in the operator's
order — `app` rows on every page, `home` rows on the home page — whether or not both kinds are
present. This replaces the earlier two-surface split (a roomy stack for `home`, a band for `app`),
which on the home page painted the two sets in separate boxes with a gap and the fold toggle of one
sitting inside the other. It was one feature cut in half by where its rows happened to show; one
list, one fold, one place is what it should have been.

**One row component, every surface.** `AnnouncementRow` is the only thing that draws an announcement:
the strip and both admin previews (the editor's live render and the "what would this OU see" panel).
Before this the console used antd's `Alert` while the strip used its own markup, so an operator
previewing a row saw a different widget from the one a reader would get.

**The band is neutral and each row is painted with its own level colour.** This reverses the original
"tint the whole band by the loudest announcement" rule, which does not survive a mixed-level strip:
the band took the loudest row's background while each row's icon kept its own level's colour, so a
blue notice sitting under an amber warning read as a mispainted icon rather than as two independent
messages. Per row is also the honest reading of the data — an announcement has a level, the band does
not — and it keeps the icon, the close button and the body text of a row on one palette instead of
three. The band itself is transparent: once rows carry their own surface, a tinted slab behind them
reads as a gray box rather than as the page. The cost is the old signal "this band contains something
loud"; the loud things carry their own colour and are no longer flattened into the band's.

**The popup is one dialog for the whole batch, stacked rows and nothing else.** Every eligible
announcement is offered at once, each the same `AnnouncementRow` the strip draws, rather than one
modal per announcement in turn, which would make a reader dismiss two dialogs in one sitting. Its
title is an icon plus "公告", never the level's internal name ("Success"/"Incident"), which leaked
admin vocabulary into a reader's dialog. The footer acts on the whole dialog: "Got it" silences every
announcement it was showing for the session, "don't show again" silences them all for good — one
interruption, one answer. A reader who wants one to keep surfacing finds it in the strip. There is no
corner close button: the two footer actions are the exits, and a third that duplicates one of them is
a worse choice, not a shortcut.

**The strip folds by default only if the site says so.** The strip originally collapsed to a single
line on the argument that a band on every page is chrome and has to cost what chrome costs — ~36px
against ~150px for three stacked alerts. Seen in use, that argument does not survive: folding hides,
behind a click, something an operator decided was worth interrupting everybody with, and a band that
conceals its own contents is one readers stop trusting. The saving was real and bought the wrong
thing.

Folding is a site-wide switch (`announcement_collapse`, default off) rather than a fixed rule,
because the right answer depends on how many announcements a portal actually runs at once — which
only its operator knows. It rides the site-settings endpoint rather than earning one of its own:
that endpoint merges per field, so the announcements page posts this alone without disturbing the
branding beside it.

**Folding hides the overflow, not the lead, and the reveal is animated.** The visible head keeps its
title AND body — an earlier version truncated the lead to one bare line, which hid the very thing the
operator wanted read; folding is about how many messages show, not how much of one shows. The head is
one row; only the ones after it fold. The overflow collapses with a `grid-template-rows: 0fr⇄1fr`
transition (a height animation that needs no measurement), unmounting once it reaches zero, so a
folded band still costs its folded height in the DOM. The head count is a constant, not a setting.

The popup queue and the strip draw the same in-scope set, so a home-scoped row the strip is showing
is the same row the popup offers; only one modal can ever exist because it is one component mounted
once.

The strip and the popup are suppressed on **mobile chat** (`chatFocus`) and on **the admin
console** (`/manage/*`) whatever a row says. The console is full-bleed with a rail positioned off
the header height, so a band above it adds a scrollbar with nothing to scroll and pushes the rail's
footer off-screen. `AppLayout` has carried a comment saying the console suppresses this banner since
before anything actually did; now it does.

Collapsing the reader to one list did not remove the one-time dismissal migration's requirement: it
**must run over the whole feed**, from the provider, not from whichever reader reads dismissals
first. The legacy key holds a bare hash with no id beside it and is deleted once read, so a consumer
matching it against a partial list — or against nothing, before the first fetch lands — would throw
the dismissal away unmatched and re-interrupt every reader on upgrade day. It refuses an empty list
for the same reason.

### Variables are templates rendered by the reader

A title or body may carry placeholders — `{{now}}`, `{{time:<RFC3339 instant>}}`, `{{countdown:<instant>}}`,
`{{site}}` — with optional `|date` / `|time` / `|datetime` and `|<IANA zone>` on the two time forms.
The stored text is the template; the reader's browser renders it, because only the browser knows the
reader's clock and zone. The server never renders, it validates: a save whose title or body holds a
placeholder the reader could not render is refused with 400 `bad_announcement_variable`, so a typo is
caught by the operator who made it rather than shown raw to everybody. The reader side still leaves an
unrecognised placeholder exactly as written (a row saved before this existed, or a hand-edited
database), because a visible `{{tiem:…}}` gets reported and an empty gap does not.

The grammar lives twice — `announcement_vars.go` and `web/src/lib/announcementVars.ts` — with one case
list mirrored in both test files. That duplication is the price of validating on the server without
rendering there; the editor runs the same check so an operator sees the exact token before the server
refuses it.

Four decisions are load-bearing:

- **Every rendered time is tagged with its full IANA zone name**, e.g. `2026-11-20 22:00 (Asia/Shanghai)`,
  and a zone option must be one. Abbreviations were rejected: `CST` is US Central in the zone database
  and China Standard Time in common usage, and the database has no abbreviation at all for most of
  Asia. A maintenance notice off by fourteen hours is worse than one without a zone.
- **The instant must carry an offset.** A zoneless wall time is exactly the ambiguity the variable
  exists to remove. The editor's picker takes a moment in the operator's own clock and writes it as
  UTC.
- **No variable reads the display window.** `starts_at` / `ends_at` say when the announcement is up,
  not when the thing it announces happens; a maintenance notice is usually posted days before the
  maintenance. Exposing the window as `{{starts}}` / `{{ends}}` would invite conflating the two.
- **The dismissal signature is over the template, not the rendering.** A ticking `{{now}}` or
  `{{countdown}}` therefore never re-interrupts a reader; only a change to what the operator wrote
  does, as before. A row whose text moves with the clock re-renders every 15 seconds; one that does
  not never ticks.

A row saved before this existed that happens to hold a literal `{{...}}` is refused on its next
full save (PUT) until its text is fixed; the switches (PATCH) and delete still work, and the editor
names the offending token. That is deliberate: accepting it would let the same text be saved that a
new row is refused for.

`{{user}}` was considered and left out: an announcement is a broadcast, and personalising it makes
"everyone saw the same notice" untrue for no practical gain. A "next trading day" variable was also
left out — it is ambiguous across exchanges and wrong on ad-hoc holiday changes, where an operator
writing a date is not.

## Consequences

- **Rollback is clean but not lossless.** The five `meta` keys stay on disk — inert, like
  `old_base`/`old_user`/`old_pass` — but the import sets `announcement_enabled=false`, so an
  operator who rolls back sees *no* announcement rather than a stale incident banner they cannot
  take down from the old form. Announcements created after the upgrade are invisible to the old
  binary, and edits made from the old form during a rollback are not re-imported on the way back.
- **`POST /api/admin/settings` keeps its five announcement pointers for one release line.** Nothing
  sends them; they exist so a mid-upgrade rollback still has a working settings save. Delete them
  and their three error codes at the next line.
- **The v0.4 adoption step lives in `upgrade_v04.go`** — one file named for the release line it
  belongs to, deleted whole at the v0.5 boundary along with its single call in `Store.init`, after
  which `requireSchemaBaseline` refuses databases that never ran a v0.4 release. Two details there
  are not incidental: the marker `INSERT` **is** the guard, with no read in front of it (a read plus
  a write is two gates that can disagree, and on a rolling restart against one shared Postgres both
  instances would import); and every `meta` read happens before `Begin`, because SQLite runs on a
  one-connection pool and a query issued inside the transaction would wait on the connection the
  transaction holds — a hang at boot, not an error.
- **Two pre-existing bugs had to be fixed to ship this**, because the feed is the first
  session-backed poll that runs on every page for every reader. `getIfChanged`'s tag map is
  module-level and keyed by URL alone, so on a shared machine the next reader's poll would send the
  previous reader's ETag and be answered 304 — "keep what you have", to a component that has
  nothing; the tags are now dropped whenever the signed-in identity changes. And `conditionalGet`
  threw without calling `noteSessionLost`, so a dead session would leave a targeted announcement on
  screen indefinitely.

### `audience='all'` includes external tenants, deliberately

ADR 0022 tenants resolve through the Default OU, so "every signed-in account" reaches them. That is
the intended reading, not an oversight: the announcements that most need to reach everybody —
maintenance windows, a data source that is down, a scheduled outage — affect an external tenant
exactly as much as an internal one, and an external tenant who is not told is the one who files a
support ticket. `all` means all.

"Internal staff only" is therefore not a third value in the enumeration; it is `audience='grant'` on
the OU that internal accounts belong to, which covers its subtree. That works only where internal
accounts sit in a **named** OU rather than the Default one, because the Default OU is on every
account's chain and is refused as an audience for that reason. A portal that has never organized its
internal accounts into an OU has no way to say "internal only" — that is a real limitation, and the
answer is to create the OU, not to add an enumeration value that would mean something different on
every deployment.

## Not decided here

- **A publicly visible announcement layer** (a maintenance notice on the login page). The data is
  already public today, so making it an explicit switch sounds like a bargain — but it would make
  the widest audience value reach the whole internet, turning every audience bug into an internet
  disclosure. If it is wanted, it belongs on `/api/site` as a separate, explicitly-named
  `loginNotice` scalar, not as a row in this table.
- **Server-side read receipts.** Cross-device dismissal and "how many people saw the maintenance
  notice" are real, but whether to record who read what is a product and compliance decision, and
  it should follow the dismissal semantics settling in practice.
