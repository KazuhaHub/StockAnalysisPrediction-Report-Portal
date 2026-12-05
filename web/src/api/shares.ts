// Report share links (docs/adr/0049-report-share-links.md): the JSON the share endpoints speak. One
// spelling for the two policy values: -1 is "no limit", and null appears only as "inherit".

export const NO_LIMIT = -1

export type ShareState = 'live' | 'expired' | 'revoked' | 'withdrawn'
/** The list switch: live links, links that have ended (expired or revoked), or both. */
export type ShareListState = 'live' | 'ended' | 'all'

/** Why a live link is unavailable now (the failing rule), as the administrator's read names it. */
export type ShareReason =
  | 'account_missing'
  | 'account_disabled'
  | 'account_expired'
  | 'sharing_not_allowed'
  | 'report_missing'
  | 'report_internal'
  | 'report_not_readable'
  | 'evaluation_error'

/** One link as the reader's own list shows it. `title` is absent when the caller may not read the report now. */
export interface ShareRow {
  id: number
  report_id: number
  title?: string
  created_at: string
  expires_at: string | null
  revoked_at: string | null
  has_passcode: boolean
  locked: boolean
  views: number
  last_opened_at: string | null
  state: ShareState
}

export interface ShareAdminRow extends ShareRow {
  created_by: string
  sharer: string
  ou: { id: number; name: string } | null
  symbol: string
  version_label: string
  reason?: ShareReason
}

/** GET /api/shares/policy: the effective maximum lifetime in days, -1 when there is no limit. */
export interface SharePolicy {
  allowed: boolean
  max_days: number
}

/** POST /api/shares. `token` is in this response and nowhere else, ever. */
export interface ShareCreated {
  id: number
  token: string
  expires_at: string | null
}

export interface ShareAdminList {
  shares: ShareAdminRow[]
  total: number
  page: number
  page_size: number
}

/** The eight portal-wide limits (ADR 0049, "Limits an administrator can change"), in the console's order. */
export const SHARE_LIMIT_KEYS = [
  'share_open_per_ip_min',
  'share_open_per_link_min',
  'share_passcode_fail_max',
  'share_passcode_lock_min',
  'share_create_per_hour',
  'share_live_cap',
  'share_retention_days',
  'share_max_lifetime_days',
] as const
export type ShareLimitKey = (typeof SHARE_LIMIT_KEYS)[number]
export type ShareLimitValues = Record<ShareLimitKey, number>

export interface ShareLimitsResp {
  limits: ShareLimitValues
  defaults: ShareLimitValues
  ranges: Record<ShareLimitKey, [number, number]>
  no_limit: number
  /** Only on a save: how many live links run past the new longest lifetime. */
  exceeding?: number
}

export interface SharePolicyResult<T> {
  own: T | null
  effective: T
  source_ou: number
  inherited: boolean
  available: boolean
}

export interface SharePolicyEntry {
  id: number
  name: string
  parent_id: number
  is_default: boolean
  allowed: SharePolicyResult<boolean>
  max_days: SharePolicyResult<number>
  live_links: number
}

export interface SharePolicyList {
  groups: SharePolicyEntry[]
  ceiling: number
}

/** Tri-state body of PUT /api/admin/shares/policy/{ou}: absent = unchanged, null = inherit, -1 = no limit. */
export interface SharePolicyPatch {
  allowed?: boolean | null
  max_days?: number | null
  revoke?: boolean
}

export interface SharePolicyPreview {
  groups: SharePolicyEntry[]
  withdraws: number
  ceiling: number
}

export interface SharePolicySaved {
  group: SharePolicyEntry
  revoked: number
  ceiling: number
}

/** The body of both edits (reader and administrator). `passcode`: absent = keep, string = set, null = remove. */
export interface ShareEditBody {
  days?: number
  never?: true
  passcode?: string | null
}

export interface ShareBulkResult {
  changed: number
  skipped: number
}

/** POST /api/share/open: the closed field list the shared page renders. */
export interface SharedReport {
  title: string
  symbol: string
  name: string
  date: string
  version_label: string
  body: string
  shared_by: string
  expires_at: string | null
  share_id: number
}

/** The state is ended for good: a revoked or expired link. */
export const shareEnded = (row: Pick<ShareRow, 'state'>) => row.state === 'expired' || row.state === 'revoked'
