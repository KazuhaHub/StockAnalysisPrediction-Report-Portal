import { NO_LIMIT } from '../api/shares'

// Small pure helpers behind the share dialog, the editors and the lists (ADR 0049).

export const PASSCODE_MIN_BYTES = 6
export const PASSCODE_MAX_BYTES = 72
const PRESET_DAYS = [1, 7, 30, 90]
const MS_PER_DAY = 24 * 60 * 60 * 1000

/**
 * The lifetimes a person may pick: 1, 7, 30 and 90 days, capped by the effective maximum. A maximum
 * below 90 that is not one of them is offered as the last choice, so the largest allowed lifetime is
 * always on the list. `never` is true only when no limit applies (the maximum is -1).
 */
export function lifetimePresets(maxDays: number): { days: number[]; never: boolean } {
  if (maxDays === NO_LIMIT) return { days: PRESET_DAYS, never: true }
  const max = Math.max(1, maxDays)
  const days = PRESET_DAYS.filter((d) => d <= max)
  if (!days.includes(max) && max < PRESET_DAYS[PRESET_DAYS.length - 1]) days.push(max)
  return { days, never: false }
}

/** The lifetime a form opens on: seven days where allowed, otherwise the longest allowed. */
export function defaultLifetime(maxDays: number): number {
  const { days } = lifetimePresets(maxDays)
  return days.includes(7) ? 7 : days[days.length - 1]
}

// No 0/O, 1/l/I: a passcode is read out or retyped by a person.
const PASSCODE_ALPHABET = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'

/** A generated passcode of 10 characters from an unambiguous alphabet, drawn from the browser's CSPRNG. */
export function generatePasscode(length = 10): string {
  const limit = 256 - (256 % PASSCODE_ALPHABET.length)
  let out = ''
  while (out.length < length) {
    const bytes = crypto.getRandomValues(new Uint8Array(length * 2))
    for (const b of bytes) {
      if (b < limit && out.length < length) out += PASSCODE_ALPHABET[b % PASSCODE_ALPHABET.length]
    }
  }
  return out
}

/** The passcode's length in bytes, which is what the server bounds (bcrypt's input limit). */
export const passcodeBytes = (value: string) => new TextEncoder().encode(value).length
/** A space at either end is lost when a passcode is pasted into a chat or an e-mail, locking the
 *  recipient out, so a passcode may not start or end with one. */
export const passcodeTrimmed = (value: string) => value === value.trim()
export const passcodeValid = (value: string) => {
  if (!passcodeTrimmed(value)) return false
  const n = passcodeBytes(value)
  return n >= PASSCODE_MIN_BYTES && n <= PASSCODE_MAX_BYTES
}

/** The address a link is handed out as: the token travels in the fragment, which no server ever sees. */
export const shareUrl = (token: string, origin = window.location.origin) => `${origin}/s#${token}`

/** A relative phrase ("in 5 days", "2 hours ago") in the reader's language. */
export function relativeTime(instant: string, locale: string, now = Date.now()): string {
  const at = Date.parse(instant)
  if (!Number.isFinite(at)) return ''
  const diff = at - now
  const abs = Math.abs(diff)
  const units: [Intl.RelativeTimeFormatUnit, number][] = [
    ['day', MS_PER_DAY], ['hour', 3_600_000], ['minute', 60_000],
  ]
  let fmt: Intl.RelativeTimeFormat
  try { fmt = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' }) } catch { fmt = new Intl.RelativeTimeFormat('en', { numeric: 'auto' }) }
  for (const [unit, ms] of units) {
    if (abs >= ms) return fmt.format(Math.round(diff / ms), unit)
  }
  return fmt.format(0, 'minute')
}

/** Whole days between an instant and now, rounded up: how long a link still has to run. */
export const daysFromNow = (instant: string, now = Date.now()) => Math.ceil((Date.parse(instant) - now) / MS_PER_DAY)
