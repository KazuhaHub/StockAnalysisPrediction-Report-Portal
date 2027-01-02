# Frontend guidelines

How the portal's web UI (`web/src`, React + Ant Design) is built and reviewed. These rules came out
of a full UI audit and the fixes that followed; most of them are enforced by a guard test, named
beside the rule. Read this before adding a page, a table, a dialog or a setting.

References we measure against: the Google Workspace admin console (settings, directories,
organisational units) and the Cloudflare dashboard (tables, filters, time ranges, analytics).
When in doubt, look at how they solve it before inventing a pattern.

## Principles

1. **One template per pattern.** A UI pattern is fixed once, in a shared component or CSS rule, and
   every instance uses it. When you fix one instance, sweep every route for the others. A
   hand-copied variant is a bug waiting to drift.
2. **Use the library before writing code.** antd, `@dnd-kit` and ECharts already provide disclosure
   motion (Collapse), context menus (Dropdown `trigger={['contextMenu']}`), date presets
   (RangePicker), drag reorder and charts. Wrap them; do not re-implement them.
3. **Demo before PR.** UI work is shown running on the integration branch `preview/all` (every
   in-flight branch merged) before a PR is opened. Verify at 320, 375, 768 and 1280 px, in light and
   dark, with side panels open.
4. **Tests first, review before commit.** Write the failing vitest first. Every diff gets an
   adversarial review before it is committed.

## Text and language

- All UI copy goes through `t()`; keys exist in `zh-CN`, `zh-TW` and `en-US` (locale parity test).
- Only closed, code-defined enums get translated labels. Server-written identifiers and open
  vocabularies are shown as they are.
- Say what a value is, not how the field is stored: "Never" for an empty expiry, never `∞` or
  "blank = never".
- A switch carries no text inside its track; its label and hint say what it does
  (`switchLabels.test.ts`).

## Layout and shape

- **Radii** come from the theme tokens only: `var(--ant-border-radius[-xs|-sm|-lg])`, `999px` or
  `50%` (`radiusScale.test.ts`).
- **No sideways page scroll on a phone.** Tables become stacked cards there (`CardTable`); rows that
  cannot wrap become one swipeable line (`.rp-scroll-row` + `useScrollEdges`) that fades at the side
  with more. A mouse can scroll such a row with its wheel or by dragging; a trackpad's vertical swipe
  still scrolls the page.
- **One content column.** Every page sits in the layout's centred column (`contentMaxWidth` in
  `AppLayout`: 1240 px; the report reader 1440, or 1760 in its wide mode; the console and chat run
  full width); never add a page-level max width of its own. Inside it, a page's bars, chips and
  lists span the whole column so their edges line up; a hero element (the home search box) may be
  a narrower column centred inside it. A card grid therefore never grows past the column, and a
  table wider than the column scrolls inside itself.
- **Filter bars stay one short row.** A list with saved views and many filters (the home feed is the
  model) has one bar that never wraps: the saved views as antd `Tabs` on the left (they scroll when
  they do not fit), and in `tabBarExtraContent` on the right the view actions (revert and save while
  modified, "+" to save as new, a ⋯ "manage views" menu holding the views' groups, defaults and
  actions), ONE filter button with a count badge, and the display mode as an icon-only `Segmented`
  at the button's size, with tooltips and accessible names. Nothing else is on the bar: every
  filter, the primary ones (type, date) included, and the sort (one dropdown holding the column and
  the direction) are in the filter panel. The panel unfolds under the bar with `Expand`
  (`aria-expanded` and `aria-controls` on the button) and is the same element inside the bottom
  drawer on a phone, so the two never drift apart; there the filter button drops its text below
  480 px and keeps its icon, badge and accessible name. Every active filter, and a sort other than
  the default, stays on screen as a removable chip with "clear all" on its own line under the bar,
  shown only when there is one, and counts on the filter button; removing the sort chip restores
  the default. The result count is on the line after. Controls share the default height and an
  8 px gap.
- **An icon-only `Segmented` option has the icon as its label.** Pass the icon and an `rp-sr-only`
  name as `label`, not through `icon`: antd puts a gap after the icon slot, which moves the icon off
  the thumb's centre. Give the track a visible fill (`trackBg: 'var(--ant-color-fill-secondary)'`)
  where it sits on the page background, as a CSS variable so it follows a theme switch.
- **A tab's label is its text and icon, nothing else.** Actions (a ⋯ menu), badges and tags never go
  inside an antd `Tabs` label: the ink bar is sized to the label, so extra content pushes it past the
  text and off the strip's baseline. Put actions in `tabBarExtraContent` or a menu (the home view
  tabs: their actions and tags are in the ⋯ menu beside them). A state dot sits out of the text's
  flow (absolutely placed), so it does not widen the label.
  Indicators, underlines and dividers come from the component (`Tabs`, `Segmented`, menu
  `type: 'divider'`), never from hand-placed borders or pseudo-elements.
- **Card headers wrap.** When a title and its controls do not fit, the controls move to their own
  line (global `.ant-card-head` rule). A title is never squeezed to an ellipsis by its controls.
- **A report's actions are one bar.** Every page that shows a report puts `ReportActions` in its card
  header, ranked by use: Share and Export named, reading settings as an icon, Compare and Edit behind
  More. Its triggers are borderless (`ActionTrigger`) and become icons on a phone; the buttons inside
  the dialogs they open keep their own look. A new report action joins this bar, usually in More.
- **A withheld report body is `ReadQuotaBlocked`.** Once the daily reading limit is reached (ADR
  0056) every view that would show a body shows this panel in its place, from a `429 read_quota`
  (`readQuotaBlock`) or a page response's `read_quota_blocked`; the report's actions go with the
  body, and tabs, timeline and navigation keep working. A per-OU policy section of its own uses
  `OUPolicyConsole`.
- **A report's header is one row.** The title takes the remaining width and wraps onto as many lines
  as it needs; the actions keep their size and stay on the first line, top-aligned, at every width
  (`.rp-doc-card` header rules). On a phone they are already icons, so they fit beside the title. A
  long title never pushes the actions onto a line of their own (`cardFooterLayout.guard.test.ts`).
- **A grid card's footer sits at the bottom.** Cards in a row stretch to the tallest one, so the card
  body is a column and the footer takes `margin-top: auto`: footers line up across a row whatever
  each card holds, including a card with no fields (`.rp-report-card__body` / `__footer`).
- **Segmented controls fold on phones.** Below 768 px (`useNarrow`) a segmented choice of more than
  a few options becomes a small Select, and a labelled toggle becomes icon-only (name kept in
  `aria-label` and `title`), so a card header stays on one line.
- **Every list mode shares the page gutter.** Cards, the compact list and a table start at the content
  column's edge (the layout's padding: 12 px below 768 px), like the bars above them; none is
  full-bleed. The home table's first column keeps its text `--ant-padding-sm` inside its rounded
  container, header and body alike and the pinned column included, while the other columns keep the
  size's own padding (`homeTableInset.test.ts`). Other tables keep antd's padding for now.
- **Side drawers are `SideDrawer`.** Every right-hand drawer uses the shared component and gives its
  own `size` for a wide window; below 768 px it fills the screen and closes with a back arrow, so
  going from one drawer to another never changes the width. antd's `Drawer` is used directly only for
  a bottom sheet or the left navigation (`SideDrawer.test.tsx`).
- **A bottom drawer never outgrows the screen.** A `placement="bottom"` drawer sized to its content
  caps its section with `styles.section: { maxHeight: '90dvh' }` and lets the body scroll
  (`overflowY: 'auto'`, `overscrollBehavior: 'contain'`), so the header and footer stay in view and
  the page behind does not scroll. Check it at 320×568 and at a short landscape height.
- **Phone segmented labels fit 320 px.** A full-width `Segmented` of up to four short options inside
  a phone drawer stays a `Segmented` (the fold-to-Select rule above is for card headers and bars);
  every option reads whole at 320 px: use the short label ("7 天", "7d") and give the full name as
  its `title`.
- **Every picker is built for its largest count.** Design and test each list a reader picks from
  (filter values, fields, views, enum values) at the most the server allows, with 30-character
  names, at 1440, 1024, 375 and 320 px. Past 8 options (`SEARCH_PAST` in `lib/homeView.ts`) it is
  searchable, and a list whose length the data decides (report types, categories) always is: a `Select` with `showSearch` (multiple ones with `maxTagCount="responsive"`, so the
  control stays one row high), or a search box above a list. A long list scrolls in a box of its
  own with a `max-height`, so the controls after it stay in reach (a short list reads whole, without
  one); a menu also never runs past the bottom of the screen. A search box inside a menu leaves the
  menu's own keys alone (Escape still closes it). Seed the limits before a demo instead of judging
  with three rows.
- **A menu is about one thing.** Choosing among many items (the home page's view list) and acting on
  the open item (its ⋯ menu) are two menus, never one long one; an action that cannot apply right
  now (save with nothing changed) is left out rather than shown greyed out, unless its reason is
  the only place that explains a rule (rename on a shared view).
- **Segmented options never touch.** A global rule in `index.css` puts a 2 px gap between the
  options of every segmented control, so a hovered option never merges with the selected one.
- **Alerts never touch their neighbours.** One rule in `index.css` keeps an `Alert` 12 px from the
  content before and after it inside a generic block container: an antd card, modal, drawer, form,
  tab pane or collapse panel body, a spin wrapper, the console page body (`.rp-admin-page-body`), a
  settings panel (`.rp-settings-panel`), or a plain unclassed div (a progress
  block above its Refresh button, a warning under an Add button). A classed layout container
  (`rp-*`, `Flex`, `Space`, `Row`, an inline `display: flex/grid` div) spaces its children with its
  own `gap` and is left to it. An `Alert` sets no margin of its own (`alertSpacing.test.ts`).
- **Forms keep a readable width** (`.rp-settings-panel > .ant-form-item`, 720 px); tables and cards
  use the full width.
- **A detail page ends its breadcrumb with the item's name.** The shell knows the route, not the name:
  the page hands the name it renders its header from to the shell (`useCrumbTail`), and until it has
  it the shell shows no trail, never the shorter one grown later. Console detail pages use
  `AppsBreadcrumb` with the name from the same first-paint data.
- **Back leads the title.** A page reached from a list (a stock, a run, an editor, an app) puts its
  Back button at the top left, before the page or card title, never in the top-right corner.
- **Columns align.** Side-by-side panels start on the same line. A sticky rail's offset is measured
  from its scroll container: in the console the page body scrolls and has no top padding, so the
  rail sticks at `top: 0`; a page that scrolls the window sticks below the app header
  (`var(--rp-header-h)`).
- **Touch targets** are widened on touch screens (`touchTargets.test.ts`).

## Tables

- Every table is a `CardTable` (cards on phones, the antd table elsewhere). The one exception is
  the audit log, whose rows expand in place and which has its own phone card list; it should move
  onto `CardTable` rather than be copied.
- A table whose point is comparing rows across columns stays a table on a phone:
  `CardTable phoneLayout="table"`, scrolling sideways inside itself with the name column pinned
  left and the actions pinned right. The home page's table view is the one such table (ADR 0055);
  the page itself still never scrolls sideways.
- A list table is on the shared table view: `useTableView('<name>', columns, required)` gives it
  kept widths, the column menu and the pinned actions column. Every column has a `key`, a numeric
  `width` and a `minWidth`; the actions column is `key: 'actions'`, `fixed: 'right'`; the table takes
  `columns`, `components` and `className` from the view, with `tableLayout="fixed"` and
  `scroll={{ x: view.scroll.x }}` (+ 32 for a selection or expand column), so its actions stay in
  sight at any desktop width. `UsersPage` is the reference. Only a small fixed grid (a detail
  readout in a drawer or card, a reference table, an editable grid with its own widths) stays a plain
  `CardTable`, and it is named with its reason in `cardTableView.guard.test.ts`.
- List columns are headlines: what the row is about. Identifiers and parameters go behind the
  row's full-record view.
- Column visibility, width-fit and order live in the header: a ⋮ at the end of the header row and a
  right-click on any header open the same menu (`TableView` / `TableColumnMenu`); headers are
  reordered by dragging (mouse, touch after a short press, or Space + arrow keys). Pinned columns
  stay put; action columns are pinned right.
- Column widths are dragged at the header's right edge (or set with the arrow keys on it) and kept per
  table. A drag stops at the column's own `minWidth`, for the column and the neighbour giving way, and
  a width stored below it shows at the minimum. On a phone the cards unpin every column.
- A filtered empty result says it is the filters and offers to clear them (`filtered` /
  `onClearFilters`, `NoMatches`); an empty list is a plain empty state.

### Editable grids

A table whose cells are inputs (the batch rows grid, shared by the batch console and the recurring-task
editor, `BatchRowsEditor`) follows the same table rules plus these:

- **Input columns fill, with a floor.** The input columns share the available width, each at least
  160 px, so a single input column never leaves an empty stretch on the right. When the minimums do
  not fit, the grid scrolls sideways inside itself: the row number and the delete column stay pinned,
  and the page never scrolls sideways. The table's `scroll.x` is the sum of the minimums, or of the
  widths the user gave (`fillScrollWidth`).
- **Long text wraps in the cell.** A text input is an `Input.TextArea` with `autoSize` (1 to 3 lines,
  then it scrolls inside) instead of a wider column. Enter does not insert a newline in a single-line
  input (an input method's Enter is left alone); only a paragraph input keeps it. Number and select
  inputs stay as they are.
- **Widths are draggable, and kept.** The grid reuses the table header's resize handle
  (`TableColumnHeader`). Widths are stored per workflow in `localStorage` as `rp.table.<name>`
  (`useColumnWidths`, the width half of `useTableView`: the same key prefix and `{ widths }` shape,
  without column hiding or reordering, which a grid of inputs must not offer). Storage access is
  wrapped in try/catch; a "reset column widths" action appears once any width was dragged.
- **The grid ends with one blank row**, spreadsheet-style. Typing or pasting into it makes the next
  blank row appear; blank rows are never counted, submitted or exported, and deleting rows still
  leaves one. There is no "add row" button. A paste of several rows expands the grid.
- **Paste is the spreadsheet clipboard format**, never CSV (`parseClipboardGrid`): tab-separated cells,
  rows ending at CRLF, LF or CR. A cell is quoted only when it opens with `"` and the matching closing
  quote (`""` is one quote) is followed by a tab, a line break or the end of the text; anything else
  (`"Big" deal`, an unterminated quote) is literal text, so a stray quote never swallows what follows.
  This is Excel's and Sheets' own quoting, odd cases included: hand-typed text such as
  `"Hello<tab>A<newline>B<tab>5"` followed by a newline is one quoted cell there too.
  One trailing row terminator makes no row; blank rows in the middle are kept so the rows after them
  stay aligned; trailing blank rows are dropped. A comma never splits a cell. In select mode every
  paste is a block from the active cell (text with a tab or line break; a lone value is a 1x1 block),
  each cell checked against its column: a number column takes a number (full-width digits, a leading plus, spaces and `1,234.50`-style thousands separators are normalised; `5%` is not one), a select column only one
  of its options, a single-line column turns line breaks into spaces; anything refused leaves the
  cell as it was, and one notice per paste says how many cells were skipped. In edit mode a paste is the browser's own insert at the caret, except that one trailing
  line terminator (Excel's `abc\r\n`) is dropped and a single-line cell gets its line breaks as spaces. Copy and cut write the Excel format (a value with a
  tab, line break or quote is quoted), through `navigator.clipboard` when it exists; a cut empties the cell only after the clipboard accepted
  the text, and a refusal says so and leaves the cell.
- **Keyboard follows Google Sheets, with a fine pointer on a wide viewport.** A touch screen of any
  width, or a window under 768 px, keeps plain tap-to-edit inputs (in the table layout from 576 px,
  cards below). One cell is active (2px primary outline, `aria-selected`); the grid is `role="grid"`
  on the body table, with `aria-rowindex` / `aria-colindex` and a roving tabindex, so Tab enters it
  once. *Select mode*: click selects (no caret); arrows move; Tab / Shift+Tab move along the row and
  wrap to the next / previous row, and leave the grid past the last / first cell; Delete or Backspace
  clears; Ctrl/Cmd+C, X and V act on the cell; Ctrl/Cmd+Z undoes and Ctrl/Cmd+Shift+Z or Ctrl+Y
  redoes (up to 50 steps of clears, cuts, pastes, row deletes and committed edits, restoring the
  active cell; edit mode leaves undo to the browser); Ctrl/Cmd+Alt+minus deletes the active row (AltGr characters are not shortcuts) (never
  the trailing blank one); Alt+Shift+Up / Down resize it; typing replaces the content and starts an
  edit (an input method composition too: the active editor keeps focus with its text selected, caret
  hidden, so native typing replaces it); Enter, F2 or double-click edit with the caret at the end.
  Escape in select mode moves focus to the grid itself, from where Tab / Shift+Tab leave to the next /
  previous control outside it (focus stays on the grid when there is none) and Enter or ArrowDown return to the active cell. *Edit mode*: Enter
  commits and moves down, Tab commits and moves, Escape restores the value from before the edit.
  Arrows move the caret after an explicit edit (Enter, F2, double-click) but commit and move after a
  typed one. Alt+Enter or Ctrl+Enter adds a line break in a paragraph input; a single-line input never
  gets one. A number cell starts editing only on a digit, minus or dot; a select opens its list, and a
  typed character filters it instead of replacing the text. Moving the active cell scrolls it into
  view and follows it across pages; a paste that changes page focuses its last row. Delete buttons
  and row-height handles are not tab stops (the shortcuts above replace them); the shortcuts are
  spelled out in the hint line and the grid's `aria-description`.
- **Row height is draggable.** The bottom edge of a row's number cell is a handle (pointer drag; a
  keyboard user has Alt+Shift+Up / Down on a cell) from one line to about ten. It reports the row's
  measured height until one is set. A resized row shows its text up to that height without the
  three-line clamp. Heights are not saved: they are kept by row index, shift with a row deletion,
  vanish with a trailing blank row that collapses, and are dropped when the rows are replaced
  wholesale. An editor being edited grows up to ten lines without changing the stored height.
- **On a phone** the grid is the usual stacked cards (`CardTable`); the trailing blank row is the last
  card.

## Loading

- A view's first load goes through `LoadGate` / `LoadingPlaceholder`: the shared loading ring with
  its status line, centred where the view will appear, **from the first frame**, with no delay and no
  fade (a delay is a blank frame, and a fade replays on every Suspense layer a page passes through).
  Every in-app ring's turn is pinned to one clock (`SpinRing`; the boot splash is plain CSS), so when a page's data wait takes over from
  its code wait the ring carries on instead of restarting.
- A table's first load shows skeleton rows in the table's own shape (`CardTable`); a refresh keeps
  the rows under antd's spinner.
- A refresh scopes its spinner to what is being replaced, not the page: switching a report tab spins
  the report card while the tabs and the quote stay usable, and the pressed tab is selected at once.
  A Spin over content taller than the screen adds `rp-spin-tall`, which keeps the ring in view
  (antd centres it in the whole block, far below the fold for a long report).
- No hand-placed large spinners (`loadingStates.test.ts`). Never render defaults as if the server
  had sent them; a failed load says so and offers a retry.
- **Render once; wait only for what is fast and needed.** A view's first paint waits for the one
  fast, local request that carries what it shows (and requests started in parallel with it), and
  renders complete: one page-level loading state, then names and labels as they will stay. Never show
  an identifier (an app id, a publisher id, a key, a slug) as a stand-in for a name that is still
  loading, and never show a generic label a later request will replace. Nothing waits on a remote or
  slow source (a market catalogue, a third-party index): that loads in the background and is
  **additive**: it adds an element (a badge, a button, a banner below the content) and never replaces
  or reflows text already on screen. Data the shell needs on the first frame (the site title and logo)
  is embedded in the served `index.html` as an inert JSON block (`rp-bootstrap`) and read
  synchronously; the background refresh swaps nothing unless the values changed. An answer of any
  kind settles a view, so a failure renders what is known with an inline retry, never an endless
  spinner. `useSettled(answered)` (`lib/useSettled.ts`) gates a view on its requests and stays true
  through later refreshes. Each such view has a test that its first settled render is already final
  (`AppsAdminPage`, `AppViewV2`, `HomePage`, `LinksPage`, `site`).
- **Loading cards follow the saved layout, not the defaults.** A view whose shape comes from a
  server-held, user-arranged layout (the admin overview's dashboard) remembers the last layout it
  was given in `localStorage` under a versioned key (`dashboardLayoutCache.ts`) and draws its loading
  cards in that shape while the request is pending: same blocks, order, sizes and chart types.
  Reads and writes are wrapped in try/catch and the stored shape is validated on read. The cache is
  only a placeholder: the answer replaces it (easing in if it differs), saving updates it, and a
  failed load shows the error, never the cached shape. With no cache, render one neutral
  `LoadingPlaceholder` region that reserves height without imitating specific blocks. Never
  substitute the default layout, and keep the edit entry point disabled until the real layout arrives.

## Feedback, status and confirmation

- Failures go through the notification stack (`notifyError` in `lib/notify.ts`), never
  `message.error` (`notify.guard.test.ts`).
- A status is told by colour **and** icon **and** words: `StatusTag`, never a coloured plain `Tag`.
  `statusTags.test.ts` rejects the status colours (`success` / `error` / `warning` / `processing`)
  on a plain `Tag`; colour names (`green`, `red`, `gold`) slip past it, so review for them.
- Every confirmation is a `Confirm`: the button names the action ("Delete token", not "OK"), Cancel
  is focused, and an irreversible action says so (`confirmations.test.ts`).
- Unsaved changes are guarded: settings pages register their draft (`AdminDraftBoundary`,
  `usePendingSettings`), dialogs use `useFormDraft` / `useLeaveGuard`, and the save bar
  (`SettingsSaveBar`) floats at the bottom of the page while there is something to save. An editor
  that is a page of its own (the recurring-task editor) registers its draft with
  `usePendingSettings` and leaves through the router (Back, a breadcrumb, the browser's back
  button), so `AdminDraftBoundary` is the only thing that asks; after a save it clears the draft in
  the same commit that navigates.

- A create or edit flow that outgrew a dialog is a page of its own under its list (`/manage/tokens/new`,
  `/manage/tokens/:id/edit`), reusing the console shell, with Back at the top left and Steps for the
  stages. One draft lives in the page, so going back from the review keeps what was typed; it registers
  with `usePendingSettings`, and a save clears the draft and the in-flight flag in one `flushSync` commit
  before navigating. A secret shown once (`TokenSecret`) is never put in the URL or kept after the page.

## Motion

- Everything that expands or collapses animates: antd `Collapse` for disclosures (no native
  `<details>`, `disclosures.test.ts`), `Expand` for content below a toggle (folds back from where it
  is if pressed again mid-fold).
- Every animation and transition has a `prefers-reduced-motion: reduce` path.
- Site-wide effects are presets an administrator switches on for everyone in Site settings
  (`lib/siteEffects.ts`), not dated and not a personal choice. Decoration (`HolidaySnow`,
  `HolidayHat`) stays off working pages: home and sign-in only, never clickable, paused when out of
  view. Red and green mean price direction here, so the only red is the hat on the logo.

## Overlays and dark mode

- Overlays (dropdowns, popovers, dialogs, notifications, the column menu) are elevated surfaces;
  in dark mode they also get a 1 px border, since a shadow alone does not separate them from a
  black page.
- The root element carries the page background in both themes, so a scroll that bounces past the end
  of the page shows the page's colour, not white (`pageCanvas.test.ts`).
- Overflowing tab rows never show antd's "…" menu; they scroll and fade (`tabsOverflow.test.ts`).
- Code and payload blocks share `.rp-code` (`codeBlocks.test.ts`).
- A block whose lines must stay whole (a shell command, a document whose identifiers someone may
  compare or retype) adds `rp-code--nowrap`: it scrolls sideways inside itself instead of breaking
  a word. Payloads keep the wrapping default.
- Long machine identifiers shown for reference (UUIDs, key fingerprints, hashes) use `LongId`: one
  monospace line, shortened in the middle with the last eight characters kept, the full value in its
  tooltip and on a copy button. It fills a box its surroundings size (a `Descriptions` item, a
  stretched `Flex` child), never running text or a `Space` item. A value an administrator must
  compare character by character before confirming (a trust review's key or fingerprint) stays
  whole and wraps.

## Price direction colours

Which colour means a rise is a market convention, not a design choice: red up, green down in A-share
style (`red_up`, the default), green up, red down in US style (`green_up`). Painting a move in the
other convention's colour tells the reader the opposite of what happened.

- Every price direction (a quote's change, a candle, a forecast's positive or negative result, a
  bear-to-bull scale) takes its colours from `useMarketTone()` (`lib/useMarketTone.ts`): `up`, `down`,
  `flat`, `of(sign)`, and `tint.up` / `tint.down` for text on a filled chip. Code outside a component
  uses `marketTone(token, convention)` from `lib/marketTone.ts`, the only place red and green are
  mapped onto a direction. No component picks `colorError` / `colorSuccess` or a red or green palette
  step for a direction itself (`marketTone.guard.test.ts`).
- Red and green that mean something other than a price move (failure and success, agreement,
  deletion) keep the semantic tokens and do not follow the convention.
- The convention in force is the reader's choice under Personal settings → Preferences (saved to the account, ADR 0053), else the site default an
  administrator sets under Site settings → Market display (`meta` key `market_colors`, published on
  `/api/site`), else `red_up`. It is never derived from the UI language or the browser locale: a
  reader of any language may follow any market.
- A test of a price colour covers both conventions. The palette tests (`lib/marketTone.test.tsx`,
  `lib/forecastPresentation.test.ts`) cover both themes, contrast included.
- Copy that names a colour ("red is positive") is worded from the convention in force, never fixed
  in the string (`forecast.legend.colors.*`).
- Apps in frames do not receive the convention yet: the bridge passes locale, time zone and theme
  only.

## Checklist for a UI change

- [ ] Uses the existing template; every other instance of the pattern was checked.
- [ ] All copy through `t()`, in all three locales.
- [ ] Price directions use `useMarketTone()`, checked under `red_up` and `green_up`.
- [ ] Verified at 320 / 375 / 768 / 1280 px, light and dark, reduced motion.
- [ ] No sideways page scroll on a phone; nothing overlaps or is squeezed to an ellipsis.
- [ ] Loading, empty, filtered-empty and error states all shown; the view renders once (no id-then-name swap).
- [ ] Tests written first; guard tests pass; reviewed; shown on `preview/all` before the PR.
