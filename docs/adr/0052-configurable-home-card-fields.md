# ADR 0052 — Report fields and configurable home cards

**Status: Proposed.** 2026-12-17. Builds on [ADR 0031](0031-quote-capabilities-intraday-and-home-cards.md)
(prices on the home cards), [ADR 0032](0032-session-aware-live-quote-refresh.md) (their refresh),
[ADR 0029](0029-prediction-scoring-deferred.md) and [ADR 0037](0037-forecast-verification-operations.md)
(the prediction ledger), [ADR 0039](0039-forecast-verification-for-readers.md) (who may see a report's
predictions), [ADR 0024](0024-report-versions.md) (report read permission) and
[ADR 0035](0035-migrations-after-a-frozen-baseline.md) (how the schema grows).

## Context

A reader asked for one more number on every home card: the expected return at the current price,
taken from the investment decision report. Building that one line would be quick, but every later
request would need its own code change and release. The owner's direction instead: cards show
whatever an administrator configures, including the live price line itself, which today cannot be
switched off.

"Whatever" breaks into two questions:

1. **What structured data does a report carry?** Today, almost none. The prediction ledger holds
   the investment decision report's prices (expected terminal price, entry price, the price the
   report was written against, the horizon), and nothing else is stored apart from the prose.
2. **How is that data shown?** Which items a card displays, in what order, computed how, coloured
   how, and laid out how across widths.

The first question is a data concern, answered once, and reused by cards, the stock page, export
and MCP alike. The second is a presentation concern of the home page. Conflating them is how a
dropdown of two hard-coded "sources" happened in the first draft of this ADR, so they are separated
here into two objects and two console pages.

## Decision

### 1. Report fields: a data dictionary

A **report field** is a named, typed piece of structured data a report may carry. Administrators
manage the list under *Reports & verification → Report fields* (`/manage/fields`).

| Property | Meaning |
|---|---|
| `key` | Stable identifier, `^[a-z][a-z0-9_]{1,31}$`. Producers write by it and formulas reference it, so it never changes after creation. `live` is reserved. |
| `label` | Display name, free text, editable at any time. Not translated: it is data (open vocabulary). |
| `type` | `price` (yuan), `ratio` (a fraction: 0.15 is 15 %), `number`, `text`, `enum`, `date` (YYYY-MM-DD). Decides validation at ingest and what a formula may do with it. |
| `rtypes` | The report types the field applies to. A value is read and extracted only on these. |
| `source` | Where values come from: `system`, `ingest` or `extract` (below). |
| `enumValues` | For `enum`: the allowed values, each with a semantic tone (`up`, `down`, `neutral`). |
| `rule` | For `extract`: the extraction rule. |
| `internalOnly` | Withheld from restricted external viewers (ADR 0039 §2) wherever the field is shown. Set on the field, not on a card item, so a later consumer cannot leak it. |

**Sources.**

- **System** fields are defined by the portal and read from the prediction ledger at read time,
  never copied: `expected_price` (the `terminal_value` claim), `entry_price` (the `entry_price`
  claim), `report_price` (the set's `emitted_base_fen`) and `horizon_end` (the set's
  `horizon_end`). They always exist, apply to the ledger's report types, and accept only a new label,
  a description and the internal-only flag. Their default names are UI copy, translated in the
  browser; a label an administrator sets is data and shown as written. Copying them would give the ledger's revisions and purges a second
  truth to disagree with. Being the ledger's figures, they follow the forecast reader policy as
  well as internal-only: only a reader the forecast pages answer in full, with no owner scope
  narrowing which prediction sets they see, gets them, on cards and on report pages alike. This
  is deliberately stricter than the forecast pages themselves (which can show a scoped reader the
  sets in their scope): re-deriving that scope per card is not worth a target price reaching a
  reader the forecast pages would refuse. An item whose formula reads a field the reader may not
  see is withheld whole; `report_price`, the stand-in a `live` formula brings, and the horizon
  that rides along with ledger values follow their own fields' visibility too.
- **Ingest** fields are written by the producer: `POST /api/v1/reports` gains
  `"fields": {"target_price": "43.58", "rating": "增持"}`. This is the primary path.
- **Extract** fields are read out of the Markdown body by an administrator-defined rule when the
  report is ingested. They are a bridge for reports whose producer does not yet emit the field;
  ADR 0029 rejected parsing prose as the source of truth for the ledger for the same reason it is
  only a bridge here: an LLM's wording is not stable. Every extracted value records the line it came
  from, and the console shows each field's 30-day coverage so a rule that stops matching is visible.

**Ingest rules.** A `fields` value that is not a JSON object is reported as
`{key: "fields", reason: "not_an_object"}` and read as none. A key that is not in the dictionary, a system key, a key whose field does not
apply to the report's type, and a value that does not parse as the field's type are **not stored and
do not fail the ingest**; the response lists them in `fields_ignored: [{key, reason}]`. A field is
an annotation on a report, and losing a finished report over its annotation is the outcome the
ingest endpoint is built to avoid (as with predictions, ADR 0029 §5.5). An ingested value wins over
an extracted one for the same key; extraction fills only keys the producer did not send.

**Extraction rules.** Two kinds, both run on the body's Markdown:

- `label`: within a section (the lines under the first Markdown heading whose text contains
  `section`, up to the next heading of the same or higher level; empty means the whole body), find
  the first line containing `contains`, and from the text after the first colon that follows it take the first number (`number`;
  a trailing `%` divides by 100 for a `ratio` field, thousands separators are dropped), the enum
  value it begins with (`enum`; the text after an optional colon, up to the first bracket,
  punctuation or space, must equal an allowed value exactly, so "谨慎增持" is a miss, not "增持"), or
  the text after the first colon (`after`, at most 80 runes).
- `regex`: an RE2 pattern with exactly one capture group, applied line by line; the first match
  wins and the capture is parsed as the field's type. RE2 runs in linear time, so an
  administrator's pattern cannot stall an ingest.

The editor dry-runs an unsaved rule on the 20 newest reports of the field's types and shows, per
report, the value or the reason for a miss. Saving offers to re-extract existing reports, which runs
in the background in batches, touches only that key, keeps an ingested value, and writes a row only
if its fields have not changed since they were read, so it never overwrites a concurrent ingest.
A report written or revised by hand in the console runs the extraction rules too, so it carries the
same fields as an ingested one.

### 2. Storage

- **Values live on the report row**, in one new nullable column, `reports.fields TEXT`, holding a
  JSON object keyed by field key:

  ```json
  {"rating": {"v": "增持", "src": "rule", "at": "投资摘要:3"},
   "target_price": {"v": "43.58", "src": "ingest"}}
  ```

  `v` is always a string: decimal numbers are kept as written (never through a float), dates as
  YYYY-MM-DD. NULL means no fields. Keeping them on the row means a re-ingest replaces them with the
  report, deletion and the storage cleanup remove them with it, and backups carry them, with no
  second table to keep in step. The cost is that the column cannot be indexed per key; nothing here
  filters or sorts by a field, and that would be a decision of its own.

  The column is added by migration step `0031`, guarded, nullable and with no back-fill, so an older
  dump restores as is (`olderDumpOK`), as step 0030 does. No other table is added. Nullable rather
  than `NOT NULL DEFAULT ''` for that reason: NULL is what a restored older row is.

- **The dictionary** is a site setting, `meta['report_fields']`, and **the card layout** another,
  `meta['home_card_fields']`. Both carry a `revision`; a save naming an older revision is refused
  (409) so two administrators cannot silently overwrite each other.

### 3. Home cards: display items

The card layout is an ordered list of **display items**, managed under *Site & display → Home cards*
(`/manage/cards`). The built-in `quote` item (price, change, percentage, phase) can be switched off
and moved but not deleted. Every other item is:

| Property | Meaning |
|---|---|
| `label` | What the reader sees, at most 24 runes. |
| `formula` | What is shown (§4). |
| `format` | `percent`, `price`, `number` or `text`. |
| `color` | `sign` (positive and negative tones), `enum` (the field's own tones) or `none`. |
| `hide` | `afterHorizon`: hide once a referenced report's horizon has passed; `maxAgeDays`: hide when a referenced report is older than this (0 = never). |

At most 8 items are enabled. Their order is their priority: the card shows the first `maxVisible`
(§5) and the rest only where there is room for them. Colours are stored as **tones, never colours**: whether a positive tone
is red (A-share) or green (US) is a separate display convention, decided elsewhere.

**Which report a value comes from.** For each referenced key, the card's newest member report
(by date, then id) whose type the field applies to and which carries the key. Members are already
filtered by the viewer's read permission, so a value can only come from a report the viewer may open.

### 4. Formulas

A formula is a restricted arithmetic expression:

- operands: a field key, `live` (the card's live price), a decimal literal;
- operators: `+ - * /`, unary minus, parentheses;
- functions: `abs(x)`, `min(a, b, …)`, `max(a, b, …)`, `round(x)`, `round(x, digits)`;
- at most 200 characters.

A `text`, `enum` or `date` field may only stand alone (`rating`); arithmetic on it is refused. There
are no variables, no string operations, no comparisons and no other functions.

The formula is **parsed into a tree and never evaluated as code**. The server validates it against
the dictionary on save (an unknown key, a misplaced text field or a syntax error refuses the save
with the position) and derives its references; the browser evaluates it, because only the browser
has the live price. The Go validator and the TypeScript parser run one shared table of test cases,
so the two cannot disagree on what a formula means.

Evaluation: a missing operand or a division by zero yields no value, shown as "—". A formula that
references `live` waits for the page's quote batch; if the batch answers without a usable price, it
falls back to `report_price` and marks the figure as of the report date. A refresh that later fails
clears the live figure in the same way it clears the price line (ADR 0031), and the item shows its
marked fallback until prices return.

### 5. Layout: compact, capped, decided before anything late arrives

ADR 0031 reserves the price line at render time so a late quote cannot re-flow the grid. The same
rule extends to items:

- Items are compact "label value" pairs on one line each, placed in a grid whose column count
  follows the card's own width (a CSS container query, so the home grid, favourites and any later
  consumer adapt without code of their own). Values never truncate; a label that does not fit is
  shortened with an ellipsis and shown whole on hover, and the console warns about long labels. A
  `text` item spans the full row and truncates its value instead. A label-over-value layout was
  prototyped and rejected by the owner: it doubled the card's height for the same information.
- The card shows at most `maxVisible` items (default 4), and on phones at most `phoneMax`
  (default 2). The rest are summarised as "+N" (phones: "N more", which opens the stock page).
- Every shown item renders on every card that names a symbol, whether or not it has a value: a
  missing or hidden value is "—", a value waiting for prices is a placeholder of the same size. A
  card's height therefore depends only on the configuration and its own width, never on data, and
  cards in one row line up. A thematic card (no symbol) shows no items.

### 6. The hover expansion

Resting on a card opens its expansion (the existing 0.7 s preview that grows over its neighbours
while the shell keeps its height, so nothing re-flows). The expansion shows the items beyond
`maxVisible` in the same grid, above the newest reports, and states where the values came from
("from the investment decision report of 12-15"), since a tooltip inside a panel opened by hovering
is not reachable. Keyboard focus opens it as today.

### 7. The report page

A report's own page shows a key-data bar under its title: the price item and every enabled item,
uncapped, evaluated against **this report's** values only (not the card's newest member's). A
report page is history: the hide rules do not apply, and a formula over `live` reads the report-date
price and says so. Below it, a folded "All fields" table lists every field the report carries with
its source; an extracted value shows the line it was read from. The internal-only rule applies here as everywhere. Only fields that apply to
the report's type are listed, and a stored value that no longer fits its field (retyped, or a
deleted key recreated under the same name) is not shown anywhere. The block is absent when the
report carries no visible field.

### 8. What reaches the browser

`GET /api/home` gains `cards`, and the two report reads (`GET /api/stock/{symbol}` and
`GET /api/run/{key}`) gain the same `cards` plus the report's own `fields` (each with its value,
source, label, type and, for an extracted value, the line) and `horizon`:

- `cards.items`: the enabled items the viewer may see (an item referencing an internal-only field
  is withheld from restricted external viewers), with their formulas;
- `cards.keys`: the type and enum tones of each key those items reference;
- `cards.maxVisible`, `cards.phoneMax`;
- `cards.today`: the panel date, for the horizon and age rules;
- per group, `fields`: `{key: {v, r, d, h?}}`, the value, its report id and date, and that report's
  horizon when it has one; only for keys an enabled item references, plus `report_price` when a
  formula references `live`.

Switching the price item off and referencing `live` nowhere skips the quote batch entirely.

## Reserved: a reader's own card layout (not built)

Readers may later arrange their own cards. The administrator's list stays the menu: a reader would
hide or reorder items the site enabled, never add a formula or a field. Internal-only and hiding
rules keep applying, so a personal layout cannot show what the site layout would withhold. The
preference would be an ordered list of item ids per account, applied where `cardItems` is resolved,
so the browser keeps receiving one list. An administrator switch, off by default, would decide
whether readers may customise at all. Where the preference is stored is a storage decision for the
owner when this is scheduled.

## Consequences

- One schema change, step 0031 (`reports.fields`), agreed with the owner. Everything else is a site
  setting.
- The prediction ledger runs in dry mode in production; before a card item referencing a system
  field is enabled there, confirm that dry mode still writes the sets this reads.
- Extraction is honest about being fragile: coverage is shown per field, and the console recommends
  moving a field to ingest once its producer can emit it.
- The up/down colour convention is its own setting; this ADR only ever stores tones.
- `internal/app` tests do not compile on macOS (a pre-existing Linux-only file); the Go suite runs
  on Linux.
