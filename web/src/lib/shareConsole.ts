import type { ShareListState } from '../api/shares'
import { formatDateRange, parseDateRange, type FilterCondition } from './filterConditions'

// The state of the share links console (ADR 0049) lives in the address, so a view can be sent, bookmarked,
// and reached from the audit log or the limits card. Every query parameter below is spelled as the list
// endpoint spells it. The scope rail owns `scope` and `ou`; this file leaves both alone.

export const SHARE_PAGE_SIZE = 20

/** The filter panel's attributes, in the order the panel offers them. */
export type ShareFilterField = 'sharer' | 'report' | 'passcode' | 'opened' | 'no_expiry' | 'created' | 'expires' | 'last_opened'

/** The query parameters that are filters (as opposed to search, state, sort and page). */
export const FILTER_PARAMS = [
  'sharer', 'report_id', 'passcode', 'opened', 'no_expiry',
  'created_from', 'created_to', 'expires_from', 'expires_to', 'opened_from', 'opened_to',
] as const
export type FilterParam = (typeof FILTER_PARAMS)[number]

/** Every query parameter the list owns. A page that holds a draft beside the list lets these change without asking to leave. */
export const SHARE_LIST_PARAMS: readonly string[] = ['q', 'state', 'sort', 'page', 'share', ...FILTER_PARAMS]

/** The filters whose value must be a positive whole number: the server answers anything else with a 400. */
const POSITIVE_INTEGER: FilterParam[] = ['report_id']
export const isPositiveInteger = (value: string) => /^[1-9]\d{0,14}$/.test(value)

export interface ShareConsoleQuery {
  q: string
  state: ShareListState
  sort: string
  page: number
  /** The link whose drawer is open, from `?share=`. */
  share: number | null
  filters: Partial<Record<FilterParam, string>>
}

const STATES: ShareListState[] = ['live', 'ended', 'all']
const SORTS = ['created', 'expires', 'opened', 'last_opened']

export function readConsole(params: URLSearchParams): ShareConsoleQuery {
  const state = params.get('state') as ShareListState
  const sort = params.get('sort') ?? ''
  const page = Number(params.get('page'))
  const share = Number(params.get('share'))
  const filters: ShareConsoleQuery['filters'] = {}
  for (const key of FILTER_PARAMS) {
    const value = params.get(key)
    if (!value) continue
    if (POSITIVE_INTEGER.includes(key) && !isPositiveInteger(value)) continue
    filters[key] = value
  }
  return {
    q: params.get('q') ?? '',
    // Live is the default, so a console that was never configured shows what is in force.
    state: STATES.includes(state) ? state : 'live',
    sort: SORTS.includes(sort.replace(/^-/, '')) ? sort : '',
    page: Number.isInteger(page) && page > 1 ? page : 1,
    share: Number.isInteger(share) && share > 0 ? share : null,
    filters,
  }
}

/**
 * The address after a change. Any change to what the list shows (search, state, filters, sort) goes back
 * to page one, since page three of the old answer may not exist in the new one; moving between pages and
 * opening or closing the drawer do not.
 */
export function patchConsole(current: URLSearchParams, patch: Partial<Omit<ShareConsoleQuery, 'filters'>> & { filters?: ShareConsoleQuery['filters'] }): URLSearchParams {
  const next = new URLSearchParams(current)
  const set = (key: string, value: string) => { if (value) next.set(key, value); else next.delete(key) }
  let resets = false
  if (patch.q !== undefined) { set('q', patch.q.trim()); resets = true }
  if (patch.state !== undefined) { set('state', patch.state === 'live' ? '' : patch.state); resets = true }
  if (patch.sort !== undefined) { set('sort', patch.sort); resets = true }
  if (patch.filters !== undefined) {
    for (const key of FILTER_PARAMS) set(key, patch.filters[key] ?? '')
    resets = true
  }
  if (patch.share !== undefined) set('share', patch.share ? String(patch.share) : '')
  if (patch.page !== undefined) set('page', patch.page > 1 ? String(patch.page) : '')
  else if (resets) next.delete('page')
  return next
}

/** The list endpoint's query string for the console's state; `ou` is the unit chosen in the scope rail. */
export function listQuery(query: ShareConsoleQuery, ou?: number): string {
  const p = new URLSearchParams()
  if (query.q) p.set('q', query.q)
  p.set('state', query.state)
  if (ou) p.set('ou', String(ou))
  for (const key of FILTER_PARAMS) {
    const value = query.filters[key]
    if (value) p.set(key, value)
  }
  if (query.sort) p.set('sort', query.sort)
  p.set('page', String(query.page))
  p.set('page_size', String(SHARE_PAGE_SIZE))
  return p.toString()
}

/** Whether anything narrows the list beyond its default (what "no matches" and "clear" speak about). */
export const isFiltered = (query: ShareConsoleQuery) =>
  query.q !== '' || query.state !== 'live' || Object.keys(query.filters).length > 0

const RANGES: Record<'created' | 'expires' | 'last_opened', [FilterParam, FilterParam]> = {
  created: ['created_from', 'created_to'],
  expires: ['expires_from', 'expires_to'],
  last_opened: ['opened_from', 'opened_to'],
}
const SINGLE: Record<'sharer' | 'report' | 'passcode' | 'opened' | 'no_expiry', FilterParam> = {
  sharer: 'sharer', report: 'report_id', passcode: 'passcode', opened: 'opened', no_expiry: 'no_expiry',
}

/** The filter panel's conditions for the address's filters. */
export function toConditions(filters: ShareConsoleQuery['filters']): FilterCondition<ShareFilterField>[] {
  const out: FilterCondition<ShareFilterField>[] = []
  for (const [field, key] of Object.entries(SINGLE) as [keyof typeof SINGLE, FilterParam][]) {
    if (filters[key]) out.push({ field, op: 'is', value: filters[key]! })
  }
  for (const [field, [from, to]] of Object.entries(RANGES) as [keyof typeof RANGES, [FilterParam, FilterParam]][]) {
    const value = formatDateRange(filters[from] ?? '', filters[to] ?? '')
    if (value) out.push({ field, op: 'is', value })
  }
  return out
}

/** The address's filters for the panel's conditions: a blank condition is dropped. */
export function fromConditions(conditions: FilterCondition<ShareFilterField>[]): ShareConsoleQuery['filters'] {
  const filters: ShareConsoleQuery['filters'] = {}
  for (const c of conditions) {
    const value = c.value.trim()
    if (!value) continue
    if (c.field in SINGLE) {
      filters[SINGLE[c.field as keyof typeof SINGLE]] = value
    } else {
      const [from, to] = RANGES[c.field as keyof typeof RANGES]
      const [a, b] = parseDateRange(value)
      if (a) filters[from] = a
      if (b) filters[to] = b
    }
  }
  return filters
}
