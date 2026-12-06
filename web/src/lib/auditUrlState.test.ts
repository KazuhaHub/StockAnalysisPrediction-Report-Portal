import { describe, expect, it } from 'vitest'
import { AUDIT_URL_DEFAULTS, readAuditUrl, writeAuditUrl, auditUrlKeys } from './auditUrlState'

describe('audit filters in the address', () => {
  it('reads the defaults from an empty address', () => {
    expect(readAuditUrl(new URLSearchParams(), 'a_')).toEqual(AUDIT_URL_DEFAULTS)
  })

  it('round-trips category, conditions, range, search, source and page under a prefix', () => {
    const state = {
      category: 'auth',
      conditions: [{ field: 'action' as const, op: 'is' as const, value: 'login.ok' }, { field: 'ip' as const, op: 'is_not' as const, value: '10.0.0.1' }],
      range: { preset: '7d' as const },
      q: 'hello world',
      source: 'people' as const,
      page: 3,
    }
    const params = writeAuditUrl(new URLSearchParams('tab=audit'), 'a_', state)
    expect(params.get('tab')).toBe('audit')
    expect(params.get('a_cat')).toBe('auth')
    expect(params.getAll('a_c')).toEqual(['action.is.login.ok', 'ip.is_not.10.0.0.1'])
    expect(readAuditUrl(params, 'a_')).toEqual(state)
  })

  it('keeps an absolute range and omits values that equal the defaults', () => {
    const range = { from: '2026-12-01T00:00:00.000Z', to: '2026-12-02T00:00:00.000Z' }
    const params = writeAuditUrl(new URLSearchParams(), 'a_', { ...AUDIT_URL_DEFAULTS, range })
    expect(params.get('a_from')).toBe(range.from)
    expect(params.get('a_to')).toBe(range.to)
    expect(params.has('a_range')).toBe(false)
    expect(params.has('a_src')).toBe(false)
    expect(params.has('a_page')).toBe(false)
    expect(readAuditUrl(params, 'a_').range).toEqual(range)
  })

  it('ignores malformed values instead of throwing', () => {
    const state = readAuditUrl(new URLSearchParams('a_c=nonsense&a_c=bogus.is.x&a_range=yesterday&a_src=moon&a_page=-4'), 'a_')
    expect(state).toEqual(AUDIT_URL_DEFAULTS)
  })

  it('lists its own keys so a draft guard can ignore them', () => {
    expect(auditUrlKeys('a_')).toEqual(expect.arrayContaining(['a_cat', 'a_c', 'a_range', 'a_from', 'a_to', 'a_q', 'a_src', 'a_page']))
  })
})
