import { useSyncExternalStore } from 'react'
import { LIVE } from './cardFormula'
import type { PreparedCards } from './cardFields'
import { registerPreferenceApplier, savePreference } from './accountPrefs'

// The home page's view (ADR 0055): how the cards are shown, which basic filters narrow them and
// what they are sorted by.
//
// The address bar is the source of truth while the page is open, so a view can be shared, reloaded
// and stepped back through. The view the reader last used is also kept (in localStorage for the
// first paint and in the account preference `home.view`), and opening the home page with no view in
// the address bar opens that one.

export type HomeMode = 'cards' | 'table' | 'list'
export const HOME_MODES: HomeMode[] = ['cards', 'table', 'list']
export const DATE_PRESETS = [7, 30, 90] as const

export type HomeDate = { days: number } | { from: string; to: string } | null

export interface HomeFilters {
  types: string[]
  date: HomeDate
  version: string
  kind: string
  fav: boolean
}

export interface HomeSort {
  /** date | name | symbol | price | change | item:<id> */
  key: string
  dir: 'asc' | 'desc'
}

export interface HomeView {
  mode: HomeMode
  sort: HomeSort
  filters: HomeFilters
}

export const DEFAULT_SORT: HomeSort = { key: 'date', dir: 'desc' }
export const NO_FILTERS: HomeFilters = { types: [], date: null, version: '', kind: '', fav: false }
export const DEFAULT_VIEW: HomeView = { mode: 'cards', sort: DEFAULT_SORT, filters: NO_FILTERS }

const MAX_TYPES = 50
const SORT_KEY = /^(date|name|symbol|price|change|item:[a-z0-9_-]{1,32})$/
const DAY = /^\d{4}-\d{2}-\d{2}$/
const isMode = (v: unknown): v is HomeMode => HOME_MODES.includes(v as HomeMode)
const str = (v: unknown) => (typeof v === 'string' ? v : '')

function readDate(v: unknown): HomeDate {
  if (!v || typeof v !== 'object') return null
  const d = v as Record<string, unknown>
  if (typeof d.days === 'number') return (DATE_PRESETS as readonly number[]).includes(d.days) ? { days: d.days } : null
  const from = DAY.test(str(d.from)) ? str(d.from) : ''
  const to = DAY.test(str(d.to)) ? str(d.to) : ''
  return from || to ? { from, to } : null
}

function readSort(v: unknown): HomeSort {
  if (!v || typeof v !== 'object') return DEFAULT_SORT
  const s = v as Record<string, unknown>
  const key = str(s.key)
  if (!SORT_KEY.test(key) || (s.dir !== 'asc' && s.dir !== 'desc')) return DEFAULT_SORT
  return { key, dir: s.dir }
}

/** A stored view, or null when the value is not one. Members this build does not know are dropped. */
export function parseHomeView(raw: string | null): HomeView | null {
  if (!raw) return null
  let v: unknown
  try {
    v = JSON.parse(raw)
  } catch {
    return null
  }
  if (!v || typeof v !== 'object' || !isMode((v as Record<string, unknown>).mode)) return null
  const o = v as Record<string, unknown>
  const f = (o.filters && typeof o.filters === 'object' ? o.filters : {}) as Record<string, unknown>
  return {
    mode: o.mode as HomeMode,
    sort: readSort(o.sort),
    filters: {
      types: Array.isArray(f.types) ? f.types.filter((t): t is string => typeof t === 'string' && t !== '').slice(0, MAX_TYPES) : [],
      date: readDate(f.date),
      version: str(f.version),
      kind: str(f.kind),
      fav: f.fav === true,
    },
  }
}

/** The URL parameters that describe a view, besides the keyword, page and size. */
export const VIEW_PARAMS = ['mode', 'rtype', 'days', 'date_from', 'date_to', 'version', 'kind', 'fav', 'sort', 'dir'] as const

/** The parameter of the removed favourites tab, still read so its released links keep working. */
export const LEGACY_FAV_PARAM = 'view'

/** The view the address bar names, or null when it names none. */
export function homeViewFromSearch(sp: URLSearchParams): HomeView | null {
  // `view=favorites` is the released address of the old favourites tab: the feed with "only favourites".
  const legacyFav = sp.get(LEGACY_FAV_PARAM) === 'favorites'
  if (!legacyFav && !VIEW_PARAMS.some((k) => sp.has(k))) return null
  let sort: HomeSort = DEFAULT_SORT
  const rawSort = sp.get('sort') ?? ''
  if (rawSort === 'date_asc') sort = { key: 'date', dir: 'asc' }
  else if (rawSort && rawSort !== 'date_desc') sort = readSort({ key: rawSort, dir: sp.get('dir') === 'asc' ? 'asc' : 'desc' })
  const days = Number(sp.get('days'))
  const date: HomeDate = (DATE_PRESETS as readonly number[]).includes(days)
    ? { days }
    : readDate({ from: sp.get('date_from') ?? '', to: sp.get('date_to') ?? '' })
  const mode = sp.get('mode')
  return {
    mode: isMode(mode) ? mode : 'cards',
    sort,
    filters: {
      types: sp.getAll('rtype').filter(Boolean).slice(0, MAX_TYPES),
      date,
      version: sp.get('version') ?? '',
      kind: sp.get('kind') ?? '',
      fav: legacyFav || sp.get('fav') === '1',
    },
  }
}

function filterParams(f: HomeFilters, sp: URLSearchParams) {
  for (const t of f.types) sp.append('rtype', t)
  if (f.date && 'days' in f.date) sp.set('days', String(f.date.days))
  else if (f.date) {
    if (f.date.from) sp.set('date_from', f.date.from)
    if (f.date.to) sp.set('date_to', f.date.to)
  }
  if (f.version) sp.set('version', f.version)
  if (f.kind) sp.set('kind', f.kind)
  if (f.fav) sp.set('fav', '1')
}

/** The address-bar form of a view. The default view writes nothing. */
export function homeViewToSearch(v: HomeView): URLSearchParams {
  const sp = new URLSearchParams()
  if (v.mode !== 'cards') sp.set('mode', v.mode)
  filterParams(v.filters, sp)
  if (v.sort.key !== DEFAULT_SORT.key || v.sort.dir !== DEFAULT_SORT.dir) {
    sp.set('sort', v.sort.key)
    sp.set('dir', v.sort.dir)
  }
  return sp
}

/** Whether a sort key needs the live price: the price item's columns, or an item reading `live`. */
export function sortKeyIsLive(key: string, cards: PreparedCards): boolean {
  if (key === 'price' || key === 'change') return true
  if (!key.startsWith('item:')) return false
  const id = key.slice(5)
  return cards.items.some((p) => p.item.id === id && p.formula.refs.includes(LIVE))
}

export const sortIsLive = (v: HomeView, cards: PreparedCards) => sortKeyIsLive(v.sort.key, cards)

/**
 * What GET /api/home is asked for a view. The server knows which columns are live: for a live sort it
 * answers the live range, which the page sorts itself (ADR 0055 section 3).
 */
export function homeViewQuery(v: HomeView): URLSearchParams {
  const sp = new URLSearchParams()
  filterParams(v.filters, sp)
  if (v.sort.key !== DEFAULT_SORT.key || v.sort.dir !== DEFAULT_SORT.dir) {
    sp.set('sort', v.sort.key)
    sp.set('dir', v.sort.dir)
  }
  return sp
}

export function activeFilterCount(v: HomeView): number {
  const f = v.filters
  return (f.types.length ? 1 : 0) + (f.date ? 1 : 0) + (f.version ? 1 : 0) + (f.kind ? 1 : 0) + (f.fav ? 1 : 0)
}

// ---- the remembered view ----

const STORAGE_KEY = 'rp.home.view'
const listeners = new Set<() => void>()
let current: HomeView | null = readLocal()

function readLocal(): HomeView | null {
  try {
    return parseHomeView(localStorage.getItem(STORAGE_KEY))
  } catch {
    return null
  }
}

function publish(v: HomeView | null) {
  current = v
  listeners.forEach((l) => l())
}

function apply(raw: string) {
  const v = parseHomeView(raw)
  if (!v) return
  try {
    localStorage.setItem(STORAGE_KEY, raw)
  } catch {
    // The browser copy is optional; the account keeps the view.
  }
  publish(v)
}

function forget() {
  try {
    localStorage.removeItem(STORAGE_KEY)
  } catch {
    // Nothing to forget.
  }
  publish(null)
}

registerPreferenceApplier('home.view', apply, forget)

// The account's own limits for `home.view` (internal/app/home_views.go): a view past them is kept in
// this browser only, since sending it would be refused along with every preference in the same write.
const ACCOUNT_MAX_LEN = 2048
const ACCOUNT_MAX_TEXT = 64
const utf8 = (s: string) => new TextEncoder().encode(s).length
export function fitsAccount(v: HomeView, raw = JSON.stringify(v)): boolean {
  const f = v.filters
  return utf8(raw) <= ACCOUNT_MAX_LEN && [...f.types, f.version, f.kind].every((s) => utf8(s) <= ACCOUNT_MAX_TEXT)
}

/** Remembers a view, in this browser and in the account. */
export function rememberHomeView(v: HomeView) {
  const raw = JSON.stringify(v)
  try {
    localStorage.setItem(STORAGE_KEY, raw)
  } catch {
    // As above.
  }
  publish(v)
  if (fitsAccount(v, raw)) savePreference('home.view', raw)
}

const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}

/** The view the reader last used, or null when they have none. */
export function useRememberedHomeView(): HomeView | null {
  return useSyncExternalStore(subscribe, () => current)
}

/** For tests: forget the remembered view. */
export const resetRememberedHomeView = forget
