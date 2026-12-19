# ADR 0055 — Home views: display modes, filters, sorting and saved views

**Status: Accepted; all three steps ship together.** 2026-12-18. Builds on
[ADR 0052](0052-configurable-home-card-fields.md) (configurable card items and formulas),
[ADR 0053](0053-account-preferences.md) (preferences that follow the account),
[ADR 0033](0033-per-user-stock-favorites.md) (favourites), [ADR 0031](0031-quote-capabilities-intraday-and-home-cards.md)
and [ADR 0032](0032-session-aware-live-quote-refresh.md) (live prices on the home page).

## Context

The home page shows one card per stock: its newest run of reports, with the items an administrator
configured (ADR 0052). Readers who follow many stocks asked to scan them as a table, to narrow the
list (this week's investment decision reports, only my favourites, only the external edition), and
to sort it by what the cards show (expected return at the current price, rating). The filters that
existed lived in a folded "advanced search" popover and could sort by date only.

The owner approved a clickable prototype on 2026-12-18. Its model: a **view** is a display mode plus
filters plus a sort plus which items show. Views can be saved, personally or for the whole site.

One fact shapes everything below: some values exist only in the browser. The live price comes from a
quote vendor through `/api/quotes`, at most 50 codes a request, and an item whose formula reads
`live` is evaluated in the page (ADR 0052 section 4). The server can filter and sort everything it
stores; it cannot filter or sort by a price it never sees.

## Decision

### 1. One item configuration, three display modes

| Mode | What it is |
|---|---|
| Cards (`cards`) | The existing grid, unchanged. |
| Table (`table`) | One row per card. Columns: name and code (pinned left), the card's items in their configured order (the price item becomes two columns, price and change), the newest report's date, the report categories (hidden by default) and the actions (open, favourite; pinned right). |
| Compact list (`list`) | One line per card: favourite, name and code, the first two formula items, price and change at the end. Below 576 px the items wrap to a second line. |

All three read the same ADR 0052 configuration: a card item is a table column, so an administrator
configures one list, not three. Formula values print exactly as on the cards (same evaluation, same
tones, same "—" for a missing or hidden value).

The table is the shared `CardTable` with `useTableView`: column visibility, order and widths are kept
per browser under `rp.table.home`, actions are pinned right. On a phone it stays a table instead of
becoming stacked cards (the usual `CardTable` behaviour): the table scrolls sideways inside itself
with the name column pinned, and the page never scrolls sideways. A row of a home table is a stock to
compare against the row above it, which stacked cards make impossible; the compact list is the mode
for reading one stock at a time on a phone. `CardTable` gains `phoneLayout="table"` for this, and
the frontend guidelines name the home table as its user.

### 2. Filters and where each runs

**Basic filters** (step 1), all on stored values, run on the server over every report the reader may
see, before grouping into cards:

- report type: any of several (`rtype`, repeatable);
- report date: a preset (`days` = 7, 30 or 90, counted in the panel timezone with today included) or
  a custom range (`date_from`, `date_to`); a preset is stored as a preset, so a saved "last 7 days"
  moves with the calendar. The control is one date-range picker whose presets are those three
  ranges; clearing it means any date;
- edition (`version`, ADR 0024) and category (`kind`), as before;
- only favourites (`fav=1`): cards whose code is one of the reader's favourites (ADR 0033).

A card is kept when one of its stock's reports matches every basic filter at once; it then shows the
newest matching run, as the home feed always has. The keyword from the search box (`q`) stays in the
address bar and is shown as a removable chip; it is a search, not part of a view.

**Field conditions** (step 2) compare a card item's value. The operators are `gt`, `gte`, `lt`,
`lte`, `eq` on numbers (shown as `>`, `≥`, `<`, `≤`, `=`; `v` is a decimal string, and a percent
item is entered in percent) and `in`, `nin` on enums (shown as "is one of" / "is not one of"; `v` is
an array of the field's values). A number is compared as the card prints it: a percent value times
100, rounded half away from zero to the item's digits (percent 1, price and number 2 unless the item
sets its own), so `= 12.5` matches a card showing `12.5%`. A missing value fails every comparison;
"is not one of" counts a missing value as not one of them, so "rating is not 减持" keeps a stock
without a rating. Conditions are ANDed. A condition on an unknown item, an item this reader may not
see, or with a malformed value is ignored, not refused. The price and change are live items and
can be compared too.

- A condition on an item whose formula does not read `live` runs on the server, over everything,
  with the formula evaluated in Go (`cardformula.Eval`, already shared with the TypeScript evaluator
  through `cardFormulaCases.json`) and the item's hide rules applied, so a hidden value is a missing
  one there as on the card.
- A condition on a live-derived item (the price, the change, or a formula reading `live`) runs in the
  browser over the **live range** (section 3). The editor groups the items as "from the current price
  (live range only)" and "from stored values (all stocks)", and says so under the field, so the
  bound is visible before the condition is added; the chip of a live condition carries a "live"
  badge.

**Sorting** (step 1) is by any column: name, code, newest report date, or any item.

- Stored columns sort on the server over everything. Numbers sort numerically; an enum sorts by its
  position in the field's list of values (ascending follows the list as the administrator ordered
  it); text and dates sort as text. A missing or hidden value sorts last in both directions. Ties
  keep the feed's own order: the newest report first (the oldest first under a date-ascending
  sort). Names and codes compare as text, by code point, not by pinyin.
- Live columns sort in the browser over the live range.
- The default is the newest report date, descending: the feed as it has always been.

### 3. The live range

Live-derived conditions and sorts run over a bounded set of cards, called the live range: the cards
whose code is a favourite or whose newest (matching) report is at most **90 days** old, favourites
first and then newest first, at most **500**. 500 matches the favourites limit; ten quote requests of
50 is what the browser fetches for it, and only while a live sort or condition is active.

- `GET /api/home` sorted by a live column, filtered by a live condition (or with `live=1`) answers
  the live range whole (`liveRange.groups`, with each card's field
  values) together with the cards outside it for the page asked for. The browser fetches the range's
  prices in batches of 50, evaluates, sorts and pages the range itself, and places the cards outside
  it after the range: the server sends the page's share of them (`groups`), in the feed's default
  order. `liveRange` also carries `days` and `max`. Inside the range, a card whose price did not
  arrive sorts with the cards that have no value (last), never by its report-price stand-in.
- A card outside the range shows "no live quote" (未获取实时行情) instead of a price, and its live
  items show nothing in every display mode. The out-of-range cards come after the whole range, in
  the feed's own order (the server places them; the browser does not reorder them).
- Under a live condition the server answers the range only: `groups` is empty, and the cards
  outside the range are not shown, since a condition on a price cannot hold for a card with no
  price. `totalRuns` is the range's size, and the browser counts and pages what passes. When only a
  condition is live and the sort is on a stored column, the server sorts the range by that column
  before answering it.
- While a live sort or condition is active the page says so, above the results: which stocks the
  live columns cover, and that stored-value filters still cover everything.
- The 500 is a constant. The days are a site setting (step 3): `liveDays` in the shared views'
  document, one of 30, 60 or 90, default 90, chosen by an administrator from a view's menu.

Outside a live sort or condition nothing changes: the page asks for the prices of the cards on
screen, whatever their age, as before.

### 4. What a view is, and where it is stored

```json
{
  "mode": "table",
  "sort": {"key": "item:upside", "dir": "desc"},
  "filters": {"types": ["投资决策建议"], "date": {"days": 7}, "version": "", "kind": "", "fav": false},
  "conds": [{"item": "upside", "op": "gt", "v": "10"}],
  "items": ["upside", "rating"]
}
```

Sort keys are `date`, `name`, `symbol`, `price`, `change` (live) and `item:<id>`. `items` is which
items show and in what order, a subset of what the site enabled (ADR 0052's reserved personal
layout); `null` means the site's own list. It is chosen with the "fields" picker (show, hide,
reorder, reset to the site's list) and changes the view only, never the administrator's
configuration: the cards, the table's columns and the compact list's first two items all follow
it. Identifiers are the item ids the layout already has, never labels, so an
administrator renaming an item breaks no saved view; a view naming an item the layout no longer has,
or one this reader may not see, ignores that part.

**The address bar is the current view.** `v=<id>` names the saved view on screen; the view's own
parameters (`mode`, `sort`, `dir`, `rtype`, `days`, `date_from`, `date_to`, `version`, `kind`,
`fav`, `cond`, `items`) appear only when the view on screen differs from the saved one, which is
also what marks it "modified, not saved". A condition is written `cond=<item>:<op>:<value>`, the
value of `in`/`nin` as a JSON array; `items` is a comma-separated list. A plain `/` opens the view
chosen below. There is no separately remembered "current view": the step-1 preference `home.view`
never shipped and is gone.

A view document is checked by one validator wherever it is stored: known modes and sort keys, at
most 50 types, dates as `YYYY-MM-DD`, presets 7/30/90, at most 20 conditions and 50 items, names of
1 to 30 characters. Unknown members are ignored, so a value written by a newer build reads on an
older one. No schema change: `user_preferences.v` is already TEXT.

**Personal saved views (step 2)** are a preference, `home.views`, limited to 16 KB: at most 20 views
of `{id, name, view}`, with the reader's default view id in `home.view_default`. The browser keeps
the usual local copies (`rp.home.views`, `rp.home.view_default`) for the first paint. They follow the
account across devices like every preference. A view is the reader's own: nothing about it is
visible to anyone else, and account deletion removes it with the account's other preferences.

**Shared views (step 3)** are a site setting, `meta['home_views']`:
`{revision, default, liveDays, views}`, with a `revision` as `home_card_fields` has (a save naming
an older revision is refused with 409), at most 30 views, and the site default view's id (`""` is
the built-in view). Administrators create, rename, reorder and delete them and choose the
site default. A reader opens a shared view, may change it on screen, and may save the change only
under a new name, as a personal view ("save as"); only an administrator may overwrite a shared view.
The site default cannot be deleted; another view must be made the default first.

**Which view opens.** The reader's default if they set one and it still exists, else the site
default, else the built-in one (cards, no filters, newest first). The built-in view is always first
in the view list, with the id `all`; it is never stored, cannot be overwritten, and "save as" is the
only way to keep a change to it.

**The view tabs.** The saved views are antd tabs, one per view, at the start of the home bar. A
tab's label is the view's name and at most one small icon: the site default carries a house and the
reader's default a star, each named in a tooltip. Nothing else goes inside a label (no group labels,
tags or buttons), so the ink bar measures the name. The open view's tab shows a dot once the view
differs from the saved one. Beside the tabs, in the tab bar's extra content, are the view actions:
while the view is modified, revert and save (where save is not allowed, on the built-in view or for
a reader on a shared view, only "save as new view" remains); a "+" that saves as a new view; and a
⋯ menu, "manage views", which lists the views grouped into shared views and "my views" with the
defaults tagged, then save, save as new view and revert, then rename, copy, set as my default and
delete for the open view, and for an administrator set as the site default, share or stop sharing,
and the live range's days. Save in the menu is disabled with the reason where it is not allowed.
Tabs that do not fit scroll with a fade at the side that has more, like every tab row in the portal;
on a phone the view actions there are the ⋯ menu alone, beside the filter button and the mode.

No database schema change in any step: personal views are account preferences (ADR 0053) and shared
views a site setting.

### 5. API

All on the existing cookie-session SPA API.

- `GET /api/home` gains `rtype` (repeatable), `days`, `fav`, `sort`/`dir` with the keys above (the old
  `sort=date_desc|date_asc` still works), and `live=1`. A live sort key answers the live range
  (section 3); an unknown key falls back to the default order. It also takes `cond` (repeatable,
  the address-bar form above). Unknown parameters are ignored, as before.
- `GET`/`PATCH /api/me/preferences` carries `home.views` and `home.view_default`.
- `GET /api/home/views` answers the shared views document for every signed-in reader (the empty
  document, revision 0, before the first save).
- `PUT /api/admin/home-views` (administrators) takes the whole document with the revision it was
  read at and answers the saved document with the next revision. A stale revision is refused with
  409 `{"code": "stale_revision", "revision": <current>}`; the page then reloads the views and asks
  the administrator to repeat the change. An invalid document is refused with 400
  `home_views_invalid`. Each save is written to the audit log.

### 6. The three steps

1. **Table view, basic filters, column sort.** The mode switcher, the table and the compact list, the
   basic filters with removable chips and the filtered-empty state, and sorting by every column
   (stored on the server, live over the live range). On a phone the filters open in a bottom
   drawer.
2. **Field conditions and personal saved views.** The condition editor (stored on the server, live
   over the live range), the item picker, and saving, renaming, copying, deleting and choosing a
   default among the reader's own views, with the "modified, not saved" bar.
3. **Shared views and the site default.** The site's views and its default, administered on the home
   page itself, the "save as" rule for readers, and the live range's days as a site setting.

## Consequences

- No schema change. `home.views` is larger than any earlier preference; the 16 KB cap keeps a
  preferences read cheap.
- The three steps ship in one release, so no build ever wrote `home.view`; nothing converts it.
- A live sort costs up to ten quote requests per refresh for one reader, and a home answer carrying up
  to 500 cards' values; both only while such a sort or condition is active.
- Sorting by a stored item reads every matching card's field values, not one page's. The values are
  read in two queries, as for a page (ADR 0052 section 8); at the size the portal runs at this is a
  few milliseconds, and the feed already reads every matching report to group them.
- The old "advanced search" popover is replaced by the filter bar. Its keyword field is the search
  box, which it always duplicated. The bar is one row that never wraps: the view tabs, then (in the
  tab bar's extra content) the view actions, a filter button and the display mode as icons. Report
  type, date, category, edition, only favourites, the field conditions, the item picker and the
  sort (one dropdown holding column and direction) are all in the one panel behind the filter
  button, which unfolds under the bar and is part of the bottom drawer on a phone. The sort counts
  as set when it is not the default, newest report first: it then shows as a chip ("sort: … ↓")
  beside the filter chips, removing the chip or "clear all" goes back to the default, and it counts
  on the filter button. A header click in the table sorts as before and shows the same chip. The
  result count is on the line under the chips (frontend guidelines, "Filter bars stay one short
  row").
- The Reports / Favorites tabs above the home list are removed: "only favourites" is the one way to
  see the favourites, as a filter of the feed, and its button carries the favourites count. The old
  address `/?view=favorites` (released since v0.4.66) opens the feed with that filter on and is
  rewritten to `/?fav=1`. Two things the tab had are gone with it: the reader's manual ordering of
  favourites (ADR 0033; the stored order and its API stay), and a favourite with no report, which
  has no card in the feed (it still counts, and the star on its stock page still shows it).
