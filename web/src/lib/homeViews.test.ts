import { afterEach, describe, expect, it, vi } from 'vitest'

const saved: [string, string | null][] = []
vi.mock('./accountPrefs', () => ({
  registerPreferenceApplier: () => () => {},
  preferencesSettling: () => false,
  subscribePreferencesSettling: () => () => {},
  savePreference: (k: string, v: string | null) => saved.push([k, v]),
}))

import { DEFAULT_VIEW } from './homeView'
import {
  BUILTIN_VIEW_ID,
  MY_VIEWS_MAX_BYTES,
  getMyViews,
  openingViewId,
  parseSavedViews,
  readSharedViews,
  resetMyViews,
  saveMyViews,
  setMyDefault,
  type SavedView,
} from './homeViews'

const v = (id: string, name = id): SavedView => ({ id, name, view: { ...DEFAULT_VIEW, mode: 'table' } })

afterEach(() => {
  saved.length = 0
  resetMyViews()
})

describe('saved home views (ADR 0055 section 4)', () => {
  it('reads a stored list, dropping a broken or repeated entry and an unknown member', () => {
    const raw = JSON.stringify([v('a'), { id: 'a', name: 'again', view: DEFAULT_VIEW }, { id: 'B!', name: 'x', view: DEFAULT_VIEW }, { id: 'c', name: ' ', view: DEFAULT_VIEW }, { ...v('d'), extra: 1 }])
    expect(parseSavedViews(raw).map((x) => x.id)).toEqual(['a', 'd'])
    expect(parseSavedViews('nonsense')).toEqual([])
  })

  it('reads the site views, falling back to the built-in default when the default is gone', () => {
    const doc = readSharedViews({ revision: 3, default: 'gone', liveDays: 60, views: [v('s1')] })
    expect(doc).toMatchObject({ revision: 3, default: '', liveDays: 60 })
    expect(readSharedViews(null)).toEqual({ revision: 0, default: '', liveDays: 90, views: [] })
  })

  it('saves the reader\'s own views to the account, and refuses a list past the account limit', () => {
    expect(saveMyViews([v('a')])).toBe(true)
    expect(saved[saved.length - 1]?.[0]).toBe('home.views')
    expect(getMyViews().views.map((x) => x.id)).toEqual(['a'])
    const big = Array.from({ length: 20 }, (_, i) => ({ ...v(`v${i}`, '名'.repeat(30)), view: { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, types: Array.from({ length: 50 }, () => '很长的报告类型名称'.repeat(2)) } } }))
    expect(JSON.stringify(big).length).toBeGreaterThan(MY_VIEWS_MAX_BYTES / 3)
    expect(saveMyViews(big)).toBe(false)
    expect(getMyViews().views.map((x) => x.id)).toEqual(['a'])
  })

  it('opens the reader\'s default, else the site default, else the built-in view', () => {
    const shared = readSharedViews({ revision: 1, default: 's1', liveDays: 90, views: [v('s1')] })
    expect(openingViewId({ views: [v('m1')], defaultId: 'm1' }, shared)).toBe('m1')
    expect(openingViewId({ views: [], defaultId: 'm1' }, shared)).toBe('s1')
    expect(openingViewId({ views: [], defaultId: null }, readSharedViews(null))).toBe(BUILTIN_VIEW_ID)
  })

  it('clears the reader\'s default with a null', () => {
    setMyDefault('m1')
    setMyDefault(null)
    expect(saved).toEqual([['home.view_default', 'm1'], ['home.view_default', null]])
    expect(getMyViews().defaultId).toBeNull()
  })
})
