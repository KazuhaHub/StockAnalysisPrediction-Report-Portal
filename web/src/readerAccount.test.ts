import { afterEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('./api/client', () => ({ api: apiMock }))

import { getReaderPrefs, setReaderPrefs } from './reader'
import { syncAccountPreferences } from './lib/accountPrefs'

describe('reading settings follow the account', () => {
  afterEach(() => syncAccountPreferences(''))

  it('takes the saved values, clamped, and sends later changes as text', async () => {
    apiMock.patch.mockReset().mockResolvedValue({ preferences: {} })
    apiMock.get.mockReset().mockResolvedValue({ preferences: { 'reader.font_size': '20', 'reader.wide': 'true' } })
    await syncAccountPreferences('alice')
    expect(getReaderPrefs().fontSize).toBe(20)
    expect(getReaderPrefs().wide).toBe(true)
    expect(apiMock.patch).not.toHaveBeenCalled()

    setReaderPrefs({ fontWeight: 600 })
    expect(apiMock.patch).toHaveBeenCalledWith('/api/me/preferences', { 'reader.font_weight': '600' })
  })
})
