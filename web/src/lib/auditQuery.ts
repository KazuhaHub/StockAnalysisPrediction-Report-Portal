import dayjs from 'dayjs'
import utc from 'dayjs/plugin/utc'
import timezone from 'dayjs/plugin/timezone'

import type { AuditFilterInput } from './exportFilter'
import type { FilterCondition, FilterOp } from './filterConditions'

dayjs.extend(utc)
dayjs.extend(timezone)

// The audit log's query, apart from the page: the conditions an admin added, the time range, and
// how both become the API's parameters and the Export hand-off.

// `target` is the object's id; `target_type` is what kind of object it is, which an id alone does not
// say: the same number can name a group, a token or a share link.
export type AuditField = 'action' | 'actor' | 'ip' | 'target' | 'target_type'
export type AuditOp = FilterOp
export type AuditCondition = FilterCondition<AuditField>

export const AUDIT_FIELDS: AuditField[] = ['action', 'actor', 'ip', 'target', 'target_type']

export type AuditPreset = '1h' | '24h' | '7d' | '30d' | '90d' | 'all'
export const AUDIT_PRESETS: AuditPreset[] = ['1h', '24h', '7d', '30d', '90d', 'all']

/** A preset is read back from now each time the log is asked; an absolute range is two instants. */
export type AuditRange = { preset: AuditPreset } | { from: string; to: string }

const PRESET_SPAN: Record<Exclude<AuditPreset, 'all'>, [number, dayjs.ManipulateType]> = {
  '1h': [1, 'hour'],
  '24h': [24, 'hour'],
  '7d': [7, 'day'],
  '30d': [30, 'day'],
  '90d': [90, 'day'],
}

export function rangeBounds(range: AuditRange, now: Date = new Date()): { from?: string; to?: string } {
  if ('from' in range) return { from: range.from, to: range.to }
  if (range.preset === 'all') return {}
  const [n, unit] = PRESET_SPAN[range.preset]
  return { from: dayjs(now).subtract(n, unit).toISOString() }
}

const WALL = 'YYYY-MM-DD HH:mm:ss'

/** A wall-clock time in the panel zone ('' means the reader's own) as a UTC instant. */
export function wallToInstant(wall: string, tz: string): string {
  // ISO-shaped so neither form needs the custom-format parser plugin.
  const iso = wall.replace(' ', 'T')
  return (tz ? dayjs.tz(iso, tz) : dayjs(iso)).toISOString()
}

/** A UTC instant as a wall-clock time in the panel zone ('' means the reader's own). */
export function instantToWall(instant: string, tz: string): string {
  return (tz ? dayjs(instant).tz(tz) : dayjs(instant)).format(WALL)
}

const PARAM: Record<AuditField, string> = { action: 'action', actor: 'actor', ip: 'ip', target: 'target_id', target_type: 'target_type' }

export function auditQueryParams(conditions: AuditCondition[], range: AuditRange, now: Date = new Date()): URLSearchParams {
  const qs = new URLSearchParams()
  for (const c of conditions) {
    const value = c.value.trim()
    if (value) qs.set(c.op === 'is' || c.field === 'target_type' ? PARAM[c.field] : `not_${PARAM[c.field]}`, value)
  }
  const { from, to } = rangeBounds(range, now)
  if (from) qs.set('from', from)
  if (to) qs.set('to', to)
  return qs
}

// ---------------------------------------------------------------------------------------------
// The source switch: who wrote the rows.

/** People (everyone but the system actor, the default), the system's own rows, or both. */
export type AuditSource = 'people' | 'system' | 'all'
export const AUDIT_SOURCES: AuditSource[] = ['people', 'system', 'all']

// What a link can carry to point at specific rows: the parameters the page seeds a filter from.
// An account scope (the account page's hand-over) counts too: its trail matches the page that sent it.
const LINK_FILTERS = ['action', 'actor', 'ip', 'category', 'target_type', 'target_id', 'account', 'q', 'not_action', 'not_actor', 'not_ip', 'not_target_id']

/** Whether the address names specific rows (an event, a category, an object). */
export function auditLinkCarriesFilter(params: URLSearchParams): boolean {
  return LINK_FILTERS.some((k) => params.has(k))
}

/**
 * The source the address asks for. The rule, in one sentence: the log opens on People, except that a
 * link which points at specific rows (an event, a category, an object) opens on All, because those rows may be ones the system wrote (an
 * app installation's history, a background egress summary) and a link must show what it points at.
 * An explicit, valid `?source=` always wins over both.
 */
export function auditSourceOf(params: URLSearchParams): AuditSource {
  const given = params.get('source')
  if (given && (AUDIT_SOURCES as string[]).includes(given)) return given as AuditSource
  return auditLinkCarriesFilter(params) ? 'all' : 'people'
}

export function auditExportInput(
  conditions: AuditCondition[],
  range: AuditRange,
  now: Date = new Date(),
  source: AuditSource = 'all',
): AuditFilterInput {
  const out: AuditFilterInput = { ...rangeBounds(range, now) }
  // Export has no source of its own; the filter turns this into an actor condition, which is how the
  // page's own switch is defined, so Export keeps exactly the rows the page shows.
  if (source !== 'all') out.source = source
  // Export reads an open "after" as strictly later than from, where the page reads from-on; closing
  // a preset at now makes it an inclusive between, so Export keeps exactly the rows on the page.
  if (out.from && !out.to) out.to = now.toISOString()
  const key = { action: 'action', actor: 'actor', ip: 'ip', target: 'target', target_type: 'targetType' } as const
  const notKey = { action: 'notAction', actor: 'notActor', ip: 'notIp', target: 'notTarget' } as const
  for (const c of conditions) {
    const value = c.value.trim()
    if (!value) continue
    // The audit API has no negated object type, so the panel never offers one.
    if (c.op === 'is' || c.field === 'target_type') out[key[c.field]] = value
    else out[notKey[c.field]] = value
  }
  return out
}

/**
 * The conditions an address seeds: the same parameter names the API takes (`action`, `actor`, `ip`, `target_id`,
 * `target_type`, and `not_` for the negatable ones), so the account page can hand its filters over as they are.
 */
export function auditConditionsFromParams(params: URLSearchParams): AuditCondition[] {
  const seeded: AuditCondition[] = []
  for (const field of AUDIT_FIELDS) {
    const is = params.get(PARAM[field])
    if (is) seeded.push({ field, op: 'is', value: is })
    const not = field === 'target_type' ? null : params.get(`not_${PARAM[field]}`)
    if (not) seeded.push({ field, op: 'is_not', value: not })
  }
  return seeded
}

/** The audit log's address for a scope and a set of filters: what "Open in audit log" links to. */
export function auditLogLink(account: string, f: { category?: string; conditions: AuditCondition[]; range: AuditRange; q: string; source: AuditSource }): string {
  const qs = auditQueryParams(f.conditions, { preset: 'all' })
  qs.set('account', account)
  qs.set('source', f.source)
  if (f.category) qs.set('category', f.category)
  if (f.q.trim()) qs.set('q', f.q.trim())
  if ('from' in f.range) {
    qs.set('from', f.range.from)
    qs.set('to', f.range.to)
  } else {
    qs.set('range', f.range.preset)
  }
  return `/manage/audit?${qs}`
}
