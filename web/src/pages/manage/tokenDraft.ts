import type { TokenRow } from '../../api/types'
import {
  RESOURCE_ORDER, gridFromScopes, legacyScopes, machineLimits, sameScopes, scopeRank, scopesFromGrid,
  type ScopeLevel, type ScopesInfo,
} from '../../lib/scopes'
import type { Translate } from '../../lib/translate'

// The state of the token pages (create and edit): what the form holds, how it becomes a request, and the words
// of the review step. Pure, so the rules of ADR 0054 that the pages keep (a grant is sent only when it changed,
// an expiry only when it changed, a legacy write-only token stays legacy until the box is ticked) are tested
// without rendering a page.

export type TokenKind = 'grant' | 'notify'
export type RowLevel = 'read' | 'write'
export type TemplateKey = 'ingest' | 'read_only' | 'everything' | 'notify' | 'custom'

/** One line of the permission list. A resource of '' is a row not yet filled in. */
export interface PermRow { id: string; resource: string; level: RowLevel }

export interface TokenDraft {
  kind: TokenKind
  name: string
  rows: PermRow[]
  /** The service namespace of a notification publisher token. */
  publisher: string
  /** A civil date, YYYY-MM-DD; '' is never. */
  expires: string
  /** Ticked to lift a legacy write-only token's limit by saving the rows as its grant. */
  regrant: boolean
}

/** A choice in a select, with the reason it is off when it is. */
export interface Choice<V extends string> { value: V; disabled: boolean; why?: string }

let seq = 0
const rowId = () => `row-${++seq}`

/** What a token holds, as the list and the editor show it: the stored grant, or what its old single scope means. A publisher holds no grant. */
export const grantOf = (r: TokenRow): string[] => (r.scopes && r.scopes.length > 0 ? r.scopes : legacyScopes(r.scope))
export const isPublisher = (r: TokenRow): boolean => r.scope.startsWith('notify:')

export const blankDraft = (): TokenDraft => ({ kind: 'grant', name: '', rows: [], publisher: '', expires: '', regrant: false })

const rowsFromScopes = (scopes: readonly string[]): PermRow[] => {
  const grid = gridFromScopes(scopes)
  return scopesFromGrid(grid).map((s) => {
    const i = s.lastIndexOf(':')
    return { id: rowId(), resource: s.slice(0, i), level: s.slice(i + 1) as RowLevel }
  })
}

/** A template's starting point. The grants come from the backend's presets, never from a copy here. */
export function templateDraft(info: ScopesInfo, key: TemplateKey): TokenDraft {
  if (key === 'custom') return blankDraft()
  if (key === 'notify') return { ...blankDraft(), kind: 'notify' }
  const preset = info.machine_presets.find((p) => p.key === key)
  return { ...blankDraft(), rows: rowsFromScopes(preset?.scopes ?? []) }
}

export function draftFromToken(r: TokenRow): TokenDraft {
  const publisher = isPublisher(r)
  return {
    kind: publisher ? 'notify' : 'grant',
    name: r.name,
    rows: publisher ? [] : rowsFromScopes(grantOf(r)),
    publisher: publisher ? r.scope.slice('notify:'.length) : '',
    expires: r.expires ? r.expires.slice(0, 10) : '',
    regrant: false,
  }
}

export const addRow = (d: TokenDraft): TokenDraft => ({ ...d, rows: [...d.rows, { id: rowId(), resource: '', level: 'read' }] })
export const removeRow = (d: TokenDraft, id: string): TokenDraft => ({ ...d, rows: d.rows.filter((r) => r.id !== id) })

const topLevel = (info: ScopesInfo, resource: string): ScopeLevel => {
  const r = info.resources.find((x) => x.name === resource)
  if (!r) return 'none'
  const own: ScopeLevel = r.levels.includes('write') ? 'write' : r.levels.includes('read') ? 'read' : 'none'
  const max = machineLimits(info.resources)[resource]?.max ?? 'none'
  return scopeRank(max) < scopeRank(own) ? max : own
}

/** Chooses a row's resource; its level stays unless the resource cannot hold it. */
export function setRowResource(info: ScopesInfo, d: TokenDraft, id: string, resource: string): TokenDraft {
  const top = topLevel(info, resource)
  return {
    ...d,
    rows: d.rows.map((r) => {
      if (r.id !== id) return r
      const level: RowLevel = r.level === 'write' && scopeRank(top) < 2 ? 'read' : r.level
      return { ...r, resource, level }
    }),
  }
}

export const setRowLevel = (d: TokenDraft, id: string, level: RowLevel): TokenDraft => ({ ...d, rows: d.rows.map((r) => (r.id === id ? { ...r, level } : r)) })

/** The resources of the registry, in its order. A resource already on another row, or one this kind of token cannot hold, is off, and says why. */
export function resourceChoices(info: ScopesInfo, rows: readonly PermRow[], current: string): Array<Choice<string>> {
  const limits = machineLimits(info.resources)
  return info.resources.map((r) => {
    const used = rows.some((x) => x.id !== current && x.resource === r.name)
    if (used) return { value: r.name, disabled: true, why: 'tokens.why.used' }
    if (scopeRank(limits[r.name]?.max ?? 'none') === 0) return { value: r.name, disabled: true, why: 'tokens.why.machine' }
    return { value: r.name, disabled: false }
  })
}

/** The levels of one resource for a machine token. */
export function levelChoices(info: ScopesInfo, resource: string): Array<Choice<RowLevel>> {
  const r = info.resources.find((x) => x.name === resource)
  if (!r) return []
  const max = machineLimits(info.resources)[resource]?.max ?? 'none'
  return (['read', 'write'] as const).map((value) => {
    if (!r.levels.includes(value) && !(value === 'read' && r.levels.includes('write'))) return { value, disabled: true, why: 'tokens.why.noWrite' }
    if (scopeRank(value) > scopeRank(max)) return { value, disabled: true, why: scopeRank(max) === 0 ? 'tokens.why.machine' : 'tokens.why.machineRead' }
    return { value, disabled: false }
  })
}

/** The grant the rows make: the canonical list, a blank row left out. */
export const tokenGrid = (d: TokenDraft): string[] =>
  scopesFromGrid(gridFromScopes(d.rows.filter((r) => r.resource).map((r) => `${r.resource}:${r.level}`)))

export const createBody = (d: TokenDraft): Record<string, unknown> => (d.kind === 'notify'
  ? { name: d.name, scope: `notify:${d.publisher}`, expires: d.expires }
  : { name: d.name, scopes: tokenGrid(d), expires: d.expires })

/** An edit sends only what changed, so a rename can never rewrite the grant or truncate an expiry set through the API. */
export function editBody(d: TokenDraft, original: TokenRow): Record<string, unknown> {
  const body: Record<string, unknown> = { name: d.name }
  if (d.expires !== original.expires.slice(0, 10)) body.expires = d.expires
  if (!isPublisher(original)) {
    const next = tokenGrid(d)
    if ((original.legacy_write_only && d.regrant) || !sameScopes(next, grantOf(original))) body.scopes = next
  }
  return body
}

/** The review step's words: one line per permission, ordered as the registry is. */
export function summaryLines(t: Translate, d: TokenDraft): { name: string; permissions: string[]; service: string; expires: string } {
  const order = (n: string) => { const i = RESOURCE_ORDER.indexOf(n); return i < 0 ? RESOURCE_ORDER.length : i }
  const permissions = tokenGrid(d)
    .map((s) => { const i = s.lastIndexOf(':'); return [s.slice(0, i), s.slice(i + 1)] as const })
    .sort((a, b) => order(a[0]) - order(b[0]))
    .map(([resource, level]) => t(level === 'write' ? 'tokens.summary.write' : 'tokens.summary.read', { resource: t(`scopes.resource.${resource}`) }))
  return { name: d.name, permissions, service: d.kind === 'notify' ? d.publisher : '', expires: d.expires || t('settings.tokenNeverExpires') }
}

/** A read-only route the new token can call, for the ready-made test command. */
export function testRequest(d: TokenDraft): string {
  if (d.kind === 'notify') return '/api/v1/notifications/publisher'
  const has = (name: string) => d.rows.some((r) => r.resource === name)
  if (has('reports')) return '/api/v1/now'
  if (has('tracking')) return '/api/v1/tracking'
  if (has('predictions')) return '/api/v1/predictions'
  return '/api/v1/now'
}

/** The curl line for a token: the secret is the one the page shows, so it is only ever built on the created page. */
export const curlCommand = (token: string, origin: string, path: string): string => `curl -H "Authorization: Bearer ${token}" ${origin}${path}`
