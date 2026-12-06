import dayjs from 'dayjs'
import type { UserRow } from '../../api/types'

// What the accounts list and an account's own page both need to say about one account.

export const ROLE_COLOR: Record<string, string> = { admin: 'gold', operator: 'blue', user: 'default' }

export type AccountStatus = 'active' | 'disabled' | 'expired'

/** Disabled wins over expired: a switched-off account is off whatever its validity date says. */
export function accountStatus(u: Pick<UserRow, 'active' | 'expires_at'>): AccountStatus {
  if (!u.active) return 'disabled'
  if (u.expires_at && dayjs(u.expires_at).endOf('day').isBefore(dayjs())) return 'expired'
  return 'active'
}

/** The path of an account's own page. */
export const userPath = (username: string) => `/manage/users/${encodeURIComponent(username)}`

/** The Users page's OU tab with one unit selected. */
export const ouPath = (id: number) => `/manage/users?tab=groups&ou=${id}`
