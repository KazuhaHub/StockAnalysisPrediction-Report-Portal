import { afterEach, describe, expect, it, vi } from 'vitest'
import { api, ApiError } from '../api/client'
import { claimReadQuotaNotice, onReadQuota, parseReadQuota, readQuotaBlock } from './readQuota'

const body = { error: 'read_quota', code: 'read_quota', limit: 300, used: 300, resets_at: '2026-12-27T00:00:00Z', export_allowed: true }

afterEach(() => {
  vi.unstubAllGlobals()
  onReadQuota(null)
  localStorage.clear()
})

describe('read quota', () => {
  it('reads the block out of a 429 read_quota error only', () => {
    expect(readQuotaBlock(new ApiError(429, 'read_quota', 'read_quota', body))).toEqual({ limit: 300, used: 300, resets_at: body.resets_at, export_allowed: true })
    expect(readQuotaBlock(new ApiError(429, 'slow down', 'rate_limited', {}))).toBeNull()
    expect(readQuotaBlock(new ApiError(403, 'read_quota', 'read_quota', body))).toBeNull()
    expect(readQuotaBlock(null)).toBeNull()
  })

  it('parses the used/limit header', () => {
    expect(parseReadQuota('240/300')).toEqual({ used: 240, limit: 300 })
    expect(parseReadQuota('x')).toBeNull()
    expect(parseReadQuota(null)).toBeNull()
  })

  it('reports the header from the shared fetch wrapper, and nothing without it', async () => {
    const seen = vi.fn()
    onReadQuota(seen)
    vi.stubGlobal('fetch', vi.fn()
      .mockResolvedValueOnce(new Response('{}', { headers: { 'X-Read-Quota': '241/300' } }))
      .mockResolvedValueOnce(new Response('{}')))
    await api.get('/api/run/a')
    await api.get('/api/run/a')
    expect(seen.mock.calls).toEqual([[{ used: 241, limit: 300 }]])
  })

  it('claims the notice once per account per calendar day', () => {
    const day1 = new Date(2026, 11, 26, 10)
    expect(claimReadQuotaNotice('alice', day1)).toBe(true)
    expect(claimReadQuotaNotice('alice', new Date(2026, 11, 26, 23))).toBe(false)
    expect(claimReadQuotaNotice('bob', day1)).toBe(true)
    expect(claimReadQuotaNotice('alice', new Date(2026, 11, 27, 1))).toBe(true)
  })
})
