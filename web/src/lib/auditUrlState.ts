import { AUDIT_FIELDS, AUDIT_PRESETS, AUDIT_SOURCES, type AuditCondition, type AuditField, type AuditRange, type AuditSource } from './auditQuery'

// The audit filters of an embedded trail (the account page's Audit tab), kept in the address under a
// prefix so they never clash with the page's own parameters (`tab`). The full audit log keeps its
// state in the page; this is the same state, serialised.

export interface AuditUrlState {
  category: string | undefined
  conditions: AuditCondition[]
  range: AuditRange
  q: string
  source: AuditSource
  page: number
}

/** An account's trail opens on everything: one account's history is short, and a link to it points at specific rows. */
export const AUDIT_URL_DEFAULTS: AuditUrlState = {
  category: undefined,
  conditions: [],
  range: { preset: 'all' },
  q: '',
  source: 'all',
  page: 1,
}

const K = { cat: 'cat', c: 'c', range: 'range', from: 'from', to: 'to', q: 'q', src: 'src', page: 'page' } as const

export const auditUrlKeys = (prefix: string): string[] => Object.values(K).map((k) => prefix + k)

export function readAuditUrl(params: URLSearchParams, prefix: string): AuditUrlState {
  const get = (k: string) => params.get(prefix + k)
  const conditions: AuditCondition[] = []
  for (const raw of params.getAll(prefix + K.c)) {
    // field.op.value: a field and an op never contain a dot, the value may.
    const first = raw.indexOf('.')
    const second = first < 0 ? -1 : raw.indexOf('.', first + 1)
    if (second < 0) continue
    const field = raw.slice(0, first)
    const op = raw.slice(first + 1, second)
    const value = raw.slice(second + 1)
    if (!(AUDIT_FIELDS as string[]).includes(field) || (op !== 'is' && op !== 'is_not') || !value) continue
    conditions.push({ field: field as AuditField, op, value })
  }
  let range: AuditRange = AUDIT_URL_DEFAULTS.range
  const preset = get(K.range)
  const from = get(K.from)
  const to = get(K.to)
  if (from && to) range = { from, to }
  else if (preset && (AUDIT_PRESETS as string[]).includes(preset)) range = { preset: preset as (typeof AUDIT_PRESETS)[number] }
  const src = get(K.src)
  const page = Number(get(K.page))
  return {
    category: get(K.cat) || undefined,
    conditions,
    range,
    q: get(K.q) ?? '',
    source: src && (AUDIT_SOURCES as string[]).includes(src) ? (src as AuditSource) : AUDIT_URL_DEFAULTS.source,
    page: Number.isInteger(page) && page > 1 ? page : 1,
  }
}

/** The address with this trail's keys replaced by `state`; every other parameter is kept. Defaults are left out. */
export function writeAuditUrl(base: URLSearchParams, prefix: string, state: AuditUrlState): URLSearchParams {
  const out = new URLSearchParams(base)
  auditUrlKeys(prefix).forEach((k) => out.delete(k))
  if (state.category) out.set(prefix + K.cat, state.category)
  for (const c of state.conditions) if (c.value.trim()) out.append(prefix + K.c, `${c.field}.${c.op}.${c.value.trim()}`)
  if ('from' in state.range) {
    out.set(prefix + K.from, state.range.from)
    out.set(prefix + K.to, state.range.to)
  } else if (state.range.preset !== 'all') {
    out.set(prefix + K.range, state.range.preset)
  }
  if (state.q.trim()) out.set(prefix + K.q, state.q)
  if (state.source !== AUDIT_URL_DEFAULTS.source) out.set(prefix + K.src, state.source)
  if (state.page > 1) out.set(prefix + K.page, String(state.page))
  return out
}
