// The consent page's API (ADR 0050, phase 3). Backend: internal/app/oauth.go.

import type { McpLevel, McpTokenLevel } from './mcp'

/** What the person is being asked to approve: GET /api/oauth/requests/{id}. */
export interface OAuthRequestInfo {
  /** The portal-wide MCP switch. Off, the request is explained and cannot be approved. */
  enabled: boolean
  /** What the person's unit allows. */
  access: McpLevel
  /** The levels the person may grant, lowest first; empty when the unit allows none. */
  allowed_levels: McpTokenLevel[]
  /** What the form starts on: what the app asked for, capped by what is allowed. */
  default_level: McpTokenLevel | ''
  /** How many idle days end the connection (the unit's longest credential lifetime). */
  lifetime_days: number
  /** The person signed in a few minutes ago, which stands in for the password prompt on Allow. */
  recent_signin?: boolean
  /** What the client asked for, expanded to every level it implies (ADR 0054). */
  requested_scopes?: string[]
  /** What the person's account may grant right now, expanded. */
  allowed_scopes?: string[]
  /** What the form ticks: the request, or the old default of its level, narrowed to what is allowed. */
  default_scopes?: string[]
  /** The client named resource:level scopes. False: it asked for nothing in particular and the level choice stands. */
  scopes_named?: boolean
  client: { id: string; name: string }
  /** Where the app is sent afterwards. kind is web (https), local (loopback) or app (a custom scheme). */
  redirect: { uri: string; kind: 'web' | 'local' | 'app' | ''; host: string }
}

export interface OAuthDecisionResult {
  /** Where to send the browser: the app's redirect address, with a code or an error. */
  redirect: string
}
