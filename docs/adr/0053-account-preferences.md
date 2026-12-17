# ADR 0053 — Personal preferences that follow the account

**Status: Accepted.** Builds on [ADR 0033](0033-per-user-stock-favorites.md) (account-owned rows and the
deletion sweep) and [ADR 0035](0035-migrations-after-a-frozen-baseline.md) (declared migration steps).

## Context

Theme, interface language and reading settings were kept in the browser's localStorage only. The
configurable price colour convention (red up or green up) joined them. A reader who signs in on another
computer or browser got the defaults back every time, and more personal preferences are expected.

The owner approved, on 2026-12-17, a dedicated table for these preferences and a "Personal settings"
page in place of "Account and security".

## Decisions

### 1. One row per account and preference key

`user_preferences(username, k, v, updated_at)`, primary key `(username, k)`, every column NOT NULL TEXT,
added by migration step 0031.

The standing rule prefers a column on an existing table to a new table. A column per preference on
`users` was rejected because the set is open-ended: every new preference would be a schema change, and
`users` is the identity table that every sign-in reads. A single JSON column was rejected because two
devices changing different preferences would overwrite each other's whole document; with a row per key,
each key carries its own `updated_at` and the last write wins per key, not per document.

### 2. The keys are a closed registry in code

`userPreferenceRegistry` (`internal/app/user_prefs.go`) lists every key and what it accepts: `theme`,
`lang` (a BCP-47 shape, so adding a language stays a change to the SPA), `market_colors`,
`reader.font_size`, `reader.font_weight` and `reader.wide`. Values are strings of at most 64 bytes.

- A write naming an unknown key, or a value its rule refuses, is refused whole: nothing in the batch is
  written, and the answer names the key (`bad_preference`).
- A read skips a stored key this build does not know, or a value it no longer accepts. A rollback past a
  newer preference, or a retired one, therefore breaks nothing; the row stays until the account resets it
  or is deleted.
- Adding a preference is one registry entry and one entry in the SPA (`web/src/lib/accountPrefs.ts`). It
  is never a schema change.

### 3. API

`GET /api/me/preferences` answers `{"preferences": {key: value}}` for the session owner.
`PATCH /api/me/preferences` takes `{key: "value" | null}`; null resets a key to its default by deleting
the row. The owner is always the session; no request names another account. Writes are not audited:
like favorites, they are the reader's own display choices.

### 4. The browser copy

The SPA keeps writing localStorage, which paints the first frame and serves pages before sign-in. After
sign-in the account's values replace the local ones; every change is written locally and then sent. A
key the account has never saved keeps the browser's value, and is uploaded the first time it changes.

- A change made while the account is being read wins over that read's answer.
- Writes go one at a time; changes made while one is out are folded into the next, so a burst (a slider
  dragged across its range) leaves the last value in the account.
- When the signed-in identity changes, unsent changes are dropped, and a change that settles later (a
  language whose bundle is still loading) is not sent to the next account.
- The preferences routes are not on the second-factor enrolment wall's allow-list: an account held at
  the wall keeps its browser copy until it has enrolled.

### 5. Lifecycle

Account deletion removes the account's rows in the same transaction as its other username-owned rows, so
a later account with the same username starts from the defaults. A write takes the user-row lock first
and refuses a deleted owner, so it cannot race the deletion. Backups carry the table; a dump from before
step 0031 restores with no preferences.
