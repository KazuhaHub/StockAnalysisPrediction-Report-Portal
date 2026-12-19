import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { api } from '../api/client'
import { preferencesSettling, registerPreferenceApplier, savePreference, subscribePreferencesSettling } from './accountPrefs'
import { parseHomeView, type HomeView } from './homeView'

// Saved home views (ADR 0055 section 4). The reader's own views follow the account (the preferences
// `home.views` and `home.view_default`, ADR 0053); the site's shared views and its default are a
// site setting the administrators edit on the home page itself.

export interface SavedView {
  id: string
  name: string
  view: HomeView
}

export interface SharedViews {
  revision: number
  /** The site default's id; '' is the built-in view. */
  default: string
  /** The live range's days (ADR 0055 section 3). */
  liveDays: number
  views: SavedView[]
}

/** The built-in view (cards, no filters, newest first): never stored, always first among the site's. */
export const BUILTIN_VIEW_ID = 'all'
export const MAX_MY_VIEWS = 20
export const MAX_SHARED_VIEWS = 30
export const MY_VIEWS_MAX_BYTES = 16384
export const VIEW_NAME_MAX = 30
export const LIVE_DAYS = [30, 60, 90] as const

const ID = /^[a-z0-9_-]{1,32}$/

function readSaved(raw: unknown): SavedView | null {
  if (!raw || typeof raw !== 'object') return null
  const o = raw as Record<string, unknown>
  const name = typeof o.name === 'string' ? o.name.trim() : ''
  if (typeof o.id !== 'string' || !ID.test(o.id) || o.id === BUILTIN_VIEW_ID || !name || [...name].length > VIEW_NAME_MAX) return null
  const view = parseHomeView(JSON.stringify(o.view ?? null))
  return view ? { id: o.id, name, view } : null
}

function readList(raw: unknown, max: number): SavedView[] {
  if (!Array.isArray(raw)) return []
  const out: SavedView[] = []
  for (const x of raw) {
    const v = readSaved(x)
    if (v && !out.some((o) => o.id === v.id)) out.push(v)
  }
  return out.slice(0, max)
}

/** A stored list of views; broken or repeated entries are dropped. */
export function parseSavedViews(raw: string | null): SavedView[] {
  if (!raw) return []
  try {
    return readList(JSON.parse(raw), MAX_MY_VIEWS)
  } catch {
    return []
  }
}

/** The site's views as GET /api/home/views answers them. */
export function readSharedViews(raw: unknown): SharedViews {
  const o = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const views = readList(o.views, MAX_SHARED_VIEWS)
  const def = typeof o.default === 'string' && views.some((v) => v.id === o.default) ? o.default : ''
  const days = (LIVE_DAYS as readonly number[]).includes(o.liveDays as number) ? (o.liveDays as number) : 90
  return { revision: typeof o.revision === 'number' ? o.revision : 0, default: def, liveDays: days, views }
}

/** A fresh view id. */
export const newViewId = () => `v${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`

// ---- the reader's own views ----

export interface MyViews {
  views: SavedView[]
  defaultId: string | null
}

const VIEWS_KEY = 'rp.home.views'
const DEFAULT_KEY = 'rp.home.view_default'
const listeners = new Set<() => void>()
let mine: MyViews = readLocal()

function readLocal(): MyViews {
  try {
    const id = localStorage.getItem(DEFAULT_KEY)
    return { views: parseSavedViews(localStorage.getItem(VIEWS_KEY)), defaultId: id && ID.test(id) ? id : null }
  } catch {
    return { views: [], defaultId: null }
  }
}

function store(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key)
    else localStorage.setItem(key, value)
  } catch {
    // The browser copy only speeds up the first paint; the account keeps the views.
  }
}

function publish(next: MyViews) {
  mine = next
  listeners.forEach((l) => l())
}

registerPreferenceApplier(
  'home.views',
  (raw) => {
    store(VIEWS_KEY, raw)
    publish({ ...mine, views: parseSavedViews(raw) })
  },
  () => {
    store(VIEWS_KEY, null)
    publish({ ...mine, views: [] })
  },
)
registerPreferenceApplier(
  'home.view_default',
  (raw) => {
    store(DEFAULT_KEY, raw)
    publish({ ...mine, defaultId: ID.test(raw) ? raw : null })
  },
  () => {
    store(DEFAULT_KEY, null)
    publish({ ...mine, defaultId: null })
  },
)

export const getMyViews = () => mine
// Whether the account's views have arrived: the opening view depends on the reader's default, which a
// read under way (at sign-in, or the one registering above starts when this module loads late) may change.
export const myViewsSettled = () => !preferencesSettling()

/** Saves the reader's views to this browser and the account; false (and nothing saved) past the account's limit. */
export function saveMyViews(views: SavedView[]): boolean {
  const raw = JSON.stringify(views)
  if (views.length > MAX_MY_VIEWS || new TextEncoder().encode(raw).length > MY_VIEWS_MAX_BYTES) return false
  store(VIEWS_KEY, raw)
  publish({ ...mine, views })
  savePreference('home.views', raw)
  return true
}

/** The view the home page opens on for this reader; null leaves it to the site. */
export function setMyDefault(id: string | null) {
  store(DEFAULT_KEY, id)
  publish({ ...mine, defaultId: id })
  savePreference('home.view_default', id)
}

/** For tests. */
export function resetMyViews() {
  store(VIEWS_KEY, null)
  store(DEFAULT_KEY, null)
  publish({ views: [], defaultId: null })
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}

export function useMyViews(): MyViews {
  return useSyncExternalStore(subscribe, () => mine)
}

/** False while the account's views and default may still change (see myViewsSettled). */
export function useMyViewsSettled(): boolean {
  return useSyncExternalStore(subscribePreferencesSettling, myViewsSettled)
}

/** Which view a plain home address opens: the reader's default, else the site's, else the built-in one. */
export function openingViewId(my: MyViews, shared: SharedViews): string {
  const exists = (id: string | null) => !!id && (id === BUILTIN_VIEW_ID || my.views.some((v) => v.id === id) || shared.views.some((v) => v.id === id))
  if (exists(my.defaultId)) return my.defaultId as string
  return shared.default || BUILTIN_VIEW_ID
}

// ---- the site's views ----

/** Thrown by saveSharedViews when another administrator saved first. */
export class SharedViewsConflict extends Error {}

export function useSharedViews(): { shared: SharedViews | null; reload: () => Promise<void>; save: (next: SharedViews) => Promise<void> } {
  const [shared, setShared] = useState<SharedViews | null>(null)
  const reload = useCallback(
    () =>
      api
        .get('/api/home/views')
        .then((r) => setShared(readSharedViews(r)))
        // Without the site's views the page still works on the built-in one and the reader's own.
        .catch(() => setShared((s) => s ?? readSharedViews(null))),
    [],
  )
  useEffect(() => {
    void reload()
  }, [reload])
  const save = useCallback(
    async (next: SharedViews) => {
      try {
        const r = await api.put<{ revision: number }>('/api/admin/home-views', next)
        setShared({ ...next, revision: r.revision })
      } catch (e) {
        if ((e as { status?: number }).status === 409) {
          await reload()
          throw new SharedViewsConflict()
        }
        throw e
      }
    },
    [reload],
  )
  return { shared, reload, save }
}
