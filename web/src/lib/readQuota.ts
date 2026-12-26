// The daily read quota (ADR 0056), as the SPA sees it: the facts of a refusal, and the
// X-Read-Quota header the server sends once an account is close to its limit. This module imports
// nothing from the API client, which calls into it.

/** What the server says when it withholds a report body. */
export interface ReadQuotaBlock {
  limit: number
  used: number
  /** Reports of the request not yet read today; above what remains when used is below limit. */
  needed?: number
  /** RFC3339 UTC instant. */
  resets_at: string
  export_allowed: boolean
}

/** The refusal carried by a 429 read_quota error, or null for any other error. */
export function readQuotaBlock(error: unknown): ReadQuotaBlock | null {
  const e = error as { status?: number; code?: string; data?: unknown } | null | undefined
  if (e?.status !== 429 || e.code !== 'read_quota') return null
  const d = (e.data ?? {}) as Partial<ReadQuotaBlock>
  return { limit: d.limit ?? 0, used: d.used ?? 0, needed: d.needed, resets_at: d.resets_at ?? '', export_allowed: d.export_allowed === true }
}

export type ReadQuotaUsage = { used: number; limit: number }

export function parseReadQuota(header: string | null | undefined): ReadQuotaUsage | null {
  const m = /^(\d+)\/(\d+)$/.exec(header ?? '')
  return m ? { used: Number(m[1]), limit: Number(m[2]) } : null
}

let listener: ((usage: ReadQuotaUsage) => void) | null = null

export function onReadQuota(fn: ((usage: ReadQuotaUsage) => void) | null) {
  listener = fn
}

export function noteReadQuota(header: string | null | undefined) {
  const usage = parseReadQuota(header)
  if (usage) listener?.(usage)
}

// Kept in memory too, so a browser that refuses storage is told once per page load, not per request.
const claimed = new Map<string, string>()

/** True the first time it is asked for this account on this calendar day (the viewer's). */
export function claimReadQuotaNotice(user: string, now = new Date()): boolean {
  const day = `${now.getFullYear()}-${now.getMonth() + 1}-${now.getDate()}`
  const key = `rp.readQuotaNotice.${user}`
  let seen = claimed.get(key)
  try {
    seen = localStorage.getItem(key) ?? undefined
  } catch {
    /* storage refused: the in-memory answer stands */
  }
  if (seen === day) return false
  claimed.set(key, day)
  try {
    localStorage.setItem(key, day)
  } catch {
    /* as above */
  }
  return true
}
