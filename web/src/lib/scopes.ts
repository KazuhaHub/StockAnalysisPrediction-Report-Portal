import type { McpSurface } from '../api/mcp'
import type { Translate } from './translate'

// The permission vocabulary of ADR 0054, as the browser sees it: GET /api/scopes describes the registry, a
// grant is a list of `resource:level` strings, and write includes read. The resource and level names are a
// closed vocabulary defined in Go (internal/app/scopes.go), so they get translated labels
// (`scopes.resource.*`, `scopes.level.*`); the registry itself is never copied here.

export type ScopeLevel = 'none' | 'read' | 'write'
/** The highest level a kind of credential may hold on a resource; '' means none. */
export type ScopeMax = '' | 'read' | 'write'

export interface ScopeResource {
  name: string
  levels: Array<'read' | 'write'>
  machine: ScopeMax
  account: ScopeMax
  app: ScopeMax
  needs_run: boolean
  needs_recurring: boolean
}

export interface ScopesInfo {
  levels: Array<'read' | 'write'>
  resources: ScopeResource[]
  machine_presets: Array<{ key: 'ingest' | 'read_only' | 'everything'; scopes: string[] }>
  account: {
    level: 'off' | 'read' | 'account'
    enabled: boolean
    grantable: string[]
    /** What a credential that names no grant holds at each token level: the backend's own default, never a copy of it here. */
    defaults?: { read: string[]; account: string[] }
    /** The same for the REST API, which has its own switch and unit level; the fields above describe MCP. */
    api?: SurfaceScopes
  }
}

/** One surface as the account sees it: its unit's level and what a token for it may hold. */
export interface SurfaceScopes {
  level: 'off' | 'read' | 'account'
  enabled: boolean
  grantable: string[]
  defaults?: { read: string[]; account: string[] }
}

/** One resource's chosen level; a resource that is absent holds none. */
export type ScopeGridValue = Record<string, ScopeLevel>

/** Why a cell cannot be chosen: the kind of credential, the account, or the level picked beside the grid. */
export type ScopeReason = 'machine' | 'account' | 'level'
export interface CellLimit { max: ScopeLevel; reason?: ScopeReason }
export type ScopeLimits = Record<string, CellLimit>

export const SCOPE_LEVELS: ScopeLevel[] = ['none', 'read', 'write']
const RANK: Record<ScopeLevel, number> = { none: 0, read: 1, write: 2 }
export const scopeRank = (level: string): number => RANK[level as ScopeLevel] ?? 0
const maxLevel = (a: ScopeLevel, b: ScopeLevel): ScopeLevel => (scopeRank(a) >= scopeRank(b) ? a : b)
const minLevel = (a: ScopeLevel, b: ScopeLevel): ScopeLevel => (scopeRank(a) <= scopeRank(b) ? a : b)
const asLevel = (v: string): ScopeLevel => (v === 'read' || v === 'write' ? v : 'none')

/** The order the registry lists resources in; a list is written in it so two equal grants read the same. */
export const RESOURCE_ORDER = ['reports', 'tracking', 'predictions', 'runs', 'schedules', 'notifications', 'extensions']
const orderOf = (name: string): number => { const i = RESOURCE_ORDER.indexOf(name); return i < 0 ? RESOURCE_ORDER.length : i }

const split = (scope: string): [string, ScopeLevel] => {
  const i = scope.lastIndexOf(':')
  return i < 0 ? [scope, 'none'] : [scope.slice(0, i), asLevel(scope.slice(i + 1))]
}

/** A stored or requested list as the highest level per resource. */
export function gridFromScopes(scopes: readonly string[] | null | undefined): ScopeGridValue {
  const out: ScopeGridValue = {}
  for (const s of scopes ?? []) {
    const [name, level] = split(s)
    if (level === 'none') continue
    out[name] = maxLevel(out[name] ?? 'none', level)
  }
  return out
}

/** A grid's non-empty resources as [name, level] pairs, in registry order: how a grant is listed on screen. */
export function gridEntries(grid: ScopeGridValue): Array<[string, ScopeLevel]> {
  return scopesFromGrid(grid).map((s) => split(s))
}

/** The canonical list of a grid: the highest level per resource, nothing for none, in registry order. */
export function scopesFromGrid(grid: ScopeGridValue): string[] {
  return Object.keys(grid)
    .filter((n) => grid[n] !== 'none' && grid[n] !== undefined)
    .sort((a, b) => orderOf(a) - orderOf(b) || a.localeCompare(b))
    .map((n) => `${n}:${grid[n]}`)
}

/** Every scope a list implies: write includes read. */
export function expandScopes(scopes: readonly string[]): string[] {
  const grid = gridFromScopes(scopes)
  const out: string[] = []
  for (const n of Object.keys(grid).sort((a, b) => orderOf(a) - orderOf(b) || a.localeCompare(b))) {
    out.push(`${n}:read`)
    if (grid[n] === 'write') out.push(`${n}:write`)
  }
  return out
}

/** Whether two lists grant the same thing. */
export const sameScopes = (a: readonly string[], b: readonly string[]): boolean => {
  const x = expandScopes(a), y = expandScopes(b)
  return x.length === y.length && x.every((s, i) => s === y[i])
}

/** What the older single machine scopes meant (ADR 0054, "Existing credentials keep working"). */
export function legacyScopes(scope: string): string[] {
  switch (scope) {
    case 'query': return ['reports:read', 'tracking:read', 'predictions:read']
    case 'ingest': return ['reports:write', 'tracking:write']
    case 'all': return ['reports:write', 'tracking:write', 'predictions:read']
    default: return []
  }
}

const top = (r: ScopeResource): ScopeLevel => (r.levels.includes('write') ? 'write' : r.levels.includes('read') ? 'read' : 'none')

/** What a machine token may hold: the registry's machine column. */
export function machineLimits(resources: readonly ScopeResource[]): ScopeLimits {
  const out: ScopeLimits = {}
  for (const r of resources) {
    const max = minLevel(asLevel(r.machine), top(r))
    out[r.name] = scopeRank(max) < scopeRank(top(r)) ? { max, reason: 'machine' } : { max }
  }
  return out
}

/** What an account may grant right now (its `grantable` list), narrowed to read when the token's level is read. */
export function accountLimits(resources: readonly ScopeResource[], grantable: readonly string[], level?: 'read' | 'account'): ScopeLimits {
  const held = gridFromScopes(grantable)
  const out: ScopeLimits = {}
  for (const r of resources) {
    const raw = minLevel(held[r.name] ?? 'none', top(r))
    let limit: CellLimit = scopeRank(raw) < scopeRank(top(r)) ? { max: raw, reason: 'account' } : { max: raw }
    if (level === 'read' && scopeRank(raw) > 1) limit = { max: 'read', reason: 'level' }
    out[r.name] = limit
  }
  return out
}

/** A grid with every resource brought down to what its limit allows. */
export function clampGrid(grid: ScopeGridValue, limits: ScopeLimits): ScopeGridValue {
  const out: ScopeGridValue = {}
  for (const n of Object.keys(grid)) {
    const lvl = minLevel(grid[n], limits[n]?.max ?? 'none')
    if (lvl !== 'none') out[n] = lvl
  }
  return out
}

/** The words for one resource at one level, for a tag: "Reports · Write". */
export const scopeTagText = (t: Translate, resource: string, level: ScopeLevel): string =>
  `${t(`scopes.resource.${resource}`)}·${t(`scopes.levelShort.${level}`)}`

/** The words for the resources of a refusal's `scopes` list (scope_not_allowed). */
export function scopeNames(t: Translate, scopes: unknown): string {
  if (!Array.isArray(scopes)) return ''
  return scopes.map((s) => {
    const [name, level] = split(String(s))
    return level === 'none' ? String(s) : scopeTagText(t, name, level)
  }).join(', ')
}

/**
 * The words for any scope an API route names: "Reports · Read" for resource:level, the older single names
 * (ingest, query, all), and `public`. A name nothing knows is shown as written.
 */
export function scopeWords(t: Translate, scope: string): string {
  if (!scope) return ''
  const [name, level] = split(scope)
  if (level !== 'none' && RESOURCE_ORDER.includes(name)) return `${t(`scopes.resource.${name}`)} · ${t(`scopes.level.${level}`)}`
  const key = `scope.${scope}`
  const text = t(key)
  return text === key ? scope : text
}

/** One scope as a sentence, for a consent list: "Search and read reports". The key has no colon, which i18next reads as a namespace. */
export function scopeSentence(t: Translate, scope: string): string {
  const [name, level] = split(scope)
  return t(`scopes.word.${name}.${level}`)
}

/**
 * What a new personal token or an approval holds at a level until the grid is changed: the backend's own
 * default (GET /api/scopes). A server that sends none leaves the grid empty rather than guessing one.
 */
export const defaultScopesFor = (info: ScopesInfo, level: 'read' | 'account', surfaces: readonly McpSurface[] = ['mcp']): string[] =>
  accountFor(info, surfaces).defaults[level]

/** One surface's side of GET /api/scopes. A server that sends no API side leaves the API nothing to grant. */
const surfaceOf = (info: ScopesInfo, surface: McpSurface): SurfaceScopes =>
  surface === 'api' ? (info.account.api ?? { level: 'off', enabled: false, grantable: [] }) : info.account

const both = (a: string[], b: string[]): string[] => a.filter((x) => b.includes(x))

/**
 * What a token made for these surfaces may hold: only what every one of them allows, since the token is
 * used on each. A token for no surface holds nothing.
 */
export function accountFor(info: ScopesInfo, surfaces: readonly McpSurface[]): { grantable: string[]; defaults: { read: string[]; account: string[] } } {
  const each = surfaces.map((s) => surfaceOf(info, s))
  if (each.length === 0) return { grantable: [], defaults: { read: [], account: [] } }
  return each.slice(1).reduce(
    (acc, cur) => ({
      grantable: both(acc.grantable, cur.grantable),
      defaults: { read: both(acc.defaults.read, cur.defaults?.read ?? []), account: both(acc.defaults.account, cur.defaults?.account ?? []) },
    }),
    { grantable: each[0].grantable, defaults: { read: each[0].defaults?.read ?? [], account: each[0].defaults?.account ?? [] } },
  )
}
