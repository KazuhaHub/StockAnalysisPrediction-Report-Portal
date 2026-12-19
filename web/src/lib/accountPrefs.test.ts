import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('../api/client', () => ({ api: apiMock }))

import { preferencesSettling, registerPreferenceApplier, subscribePreferencesSettling, savePreference, syncAccountPreferences } from './accountPrefs'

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
    await syncAccountPreferences('')
    unregister.push(registerPreferenceApplier('home.views', () => {}, () => forgot.push('home.views')))
    // Nobody is signed in, so registering already drops it.
    expect(forgot).toEqual(['home.views'])
    apiMock.get.mockResolvedValue({ preferences: { theme: 'dark' } })
    await syncAccountPreferences('bob')
    expect(forgot).toEqual(['home.views', 'home.views'])
    await syncAccountPreferences('')
    expect(forgot).toEqual(['home.views', 'home.views', 'home.views'])
  })
  // A module loaded after the read (a lazily loaded page) still gets the account's values: the read
  // answered before its applier existed.
  it('hands the account\'s values to an applier registered after the read', async () => {
    apiMock.get.mockResolvedValue({ preferences: { 'home.views': '[1]' } })
    await syncAccountPreferences('alice')
    // Another tab saved newer views since: the late applier reads the account again, not the old answer.
    apiMock.get.mockResolvedValue({ preferences: { 'home.views': '[2]' } })
    const got: string[] = []
    const forgot: string[] = []
    unregister.push(registerPreferenceApplier('home.views', (v) => got.push(v)))
    unregister.push(registerPreferenceApplier('home.view_default', () => got.push('x'), () => forgot.push('default')))
    await flush()
    expect(got).toEqual(['[2]'])
    // The account holds no default: the browser's copy is dropped, as the read would have done.
    expect(forgot).toEqual(['default'])
    // One read for both keys, and nothing sent back.
    expect(apiMock.get).toHaveBeenCalledTimes(2)
    expect(apiMock.patch).not.toHaveBeenCalled()
  })

  it('does not replay over a change made in this tab, nor before the read answers', async () => {
    let answer!: (v: unknown) => void
    apiMock.get.mockReturnValue(new Promise((r) => (answer = r)))
    const reading = syncAccountPreferences('alice')
    const got: string[] = []
    unregister.push(registerPreferenceApplier('home.views', (v) => got.push(v)))
    expect(got).toEqual([]) // nothing known yet; the read itself applies it
    answer({ preferences: { 'home.views': '[1]', 'home.view_default': 'a' } })
    await reading
    expect(got).toEqual(['[1]'])
    savePreference('home.view_default', 'b')
    const late: string[] = []
    unregister.push(registerPreferenceApplier('home.view_default', (v) => late.push(v)))
    await flush()
    expect(late).toEqual([])
  })

  it('makes a late personal key forget the browser\'s copy after sign-out', async () => {
    apiMock.get.mockResolvedValue({ preferences: { 'home.views': '[1]' } })
    await syncAccountPreferences('alice')
    await syncAccountPreferences('')
    const got: string[] = []
    const forgot: string[] = []
    unregister.push(registerPreferenceApplier('home.views', (v) => got.push(v), () => forgot.push('views')))
    expect(got).toEqual([])
    expect(forgot).toEqual(['views'])
  })

  it('never hands a late answer to the next reader', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('alice')
    let answer!: (v: unknown) => void
    apiMock.get.mockReturnValueOnce(new Promise((r) => (answer = r)))
    const got: string[] = []
    unregister.push(registerPreferenceApplier('home.views', (v) => got.push(v)))
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('bob')
    answer({ preferences: { 'home.views': '["alice"]' } })
    await flush()
    expect(got).toEqual([])
  })

  it('leaves the browser copy when the late read fails, and reads again for the next page', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('alice')
    apiMock.get.mockRejectedValueOnce(new Error('down'))
    const got: string[] = []
    const forgot: string[] = []
    unregister.push(registerPreferenceApplier('home.views', (v) => got.push(v), () => forgot.push('x')))
    await flush()
    expect([got, forgot]).toEqual([[], []])
    apiMock.get.mockResolvedValue({ preferences: { 'home.view_default': 'a' } })
    unregister.push(registerPreferenceApplier('home.view_default', (v) => got.push(v)))
    await flush()
    expect(got).toEqual(['a'])
  })

  // StrictMode registers, unregisters and registers again: one read, applied by the live applier only.
  it('applies a late answer only to the applier still registered', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await syncAccountPreferences('alice')
    apiMock.get.mockClear().mockResolvedValue({ preferences: { 'home.views': '[1]' } })
    const first: string[] = []
    const second: string[] = []
    registerPreferenceApplier('home.views', (v) => first.push(v))()
    unregister.push(registerPreferenceApplier('home.views', (v) => second.push(v)))
    const gone: string[] = []
    registerPreferenceApplier('home.view_default', (v) => gone.push(v))()
    await flush()
    expect([first, second, gone]).toEqual([[], ['[1]'], []])
    expect(apiMock.get).toHaveBeenCalledTimes(1)
  })

  it('reports when the account\'s values are still on their way', async () => {
    let answer!: (v: unknown) => void
    apiMock.get.mockReturnValue(new Promise((r) => (answer = r)))
    const seen: boolean[] = []
    const off = subscribePreferencesSettling(() => seen.push(preferencesSettling()))
    const reading = syncAccountPreferences('alice')
    expect(preferencesSettling()).toBe(true)
    answer({ preferences: {} })
    await reading
    await flush()
    off()
    expect(preferencesSettling()).toBe(false)
    expect(seen).toEqual([true, false])
  })

  // A read that never answers must not hold a page back for good: after a while it stops counting.
  it('stops waiting for a read that does not answer', async () => {
    vi.useFakeTimers()
    try {
      apiMock.get.mockReturnValue(new Promise(() => {}))
      void syncAccountPreferences('alice')
      expect(preferencesSettling()).toBe(true)
      await vi.advanceTimersByTimeAsync(5000)
      expect(preferencesSettling()).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })
})
