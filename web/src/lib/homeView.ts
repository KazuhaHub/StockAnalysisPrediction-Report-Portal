import { LIVE } from './cardFormula'
import type { PreparedCards } from './cardFields'
import { MAX_CONDS, condFromParam, condToParam, readCond, type HomeCond } from './homeConds'

// The home page's view (ADR 0055): how the cards are shown, which basic filters narrow them and
// what they are sorted by.
//
// The address bar is the source of truth while the page is open, so a view can be shared, reloaded
// and stepped back through. Saved views (the reader's own and the site's) live in homeViews.ts.

export type HomeMode = 'cards' | 'table' | 'list'
export const HOME_MODES: HomeMode[] = ['cards', 'table', 'list']
export const DATE_PRESETS = [7, 30, 90] as const
/** A picker with more options than this is searchable (frontend guidelines: pickers at their largest count). */
export const SEARCH_PAST = 8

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
  /** Field conditions, ANDed (step 2). */
  conds: HomeCond[]
  /** The card items shown, in order, by id; null shows the site's layout (step 2). */
  items: string[] | null
}

export const DEFAULT_SORT: HomeSort = { key: 'date', dir: 'desc' }
export const NO_FILTERS: HomeFilters = { types: [], date: null, version: '', kind: '', fav: false }
export const DEFAULT_VIEW: HomeView = { mode: 'cards', sort: DEFAULT_SORT, filters: NO_FILTERS, conds: [], items: null }

const MAX_TYPES = 50
const MAX_ITEMS = 50
const ITEM_ID = /^[a-z0-9_-]{1,32}$/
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

function readItems(v: unknown): string[] | null {
  if (!Array.isArray(v)) return null
  const out: string[] = []
  for (const id of v) if (typeof id === 'string' && ITEM_ID.test(id) && !out.includes(id)) out.push(id)
  return out.slice(0, MAX_ITEMS)
}

function readConds(v: unknown): HomeCond[] {
  if (!Array.isArray(v)) return []
  return v.map(readCond).filter((c): c is HomeCond => c !== null).slice(0, MAX_CONDS)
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
    conds: readConds(o.conds),
    items: readItems(o.items),
  }
}

/** The URL parameters that describe a view, besides the keyword, page and size. */
export const VIEW_PARAMS = ['mode', 'rtype', 'days', 'date_from', 'date_to', 'version', 'kind', 'fav', 'cond', 'items', 'sort', 'dir'] as const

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
    conds: sp.getAll('cond').map(condFromParam).filter((c): c is HomeCond => c !== null).slice(0, MAX_CONDS),
    items: sp.has('items') ? readItems((sp.get('items') ?? '').split(',').filter(Boolean)) : null,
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

function condParams(v: HomeView, sp: URLSearchParams) {
  for (const c of v.conds) sp.append('cond', condToParam(c))
}

/** The address-bar form of a view. The default view writes nothing. */
export function homeViewToSearch(v: HomeView): URLSearchParams {
  const sp = new URLSearchParams()
  if (v.mode !== 'cards') sp.set('mode', v.mode)
  filterParams(v.filters, sp)
  condParams(v, sp)
  if (v.items) sp.set('items', v.items.join(','))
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
  condParams(v, sp)
  if (v.sort.key !== DEFAULT_SORT.key || v.sort.dir !== DEFAULT_SORT.dir) {
    sp.set('sort', v.sort.key)
    sp.set('dir', v.sort.dir)
  }
  return sp
}

export function activeFilterCount(v: HomeView): number {
  const f = v.filters
  return (f.types.length ? 1 : 0) + (f.date ? 1 : 0) + (f.version ? 1 : 0) + (f.kind ? 1 : 0) + (f.fav ? 1 : 0) + v.conds.length
}

/** A view's identity, for telling whether the one on screen still matches the one saved. */
export const viewKey = (v: HomeView) => JSON.stringify(normalizeView(v))

/** A view in its canonical form: members in a fixed order, the way parseHomeView reads them back. */
export function normalizeView(v: HomeView): HomeView {
  return parseHomeView(JSON.stringify(v)) ?? DEFAULT_VIEW
}
