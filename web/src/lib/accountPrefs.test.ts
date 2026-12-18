import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('../api/client', () => ({ api: apiMock }))

import { registerPreferenceApplier, savePreference, syncAccountPreferences } from './accountPrefs'

const flush = () => new Promise((r) => setTimeout(r, 0))

describe('account preferences', () => {
  const applied: Array<[string, string]> = []
  const unregister: Array<() => void> = []
  beforeEach(() => {
    apiMock.get.mockReset()
    apiMock.patch.mockReset().mockResolvedValue({ preferences: {} })
    applied.length = 0
    for (const key of ['theme', 'market_colors'] as const) {
      unregister.push(registerPreferenceApplier(key, (v) => {
        applied.push([key, v])
        // An applier calls the ordinary setter, which reports the change back: that must not be sent.
        savePreference(key, v)
      }))
    }
  })
  afterEach(() => {
    syncAccountPreferences('')
    unregister.splice(0).forEach((f) => f())
  })

  it('sends nothing while nobody is signed in', async () => {
    savePreference('theme', 'dark')
    await flush()
    expect(apiMock.patch).not.toHaveBeenCalled()
  })

  it('applies the account\'s saved values after sign-in, and keeps the browser\'s for the rest', async () => {
    apiMock.get.mockResolvedValue({ preferences: { market_colors: 'green_up', 'future.key': 'x' } })
    await syncAccountPreferences('alice')
    expect(apiMock.get).toHaveBeenCalledWith('/api/me/preferences')
    expect(applied).toEqual([['market_colors', 'green_up']])
    // Applying the account's values is not a change to send back.
    expect(apiMock.patch).not.toHaveBeenCalled()
  })

  it('sends a change, or a reset as null, while signed in', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('alice')
    savePreference('theme', 'dark')
    savePreference('market_colors', null)
    await flush()
    expect(apiMock.patch).toHaveBeenCalledWith('/api/me/preferences', { theme: 'dark' })
    expect(apiMock.patch).toHaveBeenCalledWith('/api/me/preferences', { market_colors: null })
  })

  it('ignores an answer that arrives after the reader changed', async () => {
    let answer!: (v: unknown) => void
    apiMock.get.mockImplementationOnce(() => new Promise((r) => { answer = r }))
    const first = syncAccountPreferences('alice')
    syncAccountPreferences('')
    answer({ preferences: { theme: 'dark' } })
    await first
    expect(applied).toEqual([])
  })

  it('keeps a change made while the account was being read', async () => {
    let answer!: (v: unknown) => void
    apiMock.get.mockImplementationOnce(() => new Promise((r) => { answer = r }))
    const sync = syncAccountPreferences('alice')
    savePreference('theme', 'dark')
    // The read was answered before the write landed, so it still holds the older value.
    answer({ preferences: { theme: 'light', market_colors: 'green_up' } })
    await sync
    expect(applied).toEqual([['market_colors', 'green_up']])
    await flush()
    expect(apiMock.patch).toHaveBeenCalledWith('/api/me/preferences', { theme: 'dark' })
  })

  it('sends one write at a time, folding changes made meanwhile into the next', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('alice')
    let land!: (v: unknown) => void
    apiMock.patch.mockImplementationOnce(() => new Promise((r) => { land = r }))
    savePreference('theme', 'dark')
    savePreference('market_colors', 'green_up')
    savePreference('theme', 'light')
    savePreference('theme', 'auto')
    expect(apiMock.patch).toHaveBeenCalledTimes(1)
    land({ preferences: {} })
    await flush()
    await flush()
    expect(apiMock.patch).toHaveBeenCalledTimes(2)
    expect(apiMock.patch).toHaveBeenLastCalledWith('/api/me/preferences', { market_colors: 'green_up', theme: 'auto' })
  })

  it('drops unsent changes when the reader changes', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('alice')
    let land!: (v: unknown) => void
    apiMock.patch.mockImplementationOnce(() => new Promise((r) => { land = r }))
    savePreference('theme', 'dark')
    savePreference('market_colors', 'green_up')
    await syncAccountPreferences('bob')
    land({ preferences: {} })
    await flush()
    await flush()
    expect(apiMock.patch).toHaveBeenCalledTimes(1)
  })

  it('keeps working when the server cannot be reached', async () => {
    apiMock.get.mockRejectedValue(new Error('down'))
    await syncAccountPreferences('alice')
    apiMock.patch.mockRejectedValue(new Error('down'))
    savePreference('theme', 'dark')
    await flush()
    expect(applied).toEqual([])
  })

  // A personal key (the home view) belongs to the reader, not the browser: the next person at a shared
  // browser must not inherit it when their account holds none.
  it('forgets a personal key the account does not hold, and on sign-out', async () => {
    const forgot: string[] = []
    unregister.push(registerPreferenceApplier('home.views', () => {}, () => forgot.push('home.views')))
    apiMock.get.mockResolvedValue({ preferences: { theme: 'dark' } })
    await syncAccountPreferences('bob')
    expect(forgot).toEqual(['home.views'])
    await syncAccountPreferences('')
    expect(forgot).toEqual(['home.views', 'home.views'])
  })
})
