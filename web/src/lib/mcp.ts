import { ApiError, errText } from '../api/client'
import type { StatusTone } from '../components/StatusTag'
import type { McpTokenStatus } from '../api/mcp'
import type { Translate } from './translate'
import { scopeNames } from './scopes'

// Helpers for the MCP screens (ADR 0050, docs/mcp.md).

/**
 * The address clients connect to: the portal's public URL (a setting the server trusts) plus /mcp, and only
 * when none is set the origin this page was served from. `fromPublicUrl` says which of the two it is.
 */
export const mcpEndpoint = (publicUrl?: string, path = '/mcp'): string => `${(publicUrl || window.location.origin).replace(/\/+$/, '')}${path}`

export const mcpStatusTone = (status: McpTokenStatus): StatusTone =>
  status === 'active' ? 'success' : status === 'expired' || status === 'suspended' ? 'warning' : 'neutral'

/**
 * The words for a refused MCP request. The server's refusal carries the numbers a sentence needs
 * (`max_days`), so the code's translation is given them as values; anything without a string of its own
 * falls back to errText.
 */
export function mcpErrText(e: unknown, t: Translate): string {
  if (e instanceof ApiError && e.code) {
    const key = `err.${e.code}`
    const values: Record<string, unknown> = e.data && typeof e.data === 'object' ? { ...(e.data as Record<string, unknown>) } : {}
    // A sentence about a number of days is a plural: `count` is what picks the singular or the plural string.
    if (typeof values.max_days === 'number') values.count = values.max_days
    // A refusal that names scopes (scope_not_allowed) is shown with their words, not their codes.
    if (Array.isArray(values.scopes)) values.scopes = scopeNames(t, values.scopes)
    const text = t(key, values)
    if (text !== key) return text
  }
  return errText(e, t)
}

/** Copy text where the browser allows it; false says it did not, so the caller can say so. */
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
}
