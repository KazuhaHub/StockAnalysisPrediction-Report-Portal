import { App, theme } from 'antd'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { CardItem, CardsPayload, Group } from '../api/types'
import { prepareCards } from '../lib/cardFields'
import type { CardQuote } from '../lib/useHomeQuotes'
import { ReaderMarketColorsContext } from '../lib/useMarketTone'
import ReportCard from './ReportCard'
import { labelUnits } from './CardItems'

const favoriteState = vi.hoisted(() => ({ active: false, toggle: vi.fn().mockResolvedValue(undefined) }))

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))
vi.mock('../api/client', () => ({ errText: (cause: unknown) => String(cause) }))
vi.mock('../favorites', () => ({
  useFavorites: () => ({
    loaded: true,
    loading: false,
    error: null,
    reordering: false,
    ensureLoaded: vi.fn(),
    isFavorite: () => favoriteState.active,
    isBusy: () => false,
    toggle: favoriteState.toggle,
  }),
}))

const report: Group = {
  key: '603075|2026-09-08',
  symbol: '603075',
  market: 'sh',
  name: 'Test stock',
  date: '2026-09-08',
  kind: 'Decision',
  kinds: ['Decision'],
  src: 'new',
  n: 4,
  members: [
    { id: 1, rtype: 'Decision', kind: 'Decision', title: 'Preview report one' },
    { id: 2, rtype: 'Investment', kind: 'Investment', title: 'Preview report two' },
    { id: 3, rtype: 'Research', kind: 'Research', title: 'Preview report three' },
    { id: 4, rtype: 'Technical', kind: 'Technical', title: 'Preview report four' },
  ],
}

function mount(g: Group = report, quote?: CardQuote) {
  return render(
    <App>
      <MemoryRouter>
        <ReportCard g={g} quote={quote} />
        <LocationReadout />
      </MemoryRouter>
    </App>,
  )
}

function LocationReadout() {
  const location = useLocation()
  return <output data-testid="location">{location.pathname}{location.search}</output>
}

describe('ReportCard favorite action', () => {
  beforeEach(() => {
    favoriteState.active = false
    favoriteState.toggle.mockClear()
  })

  it('keeps the symbol and favorite in a dedicated trailing action slot', () => {
    mount()

    const button = screen.getByRole('button', { name: 'favorite.add' })
    const slot = button.closest('.rp-card-symbol-actions')
    expect(slot).not.toBeNull()
    expect(slot?.textContent).toContain(report.symbol)
    expect(button.classList).toContain('rp-card-favorite')
  })

  it('expands the current card after a delay with three summaries and quick actions', async () => {
    mount()

    const card = screen.getByRole('button', { name: 'Test stock' })
    fireEvent.mouseEnter(card)
    expect(screen.queryByTestId('report-card-preview')).toBeNull()

    const preview = await screen.findByTestId('report-card-preview', {}, { timeout: 2000 })
    expect(card.contains(preview)).toBe(true)
    expect(card.classList).toContain('rp-report-card--expanded')
    expect(document.querySelector('.ant-popover')).toBeNull()
    expect(within(preview).getByText('Preview report one')).toBeTruthy()
    expect(within(preview).getByText('Preview report two')).toBeTruthy()
    expect(within(preview).getByText('Preview report three')).toBeTruthy()
    expect(screen.queryByText('Preview report four')).toBeNull()
    expect(within(preview).getByText('+1')).toBeTruthy()
    const viewReport = within(preview).getByRole('button', { name: 'queue.viewReport' })
    expect(viewReport).toBeTruthy()

    fireEvent.click(within(preview).getByRole('button', { name: 'favorite.add' }))
    expect(favoriteState.toggle).toHaveBeenCalledWith('sh', '603075')

    fireEvent.click(viewReport)
    expect(screen.getByTestId('location').textContent).toBe('/stock/603075?date=2026-09-08')
  })
})

describe('ReportCard footer', () => {
  // Cards in a grid row stretch to the tallest one. A card with no fields (a thematic report) is
  // shorter inside, so its footer must be pinned to the bottom of the body column instead of
  // following the last child. The pinning itself is the CSS in cardFooterLayout.guard.test.ts; this
  // pins the structure it relies on: one column body whose last child is the footer.
  it('makes the footer the last child of the body column, with and without items', () => {
    const thematic: Group = { ...report, key: 'theme|2026-09-08', symbol: '', market: undefined, name: '', title: 'A long thematic title', n: 1 }
    for (const g of [report, thematic]) {
      const { unmount } = render(
        <App>
          <MemoryRouter>
            <ReportCard g={g} />
          </MemoryRouter>
        </App>,
      )
      const body = document.querySelector('.rp-report-card__body')
      expect(body).not.toBeNull()
      const footer = body!.lastElementChild as HTMLElement
      expect(footer.classList).toContain('rp-report-card__footer')
      expect(footer.textContent).toContain('card.reports')
      unmount()
    }
  })
})

describe('ReportCard market phase label', () => {
  // Before the A-share open the vendor answers last = previous close and change 0, which reads as a
  // broken feed. The label says what the number is.
  const flat: CardQuote = {
    symbol: '603289',
    market: 'sh',
    name: 'Test stock',
    currency: 'CNY',
    kind: 'stock',
    last: 943,
    change: 0,
    changePct: '0.00',
    phase: 'pre_open',
  }

  it.each([
    ['pre_open', 'quote.phase.pre_open_prev_close'],
    ['trading', 'quote.session.open'],
    ['lunch_break', 'quote.phase.lunch_break'],
    ['closed', 'quote.session.close'],
    ['holiday', 'quote.phase.holiday'],
  ])('labels the %s phase beside the numbers', (phase, key) => {
    mount(report, { ...flat, phase })
    expect(screen.getByTestId('card-quote-phase').textContent).toBe(key)
    // The close stays visible and labelled: the numbers are still there.
    expect(screen.getByTestId('card-quote').textContent).toBe('9.43')
  })

  it.each(['unknown', '', 'after_hours'])('prints no label for phase %j', (phase) => {
    mount(report, { ...flat, phase })
    expect(screen.queryByTestId('card-quote-phase')).toBeNull()
    expect(screen.getByTestId('card-quote').textContent).toBe('9.43')
  })

  // The previous-close claim is true only while the price has not moved. The call auction and Hong
  // Kong's pre-market publish an indicative last before the bell.
  it('drops the previous-close suffix once a pre-open price has moved', () => {
    mount(report, { ...flat, last: 1037, change: 94, changePct: '9.97' })
    expect(screen.getByTestId('card-quote-phase').textContent).toBe('quote.phase.pre_open')
  })

  it('keeps the suffix only for pre-open: other phases never claim a previous close', () => {
    mount(report, { ...flat, phase: 'closed', change: 0 })
    expect(screen.getByTestId('card-quote-phase').textContent).toBe('quote.session.close')
  })

  it('keeps the label in the theme secondary text colour, ellipsized, with prices that do not shrink', () => {
    let secondary = ''
    function Probe() {
      secondary = theme.useToken().token.colorTextSecondary
      return null
    }
    render(
      <App>
        <MemoryRouter>
          <Probe />
          <ReportCard g={report} quote={flat} />
        </MemoryRouter>
      </App>,
    )
    const label = screen.getByTestId('card-quote-phase')
    const line = screen.getByTestId('card-quote-line')
    expect(secondary).not.toBe('')
    const squash = (c: string) => c.replace(/\s+/g, '')
    expect(squash(label.style.color)).toBe(squash(secondary.startsWith('#') ? hexToRgb(secondary) : secondary))
    expect(label.style.whiteSpace).toBe('nowrap')
    expect(label.style.overflow).toBe('hidden')
    expect(label.style.textOverflow).toBe('ellipsis')
    expect(label.style.minWidth).toBe('0px')
    expect(screen.getByTestId('card-quote').style.flexShrink).toBe('0')
    expect(line.style.height).toBe('22px')
    expect(line.style.overflow).toBe('hidden')
  })
})

function hexToRgb(hex: string) {
  const n = parseInt(hex.slice(1), 16)
  return `rgb(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255})`
}

describe('ReportCard items (ADR 0052)', () => {
  const keys = {
    expected_price: { type: 'price' as const, source: 'system' as const },
    report_price: { type: 'price' as const, source: 'system' as const },
    rating: { type: 'enum' as const, label: 'Rating', source: 'extract' as const, enumValues: [{ v: 'Buy', tone: 'up' as const }] },
    catalyst: { type: 'text' as const, label: 'Catalyst', source: 'ingest' as const },
    pe_ttm: { type: 'number' as const, label: 'PE', source: 'ingest' as const },
  }
  const quoteItem = { id: 'quote', builtin: 'quote' as const, hide: {} }
  const upside = { id: 'upside', label: 'Upside', formula: 'expected_price / live - 1', format: 'percent' as const, color: 'sign' as const, hide: {} }
  const rating = { id: 'rating', label: 'Rating', formula: 'rating', format: 'text' as const, color: 'enum' as const, hide: {} }
  const catalyst = { id: 'catalyst', label: 'Catalyst', formula: 'catalyst', format: 'text' as const, color: 'none' as const, hide: {} }
  const pe = { id: 'pe', label: 'PE', formula: 'pe_ttm', format: 'number' as const, color: 'none' as const, hide: {} }
  const withValues: Group = {
    ...report,
    fields: {
      expected_price: { v: '9.95', r: 1, d: '2026-09-08' },
      report_price: { v: '8.52', r: 1, d: '2026-09-08' },
      rating: { v: 'Buy', r: 1, d: '2026-09-08' },
      pe_ttm: { v: '23.4', r: 2, d: '2026-09-07' },
    },
  }
  // 8.15 yuan, as quotes carry it: integer fen.
  const price: CardQuote = {
    symbol: '603075', market: 'sh', name: 'x', currency: 'CNY', kind: 'stock', last: 815, change: 1, changePct: '0.12', phase: 'trading',
  }
  const cardsOf = (items: CardItem[], extra: Partial<CardsPayload> = {}) =>
    prepareCards({ items, keys, maxVisible: 4, phoneMax: 2, today: '2026-09-10', ...extra })

  function mountWith(g: Group, opts: { items: CardItem[]; quote?: CardQuote; answered: boolean; extra?: Partial<CardsPayload>; phone?: boolean; greenUp?: boolean }) {
    return render(
      <ReaderMarketColorsContext.Provider value={opts.greenUp ? 'green_up' : undefined}>
        <App>
          <MemoryRouter>
            <ReportCard g={g} quote={opts.quote} cards={cardsOf(opts.items, opts.extra)} quotesAnswered={opts.answered} phone={opts.phone} />
          </MemoryRouter>
        </App>
      </ReaderMarketColorsContext.Provider>,
    )
  }

  it('computes a formula against the live price', () => {
    mountWith(withValues, { items: [quoteItem, upside], quote: price, answered: true })
    const cell = screen.getByTestId('card-item-upside')
    expect(cell.textContent).toContain('Upside')
    expect(cell.textContent).toContain('+22.1%')
    expect(cell.textContent).not.toContain('card.asOfReportShort')
  })

  it('keeps the cell but prints no number until the quote batch answers', () => {
    mountWith(withValues, { items: [quoteItem, upside], answered: false })
    const cell = screen.getByTestId('card-item-upside')
    expect(cell.textContent).not.toContain('%')
    expect(cell.textContent).not.toContain('—')
  })

  it('falls back to the report-date price, marked, when no price came', () => {
    mountWith(withValues, { items: [quoteItem, upside], answered: true })
    const cell = screen.getByTestId('card-item-upside')
    expect(cell.textContent).toContain('+16.8%')
    expect(cell.textContent).toContain('card.asOfReportShort')
  })

  it('shows a dash rather than dropping the cell when a value is missing, so cards line up', () => {
    mountWith(report, { items: [quoteItem, upside, rating], quote: price, answered: true })
    expect(screen.getByTestId('card-item-upside').textContent).toContain('—')
    expect(screen.getByTestId('card-item-rating').textContent).toContain('—')
  })

  it('gives a long label a whole row, whatever the value, so cards line up', () => {
    const long = { ...upside, id: 'long', label: 'Expected return now' }
    mountWith(withValues, { items: [long, rating], quote: price, answered: true })
    expect(screen.getByTestId('card-item-long').classList).toContain('rp-card-kv--wide')
    expect(labelUnits('现价期望收益率')).toBe(14)
    expect(labelUnits('评级')).toBe(4)
  })

  it('colours an enum by its tone and gives free text a whole row', () => {
    mountWith({ ...withValues, fields: { ...withValues.fields, catalyst: { v: 'New scooters', r: 1, d: '2026-09-08' } } }, {
      items: [rating, catalyst], answered: true,
    })
    const value = screen.getByTestId('card-item-rating').querySelector('.rp-card-kv__value') as HTMLElement
    expect(value.style.color).toBe(hexToRgb(theme.getDesignToken().colorError))
    expect(screen.getByTestId('card-item-catalyst').classList).toContain('rp-card-kv--wide')
    expect(screen.getByTestId('card-item-rating').classList).not.toContain('rp-card-kv--wide')
  })

  it('follows the reader\'s up/down convention, like the price line', () => {
    mountWith(withValues, { items: [rating], answered: true, greenUp: true })
    const value = screen.getByTestId('card-item-rating').querySelector('.rp-card-kv__value') as HTMLElement
    expect(value.style.color).toBe(hexToRgb(theme.getDesignToken().colorSuccess))
  })

  it('drops the price line when the layout hides it, and can put it below the items', () => {
    const { unmount } = mountWith(withValues, { items: [upside], quote: price, answered: true })
    expect(screen.queryByTestId('card-quote-line')).toBeNull()
    unmount()
    mountWith(withValues, { items: [upside, quoteItem], quote: price, answered: true })
    const items = screen.getByTestId('card-items')
    const line = screen.getByTestId('card-quote-line')
    expect(items.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('folds what does not fit into +N, and opens the rest in place with their sources on hover', async () => {
    mountWith(withValues, { items: [upside, rating, pe], quote: price, answered: true, extra: { maxVisible: 2 } })
    expect(screen.queryByTestId('card-item-pe')).toBeNull()
    expect(screen.getByTestId('card-items-more').textContent).toBe('+1')

    fireEvent.mouseEnter(screen.getByRole('button', { name: 'Test stock' }))
    const preview = await screen.findByTestId('report-card-preview', {}, { timeout: 2000 })
    // Opened in place: every item in the card's own grid, and no "+N" left behind.
    expect(screen.getByTestId('card-item-pe').textContent).toContain('23.4')
    expect(screen.queryByTestId('card-items-more')).toBeNull()
    // Newest report first; each named by its date and type.
    expect(within(preview).getByTestId('card-items-sources').textContent).toBe('card.itemsSource')
  })

  it('shows fewer items on a phone and says where the rest are', () => {
    mountWith(withValues, { items: [upside, rating, pe], quote: price, answered: true, phone: true, extra: { phoneMax: 1 } })
    expect(screen.getAllByTestId(/^card-item-(upside|rating|pe)$/)).toHaveLength(1)
    expect(screen.getByTestId('card-items-more').textContent).toBe('card.moreItemsPhone')
  })

  it('shows no items on a card without a symbol', () => {
    mountWith({ ...withValues, symbol: '', market: undefined }, { items: [upside, rating], quote: price, answered: true })
    expect(screen.queryByTestId('card-items')).toBeNull()
  })
})
