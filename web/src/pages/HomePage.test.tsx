import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, useLocation } from 'react-router'
import type { ReactNode } from 'react'
import HomePage from './HomePage'
import { ReaderMarketColorsContext } from '../lib/useMarketTone'
import type { Group, HomeResp } from '../api/types'
import { DEFAULT_VIEW } from '../lib/homeView'
import { resetMyViews, saveMyViews, setMyDefault } from '../lib/homeViews'
import { syncAccountPreferences } from '../lib/accountPrefs'
import { App as AntApp } from 'antd'

// The browse feed's version filter (ADR 0024) is how the reports people wrote by hand become a set
// you can ask for rather than something you find one at a time (ADR 0026). What is worth pinning is
// that it appears exactly when the server says there is more than one written form, that choosing
// one reaches the server, and that a filter already in the URL comes back selected — a filter that
// forgets itself on reload looks like it did not work.
//
// The second half of this file is about the live price on each card, and every test there exists to
// hold ONE line: the feed does not wait on a vendor. So the cards are asserted while the batch is
// still in flight, after it fails on a page that already had prices, after an answer that has been
// superseded, and for the bodies and page sizes the endpoint refuses or this build cannot read —
// states a test that only ever resolved the happy path would never visit.

type Deferred = { url: string; resolve: (v: unknown) => void; reject: (e: unknown) => void }

const state: { resp: Partial<HomeResp>; urls: string[]; quotes: Deferred[]; directory: unknown; directorySignals: AbortSignal[]; homeGate: Promise<void> | null; views: unknown; prefs: Promise<unknown> | null } = { prefs: null, views: null, resp: {}, urls: [], quotes: [], directory: { items: [], nextCursor: '' }, directorySignals: [], homeGate: null }
const access = vi.hoisted(() => ({ isOpen: (_key: string): boolean => true }))

vi.mock('../api/client', () => ({
  api: {
    get: (u: string, opts?: { signal?: AbortSignal }) => {
      state.urls.push(u)
      // The quote batch is handed back UNRESOLVED so a test can hold it open. That is the only way
      // to assert what the page looks like while a vendor is being slow, which is the state this
      // feature is judged on.
      if (u.startsWith('/api/quotes')) {
        return new Promise((resolve, reject) => {
          state.quotes.push({ url: u, resolve, reject })
        })
      }
      if (u.startsWith('/api/app-platform/apps')) {
        if (opts?.signal) state.directorySignals.push(opts.signal)
        return state.directory instanceof Error ? Promise.reject(state.directory) : Promise.resolve(state.directory)
      }
      if (u === '/api/home/views') return Promise.resolve(state.views)
      if (u === '/api/me/preferences') return state.prefs ?? Promise.resolve({ preferences: {} })
      if (u.startsWith('/api/home') && state.homeGate) return state.homeGate.then(() => ({ ...state.resp }))
      // A COPY, not the object itself: the server answers a poll with an equal-but-new body, and
      // setState bails out of re-rendering when the next value is Object.is-equal to the current
      // one. Handing back the same reference would hide the very re-render the batch has to
      // survive without re-asking a vendor.
      return Promise.resolve({ ...state.resp })
    },
  },
  errText: (_e: unknown, t: (k: string) => string) => t('common.error'),
  qs: (p: Record<string, string>) => {
    const q = new URLSearchParams(Object.entries(p).filter(([, v]) => v !== '')).toString()
    return q ? `?${q}` : ''
  },
}))
vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({ t: (k: string) => k }),
}))
vi.mock('../auth', () => ({ useAuth: () => ({ can: () => true }), useIsAdmin: () => false }))
vi.mock('../appAccess', () => ({ useAppAccess: () => ({ ready: true, isOpen: (key: string) => access.isOpen(key) }) }))
vi.mock('../site', () => ({ useSite: () => ({ title: 'Portal' }), SiteLogo: () => null }))
// The real Omnibox is an antd Input, whose affix wrapper takes focus on any click inside it. React
// events from the popover's portal bubble to that wrapper, so the mock records what reaches it.
const omniboxEvents = vi.hoisted(() => ({ seen: [] as string[] }))
vi.mock('../components/Omnibox', () => ({
  default: ({ suffix }: { suffix?: ReactNode }) => (
    <div
      data-testid="omnibox"
      onClick={() => omniboxEvents.seen.push('click')}
      onMouseDown={() => omniboxEvents.seen.push('mousedown')}
      onKeyDown={() => omniboxEvents.seen.push('keydown')}
    >
      {suffix}
    </div>
  ),
}))
const favState = vi.hoisted(() => ({ items: [] as { market: string; symbol: string }[] }))
vi.mock('../favorites', () => ({
  useFavorites: () => ({
    items: favState.items,
    loaded: true,
    loading: false,
    error: null,
    reordering: false,
    ensureLoaded: vi.fn(),
    isFavorite: () => false,
    isBusy: () => false,
    toggle: vi.fn(),
    reorder: vi.fn(),
  }),
}))
// ReportCard is deliberately NOT mocked: the price line, its formatting and its colour are the
// thing under test here, and a stub standing in for the card would assert only that a prop was
// passed to it.

const base: Partial<HomeResp> = {
  groups: [],
  newTotal: 0,
  oldTotal: 0,
  totalRuns: 0,
  page: 1,
  pages: 1,
  size: 30,
  types: [],
  kinds: [],
  versions: [],
  links: [],
  linkGroups: [],
  kindColors: {},
}

const twoVersions = [
  // The default version arrives with no label of its own — the server falls back to the identifier —
  // so the filter has to name it rather than showing "default" to every reader.
  { name: 'default', label: 'default' },
  { name: 'manual', label: '人工' },
]

// One card in the feed. `symbol: ''` is a thematic report: a real shape in this feed, and the one
// that can never be quoted.
function group(key: string, symbol: string): Group {
  return {
    key,
    symbol,
    market: symbol.startsWith('6') ? 'sh' : symbol ? 'sz' : undefined,
    name: symbol ? `N${symbol}` : `T${key}`,
    title: symbol ? undefined : `T${key}`,
    date: '2026-09-01',
    kind: 'k',
    kinds: ['k'],
    src: 'new',
    n: 1,
    members: [],
  }
}

// A batch answer, in the keyed-by-symbol shape the endpoint sends. `last` and `change` are 分.
function quoteBody(rows: Record<string, [number, number, string]>, phase?: string) {
  const quotes: Record<string, unknown> = {}
  for (const [input, [last, change, changePct]] of Object.entries(rows)) {
    const symbol = input.replace(/^(sh|sz|bj|hk|us)/, '')
    const market = input.slice(0, input.length - symbol.length) || (symbol.startsWith('6') ? 'sh' : 'sz')
    const key = `${market}${symbol}`
    quotes[key] = { symbol, market, name: `N${symbol}`, currency: 'CNY', kind: 'stock', last, change, changePct, ...(phase ? { phase } : {}) }
  }
  return { quotes }
}

// Settling a deferred inside act(): the resolution is what triggers the React update, so without
// this the assertion after it can read the pre-update DOM and report it as final.
async function settle(d: Deferred, body: unknown) {
  await act(async () => {
    d.resolve(body)
  })
}
async function fail(d: Deferred) {
  await act(async () => {
    d.reject(new Error('vendor down'))
  })
}

// style.color comes back as 'rgb(r, g, b)' from jsdom's cssom and as the literal hex from a
// simpler one, so both are read. The assertion built on it — red is up, green is down — is about
// the CHANNELS rather than about a token name, so it survives a theme change and still fails the
// day somebody "corrects" the A-share convention into the American one.
function rgb(c: string): { r: number; g: number; b: number } {
  const m = /^rgba?\((\d+),\s*(\d+),\s*(\d+)/.exec(c)
  if (m) return { r: +m[1], g: +m[2], b: +m[3] }
  const h = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(c)
  if (h) return { r: parseInt(h[1], 16), g: parseInt(h[2], 16), b: parseInt(h[3], 16) }
  throw new Error(`unreadable colour: ${c}`)
}

const quoteUrls = () => state.urls.filter((u) => u.startsWith('/api/quotes'))

function renderHome(path = '/') {
  return render(
    <AntApp>
      <MemoryRouter initialEntries={[path]}>
        <HomePage />
        <SearchProbe />
      </MemoryRouter>
    </AntApp>,
  )
}

function SearchProbe() {
  return <div data-testid="search" hidden>{useLocation().search}</div>
}
const address = () => new URLSearchParams(screen.getByTestId('search').textContent ?? '')

beforeEach(() => {
  state.resp = { ...base }
  state.urls = []
  state.quotes = []
  state.directory = { items: [], nextCursor: '' }
  access.isOpen = () => true
  resetMyViews()
  state.views = { revision: 0, default: '', liveDays: 90, views: [] }
})

afterEach(() => {
  vi.useRealTimers()
})

// The filters past the toolbar row sit in the filter panel (ADR 0055).
async function openMore() {
  const more = await screen.findByRole('button', { name: /^homeView\.filter( \(\d+\))?$/ })
  if (more.getAttribute('aria-expanded') !== 'true') await userEvent.click(more)
}
async function favSwitch() {
  await openMore()
  return screen.findByRole('switch', { name: /^homeView.favOnly/ })
}

const homeUrls = () => state.urls.filter((u) => u.startsWith('/api/home?'))
const lastHome = () => homeUrls()[homeUrls().length - 1] ?? ''

describe('the version filter', () => {
  it('is absent while there is only one written form', async () => {
    renderHome()
    await waitFor(() => expect(state.urls.length).toBeGreaterThan(0))
    await openMore()
    expect(await screen.findByText('home.type')).toBeTruthy()
    expect(screen.queryByText('homeView.allVersions')).toBeNull()
  })

  it('offers the written forms the server says are visible, by their labels, and asks for the chosen one', async () => {
    state.resp = { ...base, versions: twoVersions }
    renderHome()
    // A few written forms are a segmented choice in the "more filters" panel.
    await openMore()
    expect(await screen.findByText('versions.default')).toBeTruthy()
    await userEvent.click(await screen.findByText('人工'))
    await waitFor(() => expect(lastHome()).toContain('version=manual'))
    // And a chip says so, by the label.
    expect(screen.getByText('home.version: 人工')).toBeTruthy()
  })

  it('comes back selected when the URL already carries it', async () => {
    state.resp = { ...base, versions: twoVersions }
    renderHome('/?version=manual')
    // The very first request already carries it: the URL is the source of truth.
    await waitFor(() => expect(homeUrls()[0]).toContain('version=manual'))
    expect(await screen.findByText('home.version: 人工')).toBeTruthy()
  })
})

describe('home views (ADR 0055)', () => {
  const cardsPayload = {
    items: [
      { id: 'quote', builtin: 'quote' as const, hide: {} },
      { id: 'tp', label: 'Target', formula: 'target_price', format: 'price' as const, hide: {} },
    ],
    keys: { target_price: { type: 'price' as const, source: 'ingest' as const } },
    maxVisible: 4,
    phoneMax: 2,
    today: '2026-12-18',
  }

  it('switches to the table, whose columns are the card items, and keeps the mode in the address', async () => {
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1, cards: cardsPayload }
    renderHome()
    await screen.findByText('N600001')
    await userEvent.click(screen.getByTitle('homeView.mode.table'))
    expect(await screen.findByRole('columnheader', { name: /Target/ })).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: /homeView.col.price/ })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'N600001' }).getAttribute('href')).toContain('/stock/600001')
    // A mode is not a filter: the server is not asked again for it.
    expect(homeUrls().every((u) => !u.includes('mode='))).toBe(true)
  })

  it('opens the reader\'s default saved view on a plain address, and the address wins over it', async () => {
    saveMyViews([{ id: 'mine1', name: 'Mine', view: { ...DEFAULT_VIEW, mode: 'list', filters: { ...DEFAULT_VIEW.filters, fav: true } } }])
    setMyDefault('mine1')
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(homeUrls()[0]).toContain('fav=1'))
    await waitFor(() => expect(document.querySelector('.rp-home-list')).toBeTruthy())
    // On screen as the saved view, so nothing is "modified".
    expect(document.querySelector('.rp-home-dirty__in')).toBeNull()
    cleanup()
    state.urls = []
    renderHome('/?rtype=X')
    await waitFor(() => expect(homeUrls()[0]).toContain('rtype=X'))
    expect(homeUrls()[0]).not.toContain('fav=1')
  })

  // Views saved on another device arrive with the account's preferences: the page waits for them, so its
  // first request is already the reader's default view rather than the site's.
  it('asks for the feed only once the account\'s own views are known', async () => {
    let answer!: (v: unknown) => void
    state.prefs = new Promise((r) => (answer = r))
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1 }
    const reading = syncAccountPreferences('admin')
    try {
      renderHome()
      await waitFor(() => expect(state.urls).toContain('/api/home/views'))
      await act(() => new Promise((r) => setTimeout(r, 20)))
      expect(homeUrls()).toEqual([])
      const mine = [{ id: 'mine1', name: 'Mine', view: { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, fav: true } } }]
      answer({ preferences: { 'home.views': JSON.stringify(mine), 'home.view_default': 'mine1' } })
      await act(() => reading)
      await waitFor(() => expect(homeUrls().length).toBeGreaterThan(0))
      expect(homeUrls()[0]).toContain('fav=1')
    } finally {
      state.prefs = null
      await syncAccountPreferences('')
    }
  })

  it('asks for the feed only once the site views are known, so the first answer is the default view', async () => {
    state.views = { revision: 1, default: 's1', liveDays: 90, views: [{ id: 's1', name: 'Site', view: { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, fav: true } } }] }
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(homeUrls().length).toBeGreaterThan(0))
    expect(homeUrls()[0]).toContain('fav=1')
  })

  it('writes no view into the address before the site views are known', async () => {
    let answer: (v: unknown) => void = () => {}
    state.views = new Promise((resolve) => { answer = resolve })
    renderHome('/?q=x')
    await userEvent.click(await screen.findByLabelText(/homeView.chip.remove/))
    expect(address().get('v')).toBeNull()
    expect(address().get('q')).toBe('x')
    answer({ revision: 1, default: 's1', liveDays: 90, views: [{ id: 's1', name: 'Site', view: { ...DEFAULT_VIEW, mode: 'table' } }] })
    await waitFor(() => expect(homeUrls().length).toBeGreaterThan(0))
    expect(homeUrls()[0]).toContain('q=x')
  })

  it('opens the site default when the reader has none, and marks a change as unsaved', async () => {
    state.views = { revision: 1, default: 's1', liveDays: 90, views: [{ id: 's1', name: 'Site', view: { ...DEFAULT_VIEW, mode: 'table' } }] }
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(document.querySelector('.rp-home-table, .ant-table')).toBeTruthy())
    await userEvent.click(screen.getByTitle('homeView.mode.list'))
    await waitFor(() => expect(document.querySelector('.rp-home-vtab__dot')).toBeTruthy())
    expect(screen.getByRole('tab', { selected: true }).textContent).toBe('SitehomeView.views.dirty')
    expect(address().get('v')).toBe('s1')
    // A reader cannot overwrite a shared view, only save it under a new name.
    expect(screen.queryByRole('button', { name: 'homeView.views.save' })).toBeNull()
    expect(screen.getByRole('button', { name: 'homeView.views.saveAs' })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'homeView.views.revert' }))
    await waitFor(() => expect(document.querySelector('.rp-home-vtab__dot')).toBeNull())
    expect(address().get('mode')).toBeNull()
  })

  it('shows each filter as a removable chip and remembers the change', async () => {
    renderHome()
    await userEvent.click(await favSwitch())
    await waitFor(() => expect(lastHome()).toContain('fav=1'))
    const chip = (await screen.findAllByText('homeView.favOnly')).find((n) => n.closest('.rp-home-chip'))!
    await userEvent.click(within(chip.closest('.rp-home-chip') as HTMLElement).getByLabelText(/homeView.chip.remove/))
    await waitFor(() => expect(lastHome()).not.toContain('fav=1'))
  })

  // Two changes before the page re-renders (a quick second tap in the phone drawer) used to build the
  // second on the view the page last drew, and the first was lost.
  it('keeps both of two changes made before the page re-renders', async () => {
    renderHome()
    const fav = await favSwitch()
    // The date is in the same panel: open its calendar for the presets.
    await userEvent.click(screen.getByPlaceholderText('homeView.date.label'))
    const preset = (await screen.findAllByText('homeView.date.lastDays'))[0]
    act(() => {
      fireEvent.click(fav)
      fireEvent.click(preset)
    })
    await waitFor(() => expect(lastHome()).toContain('days=7'))
    expect(lastHome()).toContain('fav=1')
  })

  it('keeps every report type when "only favourites" is turned on and off', async () => {
    renderHome('/?rtype=A&rtype=B')
    await waitFor(() => expect(homeUrls()[0]).toContain('rtype=A&rtype=B'))
    await userEvent.click(await favSwitch())
    await waitFor(() => expect(address().get('fav')).toBe('1'))
    expect(address().getAll('rtype')).toEqual(['A', 'B'])
  })

  it('keeps the page when only the display mode changes', async () => {
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 100, page: 3 }
    renderHome('/?page=3')
    await screen.findByText('N600001')
    await userEvent.click(screen.getByTitle('homeView.mode.list'))
    await waitFor(() => expect(document.querySelector('.rp-home-list')).toBeTruthy())
    expect(address().get('page')).toBe('3')
    await userEvent.click(await favSwitch())
    await waitFor(() => expect(address().get('fav')).toBe('1'))
    expect(address().get('page')).toBeNull()
  })

  it('says it is the filters when nothing matches, and offers to clear them', async () => {
    renderHome('/?fav=1&mode=table&sort=name&dir=asc')
    expect(await screen.findByText('homeView.empty.title')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'homeView.empty.clear' }))
    await waitFor(() => expect(lastHome()).not.toContain('fav=1'))
    // The sort never hid anything: clearing the filters keeps it.
    expect(lastHome()).toContain('sort=name')
  })

  it('sorts by a header click on the server for a stored column', async () => {
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1, cards: cardsPayload }
    renderHome('/?mode=table')
    await userEvent.click(await screen.findByRole('columnheader', { name: /Target/ }))
    await waitFor(() => expect(lastHome()).toContain('sort=item%3Atp'))
    expect(lastHome()).toContain('dir=asc')
  })

  it('shows a header sort as a chip, and "clear all" goes back to newest first', async () => {
    state.resp = { ...base, groups: [group('a', '600001')], totalRuns: 1, cards: cardsPayload }
    renderHome('/?mode=table&fav=1')
    await userEvent.click(await screen.findByRole('columnheader', { name: /Target/ }))
    expect(await screen.findByText('home.sort: Target ↑')).toBeTruthy()
    // A changed sort counts on the filter button with the filters in use.
    expect(screen.getByRole('button', { name: 'homeView.filter (2)' })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'homeView.clearAll' }))
    await waitFor(() => expect(lastHome()).not.toContain('sort='))
    expect(lastHome()).not.toContain('fav=1')
    expect(screen.queryByText('home.sort: Target ↑')).toBeNull()
  })

  it('sorts a live column over the live range, says what it covers, and shows no price outside it', async () => {
    const inside = [group('a', '600001'), group('b', '600002')]
    const outside = group('c', '600003')
    state.resp = { ...base, groups: [outside], totalRuns: 3, cards: cardsPayload, liveRange: { groups: inside, days: 90, max: 500 } }
    renderHome('/?mode=table&sort=price&dir=desc')
    await screen.findByText('N600003')
    expect(screen.getByText(/homeView.liveNote.sort/)).toBeTruthy()
    const batch = await waitFor(() => {
      const d = state.quotes.find((q) => q.url.includes('600001'))
      expect(d).toBeTruthy()
      return d!
    })
    // Only the range is quoted.
    expect(batch.url).not.toContain('600003')
    await settle(batch, quoteBody({ sh600001: [1000, 0, '0.00'], sh600002: [2000, 0, '0.00'] }))
    const names = screen.getAllByRole('link').map((a) => a.textContent).filter((x) => x?.startsWith('N6'))
    expect(names).toEqual(['N600002', 'N600001', 'N600003'])
    expect(screen.getByText('homeView.noQuote')).toBeTruthy()
  })

  it('shows the last page of what a live condition kept when the address names a page past it', async () => {
    const inside = [group('a', '600001'), group('b', '600002')]
    state.resp = { ...base, groups: [], totalRuns: 2, page: 2, pages: 2, size: 15, cards: cardsPayload, liveRange: { groups: inside, days: 90, max: 500 } }
    renderHome('/?mode=table&cond=price:gt:15&page=2&size=15')
    const batch = await waitFor(() => {
      const d = state.quotes.find((q) => q.url.includes('600001'))
      expect(d).toBeTruthy()
      return d!
    })
    await settle(batch, quoteBody({ sh600001: [1000, 0, '0.00'], sh600002: [2000, 0, '0.00'] }))
    expect(await screen.findByText('N600002')).toBeTruthy()
    expect(screen.queryByText('homeView.empty.title')).toBeNull()
  })
})

describe('the favourites (ADR 0055: a filter, not a tab)', () => {
  it('has no Reports / Favorites tabs above the list', async () => {
    renderHome()
    await screen.findByRole('button', { name: /^homeView\.filter( \(\d+\))?$/ })
    expect(screen.queryByText('favorite.reports')).toBeNull()
    expect(screen.queryByText(/favorite.title/)).toBeNull()
  })

  // `/?view=favorites` was the tab's address in released versions: it still opens the favourites.
  it('opens the released favourites address as the feed with "only favourites" on, and rewrites it', async () => {
    renderHome('/?view=favorites')
    await waitFor(() => expect(homeUrls()[0]).toContain('fav=1'))
    expect(homeUrls()[0]).not.toContain('view=')
    await waitFor(() => expect(address().get('view')).toBeNull())
    expect(address().get('fav')).toBe('1')
    expect(document.querySelector('.rp-home-viewbar')).toBeTruthy()
  })

  it('shows how many favourites the reader has on the toggle', async () => {
    favState.items = [{ market: 'sh', symbol: '600001' }, { market: 'sh', symbol: '600002' }]
    renderHome()
    await openMore()
    expect(await screen.findByRole('switch', { name: 'homeView.favOnly (2)' })).toBeTruthy()
    favState.items = []
  })
})

describe('the live price on a card', () => {
  it('does not hold the feed back: the cards are readable while the batch is still in flight', async () => {
    state.resp = { ...base, groups: [group('a', '600519'), group('b', '')], totalRuns: 2 }
    renderHome()

    // The reports are on screen and the quote request has NOT answered — the deferred is still in
    // state.quotes, unsettled, for the whole of this test.
    expect(await screen.findByText('N600519')).toBeTruthy()
    expect(screen.getByText('Tb')).toBeTruthy()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // The hole the price will drop into is already the size it will be when full, so nothing below
    // the card moves when the answer lands. It is reserved only for the card that names a code.
    const lines = screen.getAllByTestId('card-quote-line')
    expect(lines).toHaveLength(1)
    expect(lines[0].style.height).toBe('22px')
    expect(lines[0].textContent).toBe('')
    expect(screen.queryByTestId('card-quote')).toBeNull()
  })

  it('asks once for a page of cards, naming each symbol once however many cards carry it', async () => {
    // Four cards, three of which name a code and two of those the SAME code — a stock with reports
    // on two dates is two groups in this feed.
    state.resp = {
      ...base,
      groups: [group('a', '600519'), group('b', '600519'), group('c', '000001'), group('d', '')],
      totalRuns: 4,
    }
    renderHome()

    await waitFor(() => expect(state.quotes).toHaveLength(1))
    expect(decodeURIComponent(state.quotes[0].url)).toContain('symbols=sh:600519,sz:000001')

    await settle(state.quotes[0], quoteBody({ sh600519: [3335, 12, '0.12'] }))
    await waitFor(() => expect(screen.getAllByTestId('card-quote')).toHaveLength(2))

    // One request for four cards, and still one after the answer landed: a card does not fetch its
    // own price, and the arrival of prices does not start a second round.
    expect(quoteUrls()).toHaveLength(1)
  })

  it('prints the vendor’s own numbers: 分 formatted once, and the percentage verbatim', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // The percentage is pinned to a value NOTHING here could have derived. The previous close never
    // reaches the browser, so the only recomputations available to a card are 12/3335 (0.36%) and
    // 12/3323 (0.36%) — neither of which is 0.12. If 0.12% renders, it was carried verbatim, which
    // is the ex-rights rule of ADR 0028 §4 holding on this surface too.
    await settle(state.quotes[0], quoteBody({ sh600519: [3335, 12, '0.12'] }))

    const line = await screen.findByTestId('card-quote-line')
    expect(line.textContent).toBe('33.35+0.120.12%')
    expect(line.style.height).toBe('22px')
  })

  it('labels what the number is from the server\'s phase, and prints nothing without one', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // The reported case: flat, 0.00%, before the open. The label is what stops it reading as broken.
    await settle(state.quotes[0], quoteBody({ sh600519: [943, 0, '0.00'] }, 'pre_open'))
    const line = await screen.findByTestId('card-quote-line')
    expect(line.textContent).toBe('9.430.000.00%quote.phase.pre_open_prev_close')
    expect(line.style.height).toBe('22px')
  })

  it('colours a rise red and a fall green, the A-share way round', async () => {
    state.resp = { ...base, groups: [group('a', '600519'), group('b', '000001')], totalRuns: 2 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))
    await settle(state.quotes[0], quoteBody({ '600519': [3335, 12, '0.12'], '000001': [1180, -25, '-2.07'] }))

    const [up, down] = await screen.findAllByTestId('card-quote')
    const rose = rgb(up.style.color)
    const fell = rgb(down.style.color)
    expect(rose.r).toBeGreaterThan(rose.g)
    expect(fell.g).toBeGreaterThan(fell.r)
  })

  it('colours a rise green and a fall red for a reader who chose green_up', async () => {
    state.resp = { ...base, groups: [group('a', '600519'), group('b', '000001')], totalRuns: 2 }
    render(<MemoryRouter><ReaderMarketColorsContext.Provider value="green_up"><HomePage /></ReaderMarketColorsContext.Provider></MemoryRouter>)
    await waitFor(() => expect(state.quotes).toHaveLength(1))
    await settle(state.quotes[0], quoteBody({ '600519': [3335, 12, '0.12'], '000001': [1180, -25, '-2.07'] }))
    const [up, down] = await screen.findAllByTestId('card-quote')
    const rose = rgb(up.style.color)
    const fell = rgb(down.style.color)
    expect(rose.g).toBeGreaterThan(rose.r)
    expect(fell.r).toBeGreaterThan(fell.g)
  })

  it('leaves the cards exactly as they are when the batch fails, and says nothing about it', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    await fail(state.quotes[0])

    // The report is still there, the reserved line is still the same height and still empty, and
    // there is no banner, no retry and no status message anywhere: a dead quote vendor is not news
    // on a page about reports.
    expect(screen.getByText('N600519')).toBeTruthy()
    const line = screen.getByTestId('card-quote-line')
    expect(line.textContent).toBe('')
    expect(line.style.height).toBe('22px')
    expect(screen.queryByTestId('card-quote')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.queryByText('common.loadFailedContent')).toBeNull()
    expect(screen.queryByText('quote.unavailable')).toBeNull()
    expect(screen.queryByText('common.error')).toBeNull()
  })

  it('renders a card the answer said nothing about exactly as it was', async () => {
    state.resp = { ...base, groups: [group('a', '600519'), group('b', '000001')], totalRuns: 2 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // A per-symbol batch answers per symbol: one code was served and the other was not.
    await settle(state.quotes[0], quoteBody({ '600519': [3335, 12, '0.12'] }))

    await waitFor(() => expect(screen.getAllByTestId('card-quote')).toHaveLength(1))
    expect(screen.getByText('N000001')).toBeTruthy()
    const lines = screen.getAllByTestId('card-quote-line')
    expect(lines).toHaveLength(2)
    expect(lines[0].textContent).toBe('33.35+0.120.12%')
    expect(lines[1].textContent).toBe('')
    expect(lines[1].style.height).toBe(lines[0].style.height)
  })

  it('ignores an answer whose page has already been left', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 60 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // Page two, which happens to carry the same stock — so the stale answer below is not merely
    // about a card that has gone: it names a symbol that is still on screen and would paint.
    state.resp = { ...base, groups: [group('b', '600519'), group('c', '000001')], totalRuns: 60, page: 2 }
    await userEvent.click(screen.getByRole('button', { name: 'Page 2' }))
    await waitFor(() => expect(screen.getByText('N000001')).toBeTruthy())
    await waitFor(() => expect(state.quotes).toHaveLength(2))

    // The first request answers last, as a slow one does.
    await settle(state.quotes[0], quoteBody({ '600519': [11111, 999, '9.99'] }))
    expect(screen.queryByTestId('card-quote')).toBeNull()

    // ...and the request that belongs to what is on screen is the one that paints.
    await settle(state.quotes[1], quoteBody({ '600519': [3335, 12, '0.12'] }))
    const line = await screen.findByTestId('card-quote')
    expect(line.textContent).toBe('33.35')
    expect(screen.queryByText('111.11')).toBeNull()
  })

  it('does not re-ask the vendor when the feed silently refreshes the same cards', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))
    await settle(state.quotes[0], quoteBody({ '600519': [3335, 12, '0.12'] }))
    const homeCalls = () => state.urls.filter((u) => u.startsWith('/api/home')).length
    const before = homeCalls()

    // The home feed refetches itself silently every 60s and the moment the tab becomes visible
    // (startVisiblePoll), replacing `data` even when the cards are identical. That is a re-render
    // of every card with a brand-new symbol array, and it must NOT be a second list of symbols
    // sent to a third-party vendor.
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await waitFor(() => expect(homeCalls()).toBeGreaterThan(before))

    expect(quoteUrls()).toHaveLength(1)
    expect(screen.getByTestId('card-quote').textContent).toBe('33.35')
  })

  it('refreshes an idle visible page from the batch advice without multiplying the request', async () => {
    vi.useFakeTimers()
    state.resp = { ...base, groups: [group('a', '600519'), group('b', '000001')], totalRuns: 2 }
    renderHome()
    await vi.advanceTimersByTimeAsync(0)
    expect(state.quotes).toHaveLength(1)
    await settle(state.quotes[0], {
      ...quoteBody({ '600519': [3335, 12, '0.12'], '000001': [1180, -25, '-2.07'] }),
      refreshAfterSecs: 2,
    })

    await vi.advanceTimersByTimeAsync(1999)
    expect(state.quotes).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(state.quotes).toHaveLength(2)
    expect(quoteUrls()).toHaveLength(2)
  })

  it('does not let a superseded failure erase the prices that are on screen', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 60 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    state.resp = { ...base, groups: [group('b', '600519'), group('c', '000001')], totalRuns: 60, page: 2 }
    await userEvent.click(screen.getByRole('button', { name: 'Page 2' }))
    await waitFor(() => expect(state.quotes).toHaveLength(2))
    await settle(state.quotes[1], quoteBody({ '600519': [3335, 12, '0.12'] }))
    expect(await screen.findByTestId('card-quote')).toBeTruthy()

    // The abandoned request now gives up — and it is abandoned, so its failure is not news about
    // the prices currently on the page. The clearing branch is guarded by the same flag the
    // painting branch is, and this is the half a test that only ever resolves would miss.
    await fail(state.quotes[0])
    expect(screen.getByTestId('card-quote').textContent).toBe('33.35')
  })

  it('drops the previous page’s prices when the batch for the page now on screen fails', async () => {
    // The case the failure handler exists for, and the one a first-batch failure cannot reach: the
    // map is only ever non-empty by the time a SECOND page asks. Page one answers…
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 60 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))
    await settle(state.quotes[0], quoteBody({ '600519': [11111, 999, '9.99'] }))
    expect((await screen.findByTestId('card-quote')).textContent).toBe('111.11')

    // …the reader steps to page two, which carries the same stock — the ordinary case, since a
    // stock with reports on three dates is three groups in this feed.
    state.resp = { ...base, groups: [group('b', '600519'), group('c', '000001')], totalRuns: 60, page: 2 }
    await userEvent.click(screen.getByRole('button', { name: 'Page 2' }))
    await waitFor(() => expect(screen.getByText('N000001')).toBeTruthy())
    await waitFor(() => expect(state.quotes).toHaveLength(2))

    // …and page two's batch fails. Page one's price is not an answer about page two: without the
    // clear, 111.11 is still in the map, 600519 is still on screen, and this card would print a
    // price nobody asked the vendor for — indistinguishable, to a reader, from a live one.
    await fail(state.quotes[1])
    expect(screen.queryByTestId('card-quote')).toBeNull()
    expect(screen.queryByText('111.11')).toBeNull()
    const lines = screen.getAllByTestId('card-quote-line')
    expect(lines).toHaveLength(2)
    expect(lines.map((l) => l.textContent)).toEqual(['', ''])
    // And still nothing said about it, exactly as when the first batch fails.
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('names at most 50 symbols, so an over-sized page loses its tail and not its prices', async () => {
    // ?size= is an editable query parameter and the server REFUSES a batch naming more than 50
    // (quote_api.go's quoteBatchMax, counted before de-duplication). Asking for 51 would not cost
    // this page its 51st price — it would cost it all 60, as one 400.
    const many = Array.from({ length: 60 }, (_, i) => group(`g${i}`, String(600000 + i)))
    state.resp = { ...base, groups: many, totalRuns: 60 }
    renderHome()

    await waitFor(() => expect(state.quotes).toHaveLength(1))
    const asked = decodeURIComponent(state.quotes[0].url).replace('/api/quotes?symbols=', '').split(',')
    expect(asked).toHaveLength(50)
    // The first 50 in first-appearance order: the tail is dropped, not a sample of the middle.
    expect(asked[0]).toBe('sh:600000')
    expect(asked[49]).toBe('sh:600049')
    expect(asked).not.toContain('sh:600050')
    expect(asked).not.toContain('sh:600059')

    // The 50 that were asked about still get their prices; the tail renders exactly as an unquoted
    // card already does.
    await settle(state.quotes[0], quoteBody({ '600000': [3335, 12, '0.12'], '600049': [1180, -25, '-2.07'] }))
    await waitFor(() => expect(screen.getAllByTestId('card-quote')).toHaveLength(2))
    expect(quoteUrls()).toHaveLength(1)
  })

  it('asks nothing at all for a page whose reports name no code', async () => {
    // A feed of purely thematic reports. An empty `symbols=` is not a smaller question, it is a
    // 400 (quote_bad_symbol): the page would spend a round trip on every view to be refused.
    state.resp = { ...base, groups: [group('a', ''), group('b', '')], totalRuns: 2 }
    renderHome()

    expect(await screen.findByText('Ta')).toBeTruthy()
    expect(screen.getByText('Tb')).toBeTruthy()
    // The home request went out, so the effect that would have asked has certainly run by now.
    await waitFor(() => expect(state.urls.some((u) => u.startsWith('/api/home'))).toBe(true))
    expect(quoteUrls()).toHaveLength(0)
    expect(state.quotes).toHaveLength(0)
    // And no card reserved a line it can never fill.
    expect(screen.queryAllByTestId('card-quote-line')).toHaveLength(0)
  })

  it('ignores a batch entry it cannot read, and paints the ones it can', async () => {
    state.resp = {
      ...base,
      groups: [group('a', '600519'), group('b', '000001'), group('c', '000002')],
      totalRuns: 3,
    }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // 分 are integers and the percentage is the vendor's own STRING. An entry that swaps those —
    // an older build's shape, a proxy that stringified a body, a per-symbol failure encoded as an
    // object — is not a price this page can print, and printing it anyway means "33.35" formatted
    // out of a string and a NaN in the money column. Unreadable and absent are the same thing.
    await settle(state.quotes[0], {
      quotes: {
        sh600519: { symbol: '600519', market: 'sh', name: 'N600519', currency: 'CNY', kind: 'stock', last: 3335, change: 12, changePct: '0.12' },
        sz000001: { symbol: '000001', market: 'sz', name: 'N000001', currency: 'CNY', kind: 'stock', last: '1180', change: -25, changePct: '-2.07' },
        sz000002: { symbol: '000002', market: 'sz', name: 'N000002', currency: 'CNY', kind: 'stock', last: 1180, change: -25, changePct: -2.07 },
      },
    })

    await waitFor(() => expect(screen.getAllByTestId('card-quote')).toHaveLength(1))
    expect(screen.getByTestId('card-quote').textContent).toBe('33.35')
    const lines = screen.getAllByTestId('card-quote-line')
    expect(lines.map((l) => l.textContent)).toEqual(['33.35+0.120.12%', '', ''])
    expect(screen.queryByText(/NaN/)).toBeNull()
  })

  it('leaves the cards alone for a body of a shape this build cannot read', async () => {
    state.resp = { ...base, groups: [group('a', '600519')], totalRuns: 1 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // A LIST where the endpoint promises a map keyed by symbol, carrying an otherwise perfect
    // entry. Read positionally it would enter the map under "0" — or, if the element's own symbol
    // were trusted, under a shape /api/quotes has never promised to send. Neither is a quote this
    // page is entitled to print, and neither may throw during render.
    await settle(state.quotes[0], { quotes: [{ symbol: '600519', last: 3335, change: 12, changePct: '0.12' }] })

    expect(screen.getByText('N600519')).toBeTruthy()
    expect(screen.queryByTestId('card-quote')).toBeNull()
    expect(screen.getByTestId('card-quote-line').textContent).toBe('')
  })

  it('still holds the reserved line when the feature is switched off — not the grid from before it', async () => {
    state.resp = { ...base, groups: [group('a', '600519'), group('b', '')], totalRuns: 2 }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))

    // What an operator who turned the home cards off on 管理 → 行情源 gets: the endpoint answers
    // `enabled:false` with an empty map rather than a refusal (quote_api.go).
    await settle(state.quotes[0], { enabled: false, quotes: {} })

    // The cost of the feature being off is stated here rather than in a comment claiming there is
    // none: every card that names a code keeps its 22 blank pixels, permanently. That is the trade
    // the reservation buys — the alternative is a grid that re-flows under a reader whenever a
    // late answer lands — and a build that "restores the old grid" by making the line conditional
    // fails here rather than in front of somebody mid-sentence.
    expect(screen.queryByTestId('card-quote')).toBeNull()
    const lines = screen.getAllByTestId('card-quote-line')
    expect(lines).toHaveLength(1)
    expect(lines[0].style.height).toBe('22px')
    expect(lines[0].textContent).toBe('')
    // And the thematic card, which can never be quoted, pays nothing.
    expect(screen.getByText('Tb')).toBeTruthy()
  })
})

describe('the report categories on a card', () => {
  it('shows at most three categories and summarizes the remainder', async () => {
    const g = group('a', '')
    g.kinds = ['kind-one', 'kind-two', 'kind-three', 'kind-four', 'kind-five']
    state.resp = { ...base, groups: [g], totalRuns: 1 }
    renderHome()

    expect(await screen.findByText('kind-one')).toBeTruthy()
    expect(screen.getByText('kind-two')).toBeTruthy()
    expect(screen.getByText('kind-three')).toBeTruthy()
    expect(screen.queryByText('kind-four')).toBeNull()
    expect(screen.queryByText('kind-five')).toBeNull()
    expect(screen.getByText('+2')).toBeTruthy()
  })
})

function Where() {
  return <div data-testid="where">{useLocation().pathname}</div>
}

describe('an entry button pinned to a platform app', () => {
  const id = '33333333-3333-4333-8333-333333333333'
  const key = `platform:${id}`
  const texts = ['zh-CN', 'zh-TW', 'en-US'].map((locale) => ({ locale, name: 'Notes', description: 'Personal notes' }))
  const item = (extra: Record<string, unknown> = {}) => ({ installationId: id, applicationId: 'notes', state: 'installed', openable: true, display: { icon: 'file-text', texts }, ...extra })
  const pin = { id: 9, label: '', url: `rp:apps:${key}`, ord: 0 }
  const mount = () =>
    render(
      <MemoryRouter>
        <HomePage />
        <Where />
      </MemoryRouter>,
    )
  const platformRequests = () => state.urls.filter((u) => u.startsWith('/api/app-platform/apps'))

  it('shows the app’s display name and opens the launch route the apps hub uses', async () => {
    state.resp = { ...base, links: [pin] }
    state.directory = { items: [item()], nextCursor: '' }
    mount()
    await userEvent.click(await screen.findByText('Notes'))
    expect(screen.getByTestId('where').textContent).toBe(`/apps/v2/${id}`)
  })

  it('adds the pinned button when the directory answers, already named, and never swaps a label', async () => {
    state.resp = { ...base, links: [pin, { id: 10, label: 'Other', url: 'https://example.com', ord: 1 }] }
    let answer!: (value: unknown) => void
    state.directory = new Promise((resolve) => { answer = resolve }) as never
    mount()
    // The strip does not wait for the directory: the other button is there, the pinned one is not, and no generic label
    // stands in for the app's name.
    expect(await screen.findByText('Other')).toBeTruthy()
    await waitFor(() => expect(platformRequests().length).toBeGreaterThan(0))
    expect(screen.queryByText('nav.apps')).toBeNull()
    expect(screen.queryByText('Notes')).toBeNull()
    await act(async () => { answer({ items: [item()], nextCursor: '' }) })
    expect(await screen.findByText('Notes')).toBeTruthy()
    expect(screen.getByText('Other')).toBeTruthy()
    expect(screen.queryByText('nav.apps')).toBeNull()
  })

  it('keeps written text as written', async () => {
    state.resp = { ...base, links: [{ ...pin, label: 'My notes' }] }
    state.directory = { items: [item()], nextCursor: '' }
    mount()
    expect(await screen.findByText('My notes')).toBeTruthy()
  })

  it('is hidden from a reader whose OU has closed the app', async () => {
    state.resp = { ...base, links: [pin, { id: 10, label: 'Other', url: 'https://example.com', ord: 1 }] }
    state.directory = { items: [item()], nextCursor: '' }
    access.isOpen = (k) => k !== key
    mount()
    await screen.findByText('Other')
    await waitFor(() => expect(platformRequests().length).toBeGreaterThan(0))
    expect(screen.queryByText('Notes')).toBeNull()
  })

  it('disappears when the installation is gone, even if the access list still fails open', async () => {
    state.resp = { ...base, links: [pin, { id: 10, label: 'Other', url: 'https://example.com', ord: 1 }] }
    state.directory = { items: [], nextCursor: '' }
    mount()
    await screen.findByText('Other')
    await waitFor(() => expect(platformRequests().length).toBeGreaterThan(0))
    expect(screen.queryByText(/^(Notes|nav\.apps)$/)).toBeNull()
  })

  it('is hidden while the app cannot be launched', async () => {
    state.resp = { ...base, links: [pin, { id: 10, label: 'Other', url: 'https://example.com', ord: 1 }] }
    state.directory = { items: [item({ state: 'disabled', openable: false })], nextCursor: '' }
    mount()
    await screen.findByText('Other')
    await waitFor(() => expect(platformRequests().length).toBeGreaterThan(0))
    expect(screen.queryByText('Notes')).toBeNull()
  })

  it('falls back to the access list alone when the directory cannot be read', async () => {
    state.resp = { ...base, links: [{ ...pin, label: 'My notes' }] }
    state.directory = new Error('unavailable')
    mount()
    expect(await screen.findByText('My notes')).toBeTruthy()
  })

  // The directory decides whether a pinned button shows, so asking for it only once the home page
  // has answered put a second round trip in front of that button: it appeared seconds after the rest
  // of the strip on a slow link. It is asked for alongside the home page instead.
  it('asks for the directory alongside the home page, not after it', async () => {
    state.resp = { ...base, links: [pin] }
    state.directory = { items: [item()], nextCursor: '' }
    let open!: () => void
    state.homeGate = new Promise<void>((resolve) => { open = resolve })
    try {
      mount()
      await waitFor(() => expect(platformRequests().length).toBeGreaterThan(0))
      expect(screen.queryByText('Notes')).toBeNull()
      await act(async () => { open() })
      expect(await screen.findByText('Notes')).toBeTruthy()
      expect(platformRequests()).toHaveLength(1)
    } finally { state.homeGate = null }
  })

  it('drops the directory request once the home page shows no entry pinned to a platform app', async () => {
    state.resp = { ...base, links: [{ id: 1, label: '', url: 'rp:apps:builtin:batch', ord: 0 }] }
    state.directorySignals = []
    mount()
    await screen.findByText('nav.batch')
    expect(platformRequests()).toHaveLength(1)
    expect(state.directorySignals).toHaveLength(1)
    await waitFor(() => expect(state.directorySignals[0].aborted).toBe(true))
  })
})

describe('the entry buttons', () => {
  it('name a blank shortcut in the reader language and keep written text as written', async () => {
    state.resp = {
      ...base,
      links: [
        { id: 1, label: '', url: 'rp:apps:builtin:batch', ord: 0 },
        { id: 2, label: 'Research desk', url: 'rp:apps:builtin:recurring', ord: 1 },
      ],
    }
    renderHome()
    expect(await screen.findByText('nav.batch')).toBeTruthy()
    expect(screen.getByText('Research desk')).toBeTruthy()
  })
})

describe('configurable card items (ADR 0052)', () => {
  const keys = {
    expected_price: { type: 'price' as const, source: 'system' as const },
    report_price: { type: 'price' as const, source: 'system' as const },
  }
  const live = { id: 'exp', label: 'Expected', formula: 'expected_price / live - 1', format: 'percent' as const, color: 'sign' as const, hide: {} }
  const atReport = { ...live, formula: 'expected_price / report_price - 1' }
  const cards = (items: (typeof live)[]) => ({ items, keys, maxVisible: 4, phoneMax: 2, today: '2026-10-17' })
  const values = {
    expected_price: { v: '9.95', r: 1, d: '2026-10-16' },
    report_price: { v: '8.52', r: 1, d: '2026-10-16' },
  }

  it('asks the vendor for nothing when the price line is off and nothing reads the live price', async () => {
    state.resp = { ...base, groups: [{ ...group('a', '600519'), fields: values }], totalRuns: 1, cards: cards([atReport]) }
    renderHome()
    expect(await screen.findByText('N600519')).toBeTruthy()
    expect((await screen.findByTestId('card-item-exp')).textContent).toContain('+16.8%')
    expect(screen.queryByTestId('card-quote-line')).toBeNull()
    expect(quoteUrls()).toHaveLength(0)
  })

  it('still asks for prices when a formula reads the live one, and fills it from them', async () => {
    state.resp = { ...base, groups: [{ ...group('a', '600519'), fields: values }], totalRuns: 1, cards: cards([live]) }
    renderHome()
    await waitFor(() => expect(state.quotes).toHaveLength(1))
    expect(screen.queryByTestId('card-quote-line')).toBeNull()
    expect((await screen.findByTestId('card-item-exp')).textContent).not.toContain('%')

    await settle(state.quotes[0], quoteBody({ sh600519: [815, 12, '0.12'] }))
    await waitFor(() => expect(screen.getByTestId('card-item-exp').textContent).toContain('+22.1%'))
  })
})
