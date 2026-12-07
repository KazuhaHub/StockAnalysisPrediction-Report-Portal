# ADR 0051 — App categories

**Status: Proposed.** 2026-12-07. A plan for later, not scheduled. Builds on ADR 0048 (app order and
per-OU app access) and ADR 0035 (migrations after a frozen baseline).

## Context

The Apps page and the top bar's app launcher list every app a user may open in one flat sequence.
ADR 0048 gave administrators one shared order for built-in and installed apps (`app_order`, edited
by drag in the reorder dialog). There is no grouping: as the app platform ships more apps (built-in
consoles, installed apps, the "Connect an AI assistant" entry from ADR 0050), a flat grid stops
scaling, and an organization cannot say "these are research tools, these are data feeds, these are
administration helpers".

What exists today:

| Capability | State |
| --- | --- |
| One shared order across built-in and installed apps | Yes (ADR 0048, admin only, drag to reorder) |
| Per-OU open/closed per app | Yes (ADR 0048, amended by doc 190) |
| Categories / sections | No |
| A user's own order or favourites | No |

## Proposal

### Categories are an administrator's layout, shared by everyone

- An administrator creates categories (a display name, an order) on the Apps console and assigns each
  app to at most one category. Unassigned apps form an implicit last section ("Other"), so applying
  the change alters nobody's view until a category is created.
- The Apps page renders one section per non-empty category, in category order, with the apps inside
  in the existing ADR 0048 order. A section whose apps are all hidden from the user (closed for their
  OU, missing permission) is not shown at all.
- The launcher keeps its compact grid; it may show category headings when there is more than one
  non-empty category.
- Category names are data, not i18n keys: an organization names its own sections, in its own
  language (the same rule as report categories). One name per category; no per-language variants in
  the first step.
- Reordering stays one gesture: the reorder dialog becomes a two-level list (drag categories, drag apps
  within and between categories), saved as one request that replaces the whole layout, as the ADR
  0048 ordering endpoint does today.

### Out of scope for the first step

- **A user's own order or favourites.** Useful later ("pin to top"), but it is per-user state and a
  different decision (who wins when the administrator reorders). Revisit after categories ship.
- **Per-OU layouts.** One layout for the whole portal; per-OU visibility already comes from ADR 0048.
- **Category icons and colours.**

## Data model (needs the owner's approval before any code)

Additive only, a new migration step, `restoreRule{olderDumpOK: true}`, both drivers:

- `app_categories(id, name, position)` — the sections.
- One nullable column `category_id` on `app_order` (NULL = unassigned), or a separate
  `app_category_members(app_key PK, category_id)` table if the owner prefers not to widen
  `app_order`. Either way, deleting a category moves its apps to unassigned in the same transaction,
  and uninstalling an app removes its membership with its `app_order` row (ADR 0048 cleanup rule).

## Open questions for the owner

1. Widen `app_order` with `category_id`, or a separate membership table?
2. Should the launcher show category headings, or stay a flat grid and leave sections to the Apps page?
3. Is a user's own "pin to top" wanted soon enough to design alongside, or strictly later?

## Tests (when built; each must fail before the code exists)

- No categories: the Apps page and the launcher render exactly as before.
- Apps render under their category headings in category order, apps in ADR 0048 order inside.
- A category with no app visible to the user is not rendered.
- Deleting a category moves its apps to "Other"; uninstalling an app removes its membership.
- The layout save replaces the whole layout atomically; a stale save from a second admin tab is
  refused or wins consistently (decide with the ordering endpoint's current rule).
- Backup and restore round-trip categories and memberships; an older dump restores with none.
