import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('../api/client', () => ({ api: apiMock }))

import { DEFAULT_VIEW } from './homeView'

// The home page is loaded lazily, so lib/homeViews usually arrives after the account's preferences
// were read. Views saved from another device must still show up.
describe('personal home views loaded after sign-in', () => {
  // Each test loads fresh copies of both modules, as a page load would, so no order matters.
  let prefs: typeof import('./accountPrefs')
  beforeEach(async () => {
    vi.resetModules()
    apiMock.get.mockReset()
    apiMock.patch.mockReset()
    localStorage.clear()
    prefs = await import('./accountPrefs')
  })
  afterEach(() => prefs.syncAccountPreferences(''))

  it('takes the account\'s views and default when the module loads after the read', async () => {
    const views = [
      { id: 'favs', name: 'Favourites', view: { ...DEFAULT_VIEW, fav: true } },
      { id: 'reduce', name: 'Reduce', view: { ...DEFAULT_VIEW, mode: 'table' } },
    ]
    apiMock.get.mockResolvedValue({ preferences: { 'home.views': JSON.stringify(views), 'home.view_default': 'reduce' } })
    await prefs.syncAccountPreferences('admin')

    const { getMyViews } = await import('./homeViews')
    await new Promise((r) => setTimeout(r, 0))
    expect(getMyViews().views.map((v) => v.id)).toEqual(['favs', 'reduce'])
    expect(getMyViews().defaultId).toBe('reduce')
    expect(localStorage.getItem('rp.home.views')).toBe(JSON.stringify(views))
    expect(apiMock.patch).not.toHaveBeenCalled()
  })

  // Which view opens depends on the reader's default: the page waits for the account's answer rather
  // than opening the site's default and jumping when it arrives.
  it('says the personal views are settled only once the late read answered', async () => {
    apiMock.get.mockResolvedValue({ preferences: {} })
    await prefs.syncAccountPreferences('admin')
    let answer!: (v: unknown) => void
    apiMock.get.mockReturnValue(new Promise((r) => (answer = r)))
    const { getMyViews, myViewsSettled } = await import('./homeViews')
    expect(myViewsSettled()).toBe(false)
    answer({ preferences: { 'home.views': JSON.stringify([{ id: 'favs', name: 'F', view: DEFAULT_VIEW }]), 'home.view_default': 'favs' } })
    await new Promise((r) => setTimeout(r, 0))
    expect(myViewsSettled()).toBe(true)
    expect(getMyViews().defaultId).toBe('favs')
  })

  // Signing out and in again keeps the module loaded: the page must wait for the new reader's read too.
  it('waits again for the next reader\'s read', async () => {
    await prefs.syncAccountPreferences('')
    const { myViewsSettled } = await import('./homeViews')
    expect(myViewsSettled()).toBe(true)
    let answer!: (v: unknown) => void
    apiMock.get.mockReturnValue(new Promise((r) => (answer = r)))
    const reading = prefs.syncAccountPreferences('bob')
    expect(myViewsSettled()).toBe(false)
    answer({ preferences: {} })
    await reading
    await new Promise((r) => setTimeout(r, 0))
    expect(myViewsSettled()).toBe(true)
    await prefs.syncAccountPreferences('')
  })
})
