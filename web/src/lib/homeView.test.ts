import { describe, expect, it } from 'vitest'
import {
  DEFAULT_VIEW,
  activeFilterCount,
  homeViewFromSearch,
  homeViewQuery,
  homeViewToSearch,
  parseHomeView,
  sortIsLive,
  type HomeView,
} from './homeView'
import { prepareCards } from './cardFields'
import type { CardsPayload } from '../api/types'

const cards: CardsPayload = {
  items: [
    { id: 'quote', builtin: 'quote', hide: {} },
    { id: 'upside', label: 'Upside', formula: 'expected_price / live - 1', format: 'percent', hide: {} },
    { id: 'rating', label: 'Rating', formula: 'rating', format: 'text', hide: {} },
  ],
  keys: { expected_price: { type: 'price', source: 'system' }, rating: { type: 'enum', source: 'extract' } },
  maxVisible: 4,
  phoneMax: 2,
  today: '2026-12-18',
}

describe('the stored home view', () => {
  it('reads a stored view and drops what it does not understand', () => {
    const v = parseHomeView(
      JSON.stringify({ mode: 'table', sort: { key: 'item:upside', dir: 'asc' }, filters: { types: ['A', 3], date: { days: 7 }, fav: true }, extra: 1 }),
    )
    expect(v).toEqual({ ...DEFAULT_VIEW, mode: 'table', sort: { key: 'item:upside', dir: 'asc' }, filters: { ...DEFAULT_VIEW.filters, types: ['A'], date: { days: 7 }, fav: true } })
    expect(parseHomeView('nonsense')).toBeNull()
    expect(parseHomeView(JSON.stringify({ mode: 'grid' }))).toBeNull()
    // A preset that is not one is no date filter, not a broken view.
    expect(parseHomeView(JSON.stringify({ mode: 'cards', filters: { date: { days: 8 } } }))?.filters.date).toBeNull()
  })
})

describe('the view in the address bar', () => {
  it('round-trips through the URL', () => {
    const v: HomeView = {
      mode: 'list',
      sort: { key: 'name', dir: 'asc' },
      filters: { types: ['A', 'B'], date: { from: '2026-12-01', to: '2026-12-09' }, version: 'manual', kind: 'K', fav: true },
      conds: [],
      items: null,
    }
    const sp = homeViewToSearch(v)
    expect(sp.getAll('rtype')).toEqual(['A', 'B'])
    expect(homeViewFromSearch(sp)).toEqual(v)
  })

  it('writes nothing for the default view, so a plain address stays plain', () => {
    expect(homeViewToSearch(DEFAULT_VIEW).toString()).toBe('')
    expect(homeViewFromSearch(new URLSearchParams(''))).toBeNull()
  })

  it('still reads the pre-view sort values', () => {
    expect(homeViewFromSearch(new URLSearchParams('sort=date_asc'))?.sort).toEqual({ key: 'date', dir: 'asc' })
  })
})

describe('what the server is asked', () => {
  it('sends the basic filters and a stored sort', () => {
    const v: HomeView = { ...DEFAULT_VIEW, sort: { key: 'item:rating', dir: 'asc' }, filters: { ...DEFAULT_VIEW.filters, types: ['A', 'B'], date: { days: 30 }, fav: true } }
    const q = homeViewQuery(v)
    expect(q.getAll('rtype')).toEqual(['A', 'B'])
    expect(q.get('days')).toBe('30')
    expect(q.get('fav')).toBe('1')
    expect(q.get('sort')).toBe('item:rating')
    expect(q.get('dir')).toBe('asc')
    expect(q.get('live')).toBeNull()
  })

  it('knows which sorts are live, which the server answers with the live range', () => {
    const live: HomeView = { ...DEFAULT_VIEW, sort: { key: 'item:upside', dir: 'desc' } }
    const prepared = prepareCards(cards)
    expect(sortIsLive(live, prepared)).toBe(true)
    expect(sortIsLive({ ...DEFAULT_VIEW, sort: { key: 'price', dir: 'desc' } }, prepared)).toBe(true)
    expect(sortIsLive({ ...DEFAULT_VIEW, sort: { key: 'item:rating', dir: 'desc' } }, prepared)).toBe(false)
    const q = homeViewQuery(live)
    expect(q.get('sort')).toBe('item:upside')
  })

  it('counts the filters a reader set', () => {
    expect(activeFilterCount(DEFAULT_VIEW)).toBe(0)
    expect(activeFilterCount({ ...DEFAULT_VIEW, filters: { types: ['A'], date: { days: 7 }, version: 'x', kind: 'k', fav: true } })).toBe(5)
  })
})

describe('conditions and items in a view (step 2)', () => {
  const v: HomeView = {
    ...DEFAULT_VIEW,
    mode: 'list',
    conds: [{ item: 'upside', op: 'gt', v: '10' }, { item: 'rating', op: 'in', v: ['买入', '增持'] }],
    items: ['rating', 'upside'],
  }

  it('round-trips conditions and the chosen items through the address bar', () => {
    const sp = homeViewToSearch(v)
    expect(sp.getAll('cond')).toEqual(['upside:gt:10', 'rating:in:["买入","增持"]'])
    expect(sp.get('items')).toBe('rating,upside')
    expect(homeViewFromSearch(sp)).toEqual(v)
  })

  it('sends conditions to the server but not the items, which only change how cards print', () => {
    const q = homeViewQuery(v)
    expect(q.getAll('cond')).toHaveLength(2)
    expect(q.has('items')).toBe(false)
  })

  it('reads them from a stored view, dropping a broken condition and repeated items', () => {
    const raw = JSON.stringify({ ...v, conds: [...v.conds, { item: 'x', op: 'between', v: '1' }], items: ['rating', 'rating', 'BAD', 'upside'] })
    expect(parseHomeView(raw)).toEqual(v)
  })

  it('counts each condition as a filter', () => {
    expect(activeFilterCount(v)).toBe(2)
  })

  it('names the items "as the site lays them out" with null, which the address never writes', () => {
    expect(parseHomeView(JSON.stringify({ mode: 'cards' }))?.items).toBeNull()
    expect(homeViewToSearch(DEFAULT_VIEW).has('items')).toBe(false)
  })
})
