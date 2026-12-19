import { describe, expect, it } from 'vitest'
import { prepareCards } from './cardFields'
import type { CardsPayload, Group } from '../api/types'
import type { CardQuote } from './useHomeQuotes'
import { condFromParam, condIsLive, condKind, condNumber, condToParam, filterGroupsLive, readCond, testCond, type HomeCond } from './homeConds'

const payload: CardsPayload = {
  items: [
    { id: 'price', builtin: 'quote', hide: {} },
    { id: 'upside', label: '现价期望收益率', formula: 'expected_price / live - 1', format: 'percent', hide: {} },
    { id: 'rating', label: '评级', formula: 'rating', text: true, color: 'enum', hide: {} },
    { id: 'pe', label: '市盈率', formula: 'pe', format: 'number', hide: {} },
  ],
  keys: {
    expected_price: { type: 'price', source: 'system' },
    rating: { type: 'enum', source: 'report', enumValues: [{ v: '买入' }, { v: '增持' }, { v: '减持' }] },
    pe: { type: 'number', source: 'report' },
  },
  maxVisible: 6,
  phoneMax: 4,
  today: '2026-12-18',
} as unknown as CardsPayload
const cards = prepareCards(payload)

describe('home field conditions (ADR 0055 section 2)', () => {
  it('round-trips through the address bar, an enum list as JSON', () => {
    const conds: HomeCond[] = [
      { item: 'upside', op: 'gt', v: '10' },
      { item: 'rating', op: 'in', v: ['买入', '增持'] },
    ]
    for (const c of conds) expect(condFromParam(condToParam(c))).toEqual(c)
    expect(condToParam(conds[1])).toBe('rating:in:["买入","增持"]')
  })

  it('drops a malformed condition', () => {
    for (const bad of ['', 'upside', 'upside:gt', 'upside:gt:x', 'upside:between:1', 'rating:in:买入', 'rating:in:[]', 'UP:gt:1']) {
      expect(condFromParam(bad)).toBeNull()
    }
  })

  it('knows which conditions need the live price', () => {
    expect(condIsLive({ item: 'price', op: 'gt', v: '1' }, cards)).toBe(true)
    expect(condIsLive({ item: 'change', op: 'gt', v: '1' }, cards)).toBe(true)
    expect(condIsLive({ item: 'upside', op: 'gt', v: '1' }, cards)).toBe(true)
    expect(condIsLive({ item: 'pe', op: 'lt', v: '20' }, cards)).toBe(false)
    expect(condIsLive({ item: 'rating', op: 'in', v: ['买入'] }, cards)).toBe(false)
  })

  it('offers number operators on numbers and list operators on enums', () => {
    expect(condKind('upside', cards)).toMatchObject({ kind: 'number', percent: true })
    expect(condKind('rating', cards)).toMatchObject({ kind: 'enum', values: ['买入', '增持', '减持'] })
    expect(condKind('change', cards)).toMatchObject({ kind: 'number', percent: true })
    expect(condKind('nope', cards)).toBeNull()
  })

  it('compares a percent item as the card prints it, and fails a missing value except "not one of"', () => {
    const up = { item: 'upside', op: 'gt', v: '10' } as HomeCond
    expect(testCond(up, 0.1004, cards)).toBe(false) // prints +10.0%
    expect(testCond(up, 0.1006, cards)).toBe(true) // prints +10.1%
    expect(testCond({ ...up, op: 'eq', v: '10' }, 0.0996, cards)).toBe(true)
    expect(testCond(up, null, cards)).toBe(false)
    expect(testCond({ item: 'rating', op: 'nin', v: ['减持'] }, null, cards)).toBe(true)
    expect(testCond({ item: 'rating', op: 'in', v: ['减持'] }, null, cards)).toBe(false)
    expect(testCond({ item: 'rating', op: 'in', v: ['买入', '增持'] }, '增持', cards)).toBe(true)
  })

  it('filters the live range by the live conditions only, keeping its order', () => {
    const g = (symbol: string, expected: number): Group =>
      ({ key: symbol, symbol, market: 'sh', name: symbol, date: '2026-12-17', kind: '', kinds: [], src: 'new', n: 1, members: [], fields: { expected_price: { v: String(expected), r: 1, d: '2026-12-17' } } }) as Group
    const groups = [g('600001', 12), g('600002', 10.5), g('600003', 13)]
    const quotes = new Map(groups.map((x) => [`sh${x.symbol}`, { symbol: x.symbol, market: 'sh', name: '', currency: 'CNY', kind: 'stock', last: 1000, change: 0, changePct: '1.00', phase: 'trading' } as CardQuote]))
    const out = filterGroupsLive(groups, [{ item: 'upside', op: 'gte', v: '20' }, { item: 'pe', op: 'lt', v: '1' }], cards, quotes, true)
    expect(out.map((x) => x.symbol)).toEqual(['600001', '600003'])
  })

  it('writes an entered number as plain decimals, never in exponent form', () => {
    expect(condNumber(12.5)).toBe('12.5')
    expect(condNumber(-3)).toBe('-3')
    expect(condNumber(0.0000001)).toBe('0.0000001')
    expect(condNumber(1e21)).toBe('1000000000000000000000')
    expect(condNumber(Number.NaN)).toBeNull()
    // What it writes is what the condition reader accepts.
    expect(readCond({ item: 'x', op: 'gt', v: condNumber(0.0000001) })).not.toBeNull()
  })
})
