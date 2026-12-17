import { describe, expect, it } from 'vitest'
import type { CardFieldValue, CardItem, CardsPayload } from '../api/types'
import { evalCardItem, formatCardNumber, prepareCards, visibleCount } from './cardFields'

const keys: CardsPayload['keys'] = {
  expected_price: { type: 'price', source: 'system' },
  report_price: { type: 'price', source: 'system' },
  rating: {
    type: 'enum',
    label: 'Rating',
    source: 'extract',
    enumValues: [
      { v: '增持', tone: 'up' },
      { v: '中性', tone: 'neutral' },
      { v: '减持', tone: 'down' },
    ],
  },
  catalyst: { type: 'text', label: 'Catalyst', source: 'ingest' },
  pe_ttm: { type: 'number', label: 'PE', source: 'ingest' },
}

const quoteItem: CardItem = { id: 'quote', builtin: 'quote', hide: {} }
const upside: CardItem = {
  id: 'upside', label: 'Upside', formula: 'expected_price / live - 1', refs: ['expected_price', 'live'],
  format: 'percent', color: 'sign', hide: { afterHorizon: true },
}
const atReport: CardItem = {
  id: 'at_report', label: 'At report', formula: 'expected_price / report_price - 1', refs: ['expected_price', 'report_price'],
  format: 'percent', color: 'sign', hide: {},
}
const rating: CardItem = { id: 'rating', label: 'Rating', formula: 'rating', refs: ['rating'], text: true, format: 'text', color: 'enum', hide: {} }
const catalyst: CardItem = { id: 'catalyst', label: 'Catalyst', formula: 'catalyst', refs: ['catalyst'], text: true, format: 'text', color: 'none', hide: { maxAgeDays: 30 } }
const pe: CardItem = { id: 'pe', label: 'PE', formula: 'pe_ttm', refs: ['pe_ttm'], format: 'number', color: 'none', hide: {} }

const payload = (items: CardItem[], extra: Partial<CardsPayload> = {}): CardsPayload => ({
  items, keys, maxVisible: 4, phoneMax: 2, today: '2026-12-17', ...extra,
})

const fields: Record<string, CardFieldValue> = {
  expected_price: { v: '43.58', r: 7, d: '2026-12-15', h: '2027-06-30' },
  report_price: { v: '35.72', r: 7, d: '2026-12-15', h: '2027-06-30' },
  rating: { v: '增持', r: 7, d: '2026-12-15' },
  catalyst: { v: 'New scooters', r: 7, d: '2026-10-01' },
  pe_ttm: { v: '23.4', r: 7, d: '2026-12-15' },
}

// last is integer fen, as quotes carry it.
const ev = (item: CardItem, opts: { last?: number; answered?: boolean; f?: Record<string, CardFieldValue>; today?: string } = {}) => {
  const cards = prepareCards(payload([quoteItem, item], opts.today ? { today: opts.today } : {}))
  const quote = opts.last == null ? undefined : { last: opts.last, change: 0, changePct: 0 }
  return evalCardItem(cards, cards.items[0], opts.f ?? fields, quote as never, opts.answered ?? true)
}

describe('prepareCards', () => {
  it('reads an older server as the price line alone', () => {
    const c = prepareCards(undefined)
    expect(c.quote).toBe(true)
    expect(c.needsQuotes).toBe(true)
    expect(c.items).toEqual([])
  })

  it('asks for quotes only when the price line or a live formula needs them', () => {
    expect(prepareCards(payload([])).needsQuotes).toBe(false)
    expect(prepareCards(payload([atReport, rating])).needsQuotes).toBe(false)
    expect(prepareCards(payload([upside])).needsQuotes).toBe(true)
    expect(prepareCards(payload([quoteItem])).needsQuotes).toBe(true)
  })

  it('keeps where the price line sits relative to the items', () => {
    expect(prepareCards(payload([quoteItem, upside])).quoteFirst).toBe(true)
    expect(prepareCards(payload([upside, quoteItem])).quoteFirst).toBe(false)
  })

  it('drops an item whose formula does not parse against the keys sent', () => {
    const broken: CardItem = { ...pe, id: 'broken', formula: 'gone_key * 2', refs: ['gone_key'] }
    expect(prepareCards(payload([broken, pe])).items.map((p) => p.item.id)).toEqual(['pe'])
  })
})

describe('evalCardItem', () => {
  it('computes against the live price', () => {
    expect(ev(upside, { last: 3592 })).toMatchObject({ state: 'shown', text: '+21.3%', tone: 'up', fromReport: false })
  })

  it('waits for the quote batch rather than showing the report-date figure first', () => {
    expect(ev(upside, { answered: false })).toEqual({ state: 'pending' })
  })

  it('falls back to the report price, marked, once the batch answered without one', () => {
    expect(ev(upside, { answered: true })).toMatchObject({ state: 'shown', text: '+22.0%', fromReport: true })
  })

  it('shows nothing when an operand is missing', () => {
    const { report_price: _, ...noRef } = fields
    expect(ev(upside, { answered: true, f: noRef })).toEqual({ state: 'none', reason: 'missing' })
    expect(ev(pe, { f: {} })).toEqual({ state: 'none', reason: 'missing' })
  })

  it('colours a negative calculation down and a rounded zero neutral', () => {
    expect(ev(upside, { last: 5000 })).toMatchObject({ text: '-12.8%', tone: 'down' })
    expect(ev(upside, { last: 4358 })).toMatchObject({ text: '0.0%', tone: 'neutral' })
  })

  it('takes an enum value’s tone, and none for plain text', () => {
    expect(ev(rating)).toMatchObject({ state: 'shown', text: '增持', tone: 'up' })
    expect(ev(rating, { f: { rating: { ...fields.rating, v: '减持' } } })).toMatchObject({ tone: 'down' })
    expect(ev(catalyst, { today: '2026-10-20' })).toMatchObject({ text: 'New scooters', tone: 'neutral' })
  })

  it('hides a value past its horizon or older than the age limit', () => {
    expect(ev(upside, { last: 3592, today: '2027-07-01' })).toEqual({ state: 'none', reason: 'hidden' })
    expect(ev(catalyst)).toEqual({ state: 'none', reason: 'hidden' }) // 77 days old, limit 30
    expect(ev(catalyst, { today: '2026-10-31' })).toMatchObject({ state: 'shown' }) // exactly 30
  })

  it('lists the reports its values came from, once each', () => {
    const d = ev(atReport)
    expect(d.state === 'shown' && d.sources).toEqual([{ r: 7, d: '2026-12-15' }])
  })
})

describe('formatCardNumber', () => {
  it('formats each kind with its default decimals, rounding half away from zero', () => {
    expect(formatCardNumber(0.21325, 'percent')).toBe('+21.3%')
    expect(formatCardNumber(-0.00049, 'percent')).toBe('0.0%')
    expect(formatCardNumber(-0.12345, 'percent', 2)).toBe('-12.35%')
    expect(formatCardNumber(43.585, 'price')).toBe('43.59')
    expect(formatCardNumber(23.4, 'number')).toBe('23.4')
    expect(formatCardNumber(23.456, 'number')).toBe('23.46')
    expect(formatCardNumber(23, 'number', 1)).toBe('23.0')
  })
})

describe('visibleCount', () => {
  it('folds what does not fit into +N, with fewer on a phone', () => {
    const c = prepareCards(payload([upside, atReport, rating, catalyst, pe], { maxVisible: 3, phoneMax: 1 }))
    expect(visibleCount(c, false)).toBe(3)
    expect(visibleCount(c, true)).toBe(1)
    expect(visibleCount(prepareCards(payload([upside])), false)).toBe(1)
  })
})
