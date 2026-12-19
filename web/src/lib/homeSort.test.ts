import { describe, expect, it } from 'vitest'
import { sortGroupsLive } from './homeSort'
import { prepareCards } from './cardFields'
import type { CardsPayload, Group } from '../api/types'
import type { CardQuote } from './useHomeQuotes'

const cards = prepareCards({
  items: [
    { id: 'quote', builtin: 'quote', hide: {} },
    { id: 'upside', label: 'Upside', formula: 'expected_price / live - 1', format: 'percent', hide: {} },
  ],
  keys: { expected_price: { type: 'price', source: 'system' }, report_price: { type: 'price', source: 'system' } },
  maxVisible: 4,
  phoneMax: 2,
  today: '2026-12-18',
} as CardsPayload)

const g = (symbol: string, expected?: string): Group => ({
  key: symbol, symbol, market: 'sh', name: symbol, date: '2026-12-01', kind: '', kinds: [], src: 'new', n: 1, members: [],
  fields: expected ? { expected_price: { v: expected, r: 1, d: '2026-12-01' } } : undefined,
})
const q = (symbol: string, last: number, pct: string): CardQuote => ({ symbol, market: 'sh', name: symbol, currency: 'CNY', kind: 'stock', last, change: 0, changePct: pct, phase: 'trading' })

const quotes = new Map([
  ['sh600001', q('600001', 1000, '1.5')],
  ['sh600002', q('600002', 2000, '-3')],
  ['sh600003', q('600003', 500, '0.2')],
])
const groups = [g('600001', '12'), g('600002', '20'), g('600003', '6'), g('600004', '9')]
const order = (gs: Group[]) => gs.map((x) => x.symbol).join(',')

describe('sorting the live range in the page', () => {
  it('sorts by price and by change, a card without a quote last in both directions', () => {
    expect(order(sortGroupsLive(groups, { key: 'price', dir: 'asc' }, cards, quotes, true))).toBe('600003,600001,600002,600004')
    expect(order(sortGroupsLive(groups, { key: 'price', dir: 'desc' }, cards, quotes, true))).toBe('600002,600001,600003,600004')
    expect(order(sortGroupsLive(groups, { key: 'change', dir: 'desc' }, cards, quotes, true))).toBe('600001,600003,600002,600004')
  })

  it('sorts by a formula over the live price as the cards print it', () => {
    // 12/10-1 = 20%, 20/20-1 = 0%, 6/5-1 = 20% (tie keeps the range's order), 600004 has no quote and no stand-in.
    expect(order(sortGroupsLive(groups, { key: 'item:upside', dir: 'desc' }, cards, quotes, true))).toBe('600001,600003,600002,600004')
  })

  it('keeps the range order while prices have not answered', () => {
    expect(order(sortGroupsLive(groups, { key: 'item:upside', dir: 'desc' }, cards, new Map(), false))).toBe('600001,600002,600003,600004')
  })

  // With a quote missing for a card that has a report-price stand-in, the stand-in is not the live
  // order: the card goes with those that have no value.
  it('puts a card whose quote did not arrive last, even when a report-price stand-in exists', () => {
    const withStandIn = { ...g('600005', '30'), fields: { expected_price: { v: '30', r: 1, d: '2026-12-01' }, report_price: { v: '10', r: 1, d: '2026-12-01' } } }
    const sorted = sortGroupsLive([withStandIn, ...groups.slice(0, 3)], { key: 'item:upside', dir: 'desc' }, cards, quotes, true)
    expect(order(sorted).split(',').pop()).toBe('600005')
  })
})
