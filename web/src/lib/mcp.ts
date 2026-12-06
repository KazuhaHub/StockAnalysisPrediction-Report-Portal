import { ApiError, errText } from '../api/client'
import type { StatusTone } from '../components/StatusTag'
import type { McpTokenStatus } from '../api/mcp'
import type { Translate } from './translate'

// Helpers for the MCP screens (ADR 0050, docs/mcp.md).

/**
 * The address clients connect to: the portal's public URL (a setting the server trusts) plus /mcp, and only
 * when none is set the origin this page was served from. `fromPublicUrl` says which of the two it is.
 */
export const mcpEndpoint = (publicUrl?: string, path = '/mcp'): string => `${(publicUrl || window.location.origin).replace(/\/+$/, '')}${path}`

/** The Claude Code command that adds this portal as an MCP server (docs/mcp.md). */
export function claudeCodeSnippet(url: string, token: string): string {
  return `claude mcp add --transport http report-portal ${url} \\\n  --header "Authorization: Bearer ${token}"`
}

/** The Cursor configuration (~/.cursor/mcp.json). */
export function cursorSnippet(url: string, token: string): string {
  return JSON.stringify({ mcpServers: { 'report-portal': { url, headers: { Authorization: `Bearer ${token}` } } } }, null, 2)
}

export const mcpStatusTone = (status: McpTokenStatus): StatusTone =>
  status === 'active' ? 'success' : status === 'expired' ? 'warning' : 'neutral'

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
