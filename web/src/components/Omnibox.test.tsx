import { App, Grid, theme } from 'antd'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router'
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
const state: { symbols: SymbolsBody; urls: string[]; quotes: Deferred[] } = {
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
          <LocationReadout />
        </MemoryRouter>
      </ReaderMarketColorsContext.Provider>
    </App>,
  )
}

function LocationReadout() {
  const location = useLocation()
  return <output data-testid="location">{location.pathname}{location.search}</output>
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
  state.symbols = { symbols: [moutai], cards: payload([quoteItem, upside, rating]) }
  breakpoint = vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ xs: true, sm: true, md: true, lg: true })
})
// Unmount before restoring the spy: a pending debounce or quote fetch that re-renders after the
// restore would call the real useBreakpoint in place of the stub, a different hook list, and React
// throws after the test has finished.
afterEach(() => {
  cleanup()
  breakpoint.mockRestore()
})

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

describe('Omnibox all-results row', () => {
  it('ends the list with a row for the full search of what was typed, and runs it on click', async () => {
    mount()
    const row = await typeQuery('600')
    expect(row).toBeTruthy()
    screen.getByRole('combobox').focus()
    const all = screen.getByTestId('omni-all-results')
    expect(all.textContent).toContain('home.searchAll')
    expect(all.textContent).toContain('home.searchAllHint')
    expect(state.urls.find((u) => u.startsWith('/api/symbols'))).toContain('limit=10')
    fireEvent.click(all)
    expect(screen.getByTestId('location').textContent).toBe('/?q=600')
    // The list closes, as it does on Enter: focus leaves the input.
    expect(document.activeElement).not.toBe(screen.getByRole('combobox'))
    // (jsdom never finishes the close animation, so ask the input rather than the popup.)
    await waitFor(() => expect(screen.getByRole('combobox').getAttribute('aria-expanded')).toBe('false'))
  })

  it('runs the full search on Enter, not the first stock, until the reader picks one', async () => {
    mount()
    await typeQuery('600')
    const input = screen.getByRole('combobox')
    expect(document.querySelector('.ant-select-item-option-active')).toBeNull()
    fireEvent.keyDown(input, { key: 'Enter', code: 'Enter', keyCode: 13, which: 13 })
    expect(screen.getByTestId('location').textContent).toBe('/?q=600')
    // The list closes over the results.
    // (jsdom never finishes the close animation, so ask the input rather than the popup.)
    await waitFor(() => expect(screen.getByRole('combobox').getAttribute('aria-expanded')).toBe('false'))
  })

  it('opens the stock the arrow keys picked', async () => {
    mount()
    await typeQuery('600')
    const input = screen.getByRole('combobox')
    fireEvent.keyDown(input, { key: 'ArrowDown', code: 'ArrowDown', keyCode: 40, which: 40 })
    fireEvent.keyDown(input, { key: 'Enter', code: 'Enter', keyCode: 13, which: 13 })
    expect(screen.getByTestId('location').textContent).toBe('/stock/600519')
  })

  it('leaves out the Enter hint on a phone, which has no Enter key to press', async () => {
    breakpoint.mockReturnValue({ xs: true, sm: true, md: false })
    mount()
    await typeQuery('600')
    expect(screen.getByTestId('omni-all-results').textContent).not.toContain('home.searchAllHint')
  })
})

function hexToRgb(hex: string): string {
  const n = parseInt(hex.replace('#', ''), 16)
  return `rgb(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255})`
}
