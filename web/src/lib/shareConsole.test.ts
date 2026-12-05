import { describe, expect, it } from 'vitest'
import { fromConditions, isFiltered, listQuery, patchConsole, readConsole, toConditions } from './shareConsole'

const read = (qs: string) => readConsole(new URLSearchParams(qs))

describe('the console address', () => {
  it('defaults to the links in force, on page one', () => {
    const q = read('')
    expect(q.state).toBe('live')
    expect(q.page).toBe(1)
    expect(q.share).toBeNull()
    expect(isFiltered(q)).toBe(false)
    expect(listQuery(q)).toContain('state=live')
  })
  it('ignores values it does not know', () => {
    const q = read('state=bogus&sort=password&page=-3&share=abc')
    expect(q).toMatchObject({ state: 'live', sort: '', page: 1, share: null })
  })
  it('sends the unit chosen in the scope rail, and only then', () => {
    expect(listQuery(read(''))).not.toContain('ou=')
    expect(listQuery(read(''), 7)).toContain('ou=7')
  })
  it('resets to page one on any change to what the list shows', () => {
    const at = new URLSearchParams('page=4&state=all')
    for (const patch of [{ q: 'acme' }, { state: 'ended' as const }, { sort: '-expires' }, { filters: { sharer: 'li' } }]) {
      expect(patchConsole(at, patch).get('page')).toBeNull()
    }
  })
  it('keeps the page when only the page or the drawer changes', () => {
    const at = new URLSearchParams('page=4&state=all')
    expect(patchConsole(at, { share: 9 }).get('page')).toBe('4')
    expect(patchConsole(at, { page: 5 }).get('page')).toBe('5')
    expect(patchConsole(at, { page: 1 }).get('page')).toBeNull()
  })
  it('leaves the scope rail parameters alone and drops live from the address', () => {
    const next = patchConsole(new URLSearchParams('scope=ou&ou=7&state=all'), { state: 'live' })
    expect(next.get('scope')).toBe('ou')
    expect(next.get('ou')).toBe('7')
    expect(next.get('state')).toBeNull()
  })
  it('closes the drawer by clearing its parameter', () => {
    expect(patchConsole(new URLSearchParams('share=9'), { share: 0 }).get('share')).toBeNull()
  })
})

describe('the filter conditions', () => {
  it('round-trips every filter through the panel and the address', () => {
    const filters = {
      sharer: 'li', report_id: '12', passcode: 'yes', opened: 'never', no_expiry: '1',
      created_from: '2026-01-01', created_to: '2026-01-31', expires_from: '2026-02-01', opened_to: '2026-03-01',
    }
    const conditions = toConditions(filters)
    expect(conditions.map((c) => c.field).sort()).toEqual(['created', 'expires', 'last_opened', 'no_expiry', 'opened', 'passcode', 'report', 'sharer'])
    expect(fromConditions(conditions)).toEqual(filters)
  })
  it('keeps a range open at one end and drops a blank condition', () => {
    expect(fromConditions([{ field: 'expires', op: 'is', value: '2026-02-01..' }, { field: 'sharer', op: 'is', value: '  ' }]))
      .toEqual({ expires_from: '2026-02-01' })
  })
  it('sends the list endpoint\'s own parameter names', () => {
    const qs = new URLSearchParams(listQuery(read('report_id=5&no_expiry=1&expires_from=2026-02-01&opened_to=2026-03-01&sort=-opened')))
    expect(qs.get('report_id')).toBe('5')
    expect(qs.get('no_expiry')).toBe('1')
    expect(qs.get('expires_from')).toBe('2026-02-01')
    expect(qs.get('opened_to')).toBe('2026-03-01')
    expect(qs.get('sort')).toBe('-opened')
  })
})

describe('the report id filter', () => {
  it('reads only a positive whole number, so the list never asks for one the server would refuse', () => {
    expect(readConsole(new URLSearchParams('report_id=12')).filters.report_id).toBe('12')
    for (const bad of ['abc', '0', '-3', '1.5', '12x', '007']) {
      expect(readConsole(new URLSearchParams(`report_id=${bad}`)).filters.report_id).toBeUndefined()
    }
  })
})
