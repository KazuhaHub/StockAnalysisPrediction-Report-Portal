import { App, Grid, theme } from 'antd'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { CardItem, CardsPayload, SymbolInfo } from '../api/types'
import { marketTone } from '../lib/marketTone'
import { ReaderMarketColorsContext } from '../lib/useMarketTone'
import Omnibox, { omniboxEntries } from './Omnibox'
import { prepareCards } from '../lib/cardFields'

// The omnibox's suggestions show what each stock's home card shows (ADR 0052): the first entries of
// the administrator's layout, in layout order, with the live price fetched once for the settled list.

type Deferred = { url: string; resolve: (v: unknown) => void }
type SymbolsBody = { symbols: SymbolInfo[]; cards?: CardsPayload }
const state: { symbols: SymbolsBody; pages?: Record<number, SymbolsBody>; urls: string[]; quotes: Deferred[] } = {
  symbols: { symbols: [] },
  urls: [],
  quotes: [],
}

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))
vi.mock('../api/client', () => ({
  api: {
    get: (u: string) => {
      state.urls.push(u)
      if (u.startsWith('/api/quotes')) return new Promise((resolve) => state.quotes.push({ url: u, resolve }))
      if (state.pages) {
        const offset = Number(new URLSearchParams(u.split('?')[1]).get('offset') ?? 0)
        return Promise.resolve(state.pages[offset] ?? { symbols: [] })
      }
      return Promise.resolve(state.symbols)
    },
  },
  qs: (p: Record<string, string | number | undefined>) =>
    `?${new URLSearchParams(Object.entries(p).flatMap(([k, v]) => (v === undefined ? [] : [[k, String(v)]]))).toString()}`,
}))

const quoteItem: CardItem = { id: 'quote', builtin: 'quote', hide: {} }
const upside: CardItem = {
  id: 'upside', label: '现价期望收益率', formula: 'expected_price / live - 1', refs: ['expected_price', 'live'],
  format: 'percent', color: 'sign', hide: {},
}
const rating: CardItem = { id: 'rating', label: 'Rating', formula: 'rating', refs: ['rating'], text: true, format: 'text', color: 'enum', hide: {} }

function payload(items: CardItem[]): CardsPayload {
  return {
    items,
    keys: {
      expected_price: { type: 'price', source: 'system' },
      report_price: { type: 'price', source: 'system' },
      rating: { type: 'enum', source: 'extract', enumValues: [{ v: '增持', tone: 'up' }] },
    },
    maxVisible: 4,
    phoneMax: 2,
    today: '2026-12-18',
  }
}

const moutai: SymbolInfo = {
  symbol: '600519', name: '贵州茅台', count: 163, latest: '2026-12-18', market: 'sh',
  fields: {
    expected_price: { v: '1800', r: 1, d: '2026-12-18' },
    report_price: { v: '1500', r: 1, d: '2026-12-18' },
    rating: { v: '增持', r: 1, d: '2026-12-18' },
  },
}

const quoteBody = {
  quotes: {
    sh600519: { symbol: '600519', market: 'sh', name: '贵州茅台', currency: 'CNY', kind: 'stock', last: 155800, change: 1200, changePct: '0.78', phase: 'trading' },
  },
}

function mount() {
  return render(
    <App>
      <ReaderMarketColorsContext.Provider value="red_up">
        <MemoryRouter>
          <Omnibox />
        </MemoryRouter>
      </ReaderMarketColorsContext.Provider>
    </App>,
  )
}

async function typeQuery(q: string) {
  const input = screen.getByRole('combobox')
  fireEvent.focus(input)
  fireEvent.mouseDown(input)
  fireEvent.change(input, { target: { value: q } })
  return waitFor(() => {
    const row = document.querySelector('[data-testid="omni-row-600519"]')
    expect(row).not.toBeNull()
    return row as HTMLElement
  })
}

let breakpoint: ReturnType<typeof vi.spyOn>
beforeEach(() => {
  state.urls = []
  state.quotes = []
  state.pages = undefined
  state.symbols = { symbols: [moutai], cards: payload([quoteItem, upside, rating]) }
  breakpoint = vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ xs: true, sm: true, md: true, lg: true })
})
afterEach(() => breakpoint.mockRestore())

describe('omniboxEntries', () => {
  it('takes the first entries in layout order, price line included', () => {
    expect(omniboxEntries(prepareCards(payload([quoteItem, upside, rating])), 2).map((e) => (e === 'quote' ? e : e.item.id))).toEqual(['quote', 'upside'])
    expect(omniboxEntries(prepareCards(payload([upside, quoteItem, rating])), 2).map((e) => (e === 'quote' ? e : e.item.id))).toEqual(['upside', 'rating'])
    expect(omniboxEntries(prepareCards(payload([upside, rating])), 1).map((e) => (e === 'quote' ? e : e.item.id))).toEqual(['upside'])
  })
})

describe('Omnibox suggestion rows', () => {
  it('shows the price and the first field item between the name and the count, and nothing more', async () => {
    mount()
    const row = await typeQuery('600')
    expect(row.textContent).toContain('600519')
    expect(within(row).getByText('163')).toBeTruthy()
    expect(within(row).getByText('2026-12-18')).toBeTruthy()
    expect(within(row).getByTestId('omni-quote')).toBeTruthy()
    expect(within(row).getByTestId('card-item-upside')).toBeTruthy()
    expect(within(row).queryByTestId('card-item-rating')).toBeNull()
    // Order: name, the entries, then the count and date.
    const text = row.textContent ?? ''
    expect(text.indexOf('贵州茅台')).toBeLessThan(text.indexOf('现价期望收益率'))
    expect(text.indexOf('现价期望收益率')).toBeLessThan(text.indexOf('163'))
  })

  it('reserves the entries before the quote lands, then asks for every price once', async () => {
    mount()
    const row = await typeQuery('600')
    // Reserved and empty while waiting: the live figure is pending, not the report-date stand-in.
    expect(within(row).getByTestId('omni-quote').textContent).toBe('')
    expect(within(row).getByTestId('card-item-upside').textContent).not.toContain('%')
    await waitFor(() => expect(state.quotes).toHaveLength(1), { timeout: 2000 })
    expect(decodeURIComponent(state.quotes[0].url)).toContain('symbols=sh:600519')
    await act(async () => state.quotes[0].resolve(quoteBody))
    const quote = within(row).getByTestId('omni-quote')
    expect(quote.textContent).toContain('1,558.00')
    expect(quote.textContent).toContain('0.78%')
    const up = marketTone(theme.getDesignToken(), 'red_up').up
    expect((quote.querySelector('span') as HTMLElement).style.color).toBe(hexToRgb(up))
    // 1800 / 1558 - 1 = +15.5%
    expect(within(row).getByTestId('card-item-upside').textContent).toContain('+15.5%')
    expect(state.quotes).toHaveLength(1)
  })

  it('falls back to the report-date price, marked, when no quote comes', async () => {
    mount()
    const row = await typeQuery('600')
    await waitFor(() => expect(state.quotes).toHaveLength(1), { timeout: 2000 })
    await act(async () => state.quotes[0].resolve({ quotes: {} }))
    const cell = within(row).getByTestId('card-item-upside')
    expect(cell.textContent).toContain('+20.0%')
    expect(cell.textContent).toContain('card.asOfReportShort')
    expect(within(row).getByTestId('omni-quote').textContent).toBe('')
  })

  it('shows one entry on a phone', async () => {
    breakpoint.mockReturnValue({ xs: true, sm: true, md: false })
    mount()
    const row = await typeQuery('600')
    expect(within(row).getByTestId('omni-quote')).toBeTruthy()
    expect(within(row).queryByTestId('card-item-upside')).toBeNull()
  })

  it('keeps the plain row, and asks no vendor, when the server sends no cards', async () => {
    state.symbols = { symbols: [{ symbol: '600519', name: '贵州茅台', count: 163, latest: '2026-12-18' }] }
    mount()
    const row = await typeQuery('600')
    expect(within(row).queryByTestId('omni-quote')).toBeNull()
    expect(row.querySelector('.rp-card-kv')).toBeNull()
    await new Promise((r) => setTimeout(r, 700))
    expect(state.urls.some((u) => u.startsWith('/api/quotes'))).toBe(false)
  })
})

describe('Omnibox show more', () => {
  const stock = (i: number): SymbolInfo => ({ ...moutai, symbol: String(600500 + i), name: `S${i}` })
  const page = (from: number, n: number): SymbolsBody => ({
    symbols: Array.from({ length: n }, (_, i) => stock(from + i)),
    cards: payload([quoteItem, upside]),
  })

  it('offers more only when the server has more, and appends the next page in place', async () => {
    state.pages = { 0: page(0, 11), 10: page(10, 3) }
    mount()
    fireEvent.focus(screen.getByRole('combobox'))
    fireEvent.mouseDown(screen.getByRole('combobox'))
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '600' } })
    const more = await screen.findByRole('button', { name: 'home.searchMore' })
    // Ten shown: the eleventh only says there is more.
    expect(document.querySelector('[data-testid="omni-row-600510"]')).toBeNull()
    expect(document.querySelectorAll('[data-testid^="omni-row-"]')).toHaveLength(10)
    expect(state.urls.find((u) => u.startsWith('/api/symbols'))).toContain('limit=11')
    fireEvent.click(more)
    await waitFor(() => expect(state.urls.some((u) => u.startsWith('/api/symbols') && u.includes('offset=10'))).toBe(true))
    await waitFor(() => expect(document.querySelectorAll('[data-testid^="omni-row-"]')).toHaveLength(13))
    // The appended rows carry their own card entries.
    const added = document.querySelector('[data-testid="omni-row-600512"]') as HTMLElement
    expect(within(added).getByTestId('card-item-upside')).toBeTruthy()
    // The last page: nothing more to offer.
    expect(screen.queryByRole('button', { name: 'home.searchMore' })).toBeNull()
  })

  it('withdraws more of the old list as soon as a new query is typed', async () => {
    state.pages = { 0: page(0, 11) }
    mount()
    const input = screen.getByRole('combobox')
    fireEvent.focus(input)
    fireEvent.mouseDown(input)
    fireEvent.change(input, { target: { value: '600' } })
    await screen.findByRole('button', { name: 'home.searchMore' })
    fireEvent.change(input, { target: { value: '6005' } })
    expect(screen.queryByRole('button', { name: 'home.searchMore' })).toBeNull()
  })

  it('stops offering more at fifty suggestions, the most one price batch carries', async () => {
    state.pages = Object.fromEntries([0, 10, 20, 30, 40].map((o) => [o, page(o, 11)]))
    mount()
    fireEvent.focus(screen.getByRole('combobox'))
    fireEvent.mouseDown(screen.getByRole('combobox'))
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '600' } })
    for (let shown = 10; shown < 50; shown += 10) {
      // By its text: antd's loading icon may still be fading out of the button's accessible name.
      fireEvent.click(await screen.findByText('home.searchMore'))
      await waitFor(() => expect(document.querySelectorAll('[data-testid^="omni-row-"]')).toHaveLength(shown + 10))
    }
    expect(screen.queryByRole('button', { name: 'home.searchMore' })).toBeNull()
  })

  it('offers nothing when everything fits', async () => {
    state.pages = { 0: page(0, 4) }
    mount()
    fireEvent.focus(screen.getByRole('combobox'))
    fireEvent.mouseDown(screen.getByRole('combobox'))
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '600' } })
    await waitFor(() => expect(document.querySelectorAll('[data-testid^="omni-row-"]')).toHaveLength(4))
    expect(screen.queryByText('home.searchMore')).toBeNull()
  })
})

function hexToRgb(hex: string): string {
  const n = parseInt(hex.replace('#', ''), 16)
  return `rgb(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255})`
}
