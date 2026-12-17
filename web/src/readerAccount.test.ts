import { afterEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('./api/client', () => ({ api: apiMock }))

import { getReaderPrefs, resetReaderPrefs, setReaderPrefs } from './reader'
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

  it('resets to the defaults and makes the account forget the saved values', async () => {
    apiMock.patch.mockReset().mockResolvedValue({ preferences: {} })
    apiMock.get.mockReset().mockResolvedValue({ preferences: { 'reader.font_size': '20', 'reader.wide': 'true' } })
    await syncAccountPreferences('alice')
    resetReaderPrefs()
    expect(getReaderPrefs()).toEqual({ fontSize: 15, fontWeight: 400, wide: false })
    await new Promise((r) => setTimeout(r, 0))
    const sent = Object.assign({}, ...apiMock.patch.mock.calls.map((c) => c[1]))
    expect(sent).toEqual({ 'reader.font_size': null, 'reader.font_weight': null, 'reader.wide': null })
  })
})
