import { ApiError, errText } from '../api/client'
import type { Translate } from './translate'

/**
 * The words for a refused share request. The server's refusal carries the numbers a sentence needs
 * (`limit`, `min`, `max`), so the code's translation is given them as values; anything without a string
 * of its own falls back to errText.
 */
export function shareErrText(e: unknown, t: Translate): string {
  if (e instanceof ApiError && e.code) {
    const key = `err.${e.code}`
    const values = e.data && typeof e.data === 'object' ? (e.data as Record<string, unknown>) : {}
    const text = t(key, values)
    if (text !== key) return text
  }
  return errText(e, t)
}

/** The server's stable code for a refusal, or '' for anything else (a network failure, a 500). */
export const shareErrCode = (e: unknown): string => (e instanceof ApiError && e.code ? e.code : '')
