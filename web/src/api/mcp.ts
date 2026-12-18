// The MCP management API (ADR 0050): an account's own tokens, the administrator's view of them, the
// per-unit policy and the portal-wide switch. Backend: internal/app/mcp_api.go.

/** A place a personal token can be used: the MCP server or the REST API. They are separate products with separate switches. */
export type McpSurface = 'mcp' | 'api'
export type McpLevel = 'off' | 'read' | 'account'
/** The level a token is created with: a token is never "off". */
export type McpTokenLevel = Exclude<McpLevel, 'off'>
/** `suspended`: its unit has switched this credential's sign-in method off; it works again when it is switched back on. */
export type McpTokenStatus = 'active' | 'expired' | 'revoked' | 'suspended'

/** The sign-in methods a unit lets MCP clients use. `none` is what a corrupt stored value reads as; it is never saved. */
export type McpAuthMethods = 'token' | 'oauth' | 'both' | 'none'
/** What an administrator can choose. */
export type McpAuthMethodsChoice = Exclude<McpAuthMethods, 'none'>
export const MCP_AUTH_METHODS: McpAuthMethodsChoice[] = ['token', 'oauth', 'both']

/** Whether a unit's methods allow one way in. A missing value reads as both, as every unit did before the setting existed. */
export const methodAllows = (methods: McpAuthMethods | undefined, way: 'token' | 'oauth'): boolean => {
  const m = methods ?? 'both'
  return m === 'both' || m === way
}

/** A token's grant on one surface right now. */
export interface McpEffective {
  level: McpLevel
  scopes?: string[]
}

/** One credential as the server shows it: never the value, never the hash. */
export interface McpToken {
  id: number
  username: string
  name: string
  kind: 'personal' | 'oauth'
  /** The first characters of the value, enough to recognise it in a list. */
  prefix: string
  level: McpTokenLevel
  /** Where it may be used. A token from before the field reads as MCP only; a connected app is always MCP only. */
  surfaces?: McpSurface[]
  /**
   * What it acts as right now, per surface it carries, never folded across surfaces: the lower of its own level and
   * its unit's for that surface. Empty once it has ended or is suspended. `scopes` (what it may do there: its grant
   * narrowed by that level and its account's role) is only on an account's own list.
   */
  effective?: Partial<Record<McpSurface, McpEffective>>
  /** The grant it was given (ADR 0054), canonical resource:level; null when it names none and holds whatever its account may. */
  scopes?: string[] | null
  client_id: string
  status: McpTokenStatus
  created_at: string
  expires_at: string
  /** When it really stops working under its unit's current longest lifetime; never later than expires_at. */
  effective_expires_at?: string
  /** A permanent token: its expires_at is the far-future sentinel. */
  never_expires?: boolean
  last_used_at: string
  last_used_ip: string
  revoked_at: string
  revoked_by: string
  /** Portal-wide list only: the unit the holder is in (0 = none, which is the Default unit). */
  ou?: number
  ou_name?: string
}

/** What the holder's unit grants right now. `ou` is the unit the account sits in. */
export interface McpHolderPolicy {
  /** The unit's level for account tokens on the MCP endpoint. */
  access: McpLevel
  /** The unit's level for account tokens on the REST API. A server that does not send it reads as off. */
  api_access?: McpLevel
  /** The longest token lifetime in days; 0 means no limit (tokens may never expire). */
  max_days: number
  /** The sign-in methods the unit allows. */
  auth_methods: McpAuthMethods
  ou: number
}

/** GET /api/me/mcp/tokens, and the same shape for an administrator reading one account. */
export interface McpTokenList {
  /** The portal's MCP switch. */
  enabled: boolean
  /** The portal's API switch. */
  api_enabled?: boolean
  /** The portal's trusted public URL, '' when none is set. */
  public_url: string
  policy: McpHolderPolicy
  tokens: McpToken[]
  username?: string
}

export interface McpTokenCreate {
  name: string
  level: McpTokenLevel
  /** Omitted when `never` is set. */
  days?: number
  /** A permanent token; only a unit with no lifetime limit allows it. */
  never?: boolean
  /** The surfaces the token may be used on; at least one. */
  surfaces: McpSurface[]
  /** The grant, canonical resource:level; left out, the token holds whatever its account, role and unit allow. */
  scopes?: string[]
}

export interface McpTokenCreated {
  ok: boolean
  /** The value, shown once. */
  token: string
  item: McpToken
}

export interface McpAdminTokenList {
  tokens: McpToken[]
  total: number
}

export interface McpPolicyResult<T> {
  own: T | null
  effective: T
  source_ou: number
  inherited: boolean
  available: boolean
}

export interface McpPolicyEntry {
  id: number
  name: string
  parent_id: number
  is_default: boolean
  access: McpPolicyResult<McpLevel>
  api_access: McpPolicyResult<McpLevel>
  token_max_days: McpPolicyResult<number>
  auth_methods: McpPolicyResult<McpAuthMethods>
  live_tokens: number
}

export interface McpPolicyList {
  groups: McpPolicyEntry[]
  ceiling_days: number
}

/** Tri-state body of PUT /api/admin/mcp/policy/{ou}: absent = unchanged, null = inherit. */
export interface McpPolicyPatch {
  access?: McpLevel | null
  api_access?: McpLevel | null
  token_max_days?: number | null
  auth_methods?: McpAuthMethodsChoice | null
}

export interface McpPolicySaved {
  group: McpPolicyEntry
  ceiling_days: number
}

export interface McpSettings {
  /** The MCP switch. */
  enabled: boolean
  /** The API switch (account tokens on /api/v1). */
  api_enabled: boolean
  path: string
  /** The portal's trusted public URL, '' when none is set. */
  public_url: string
  /** The address OAuth clients are told to use: the public URL, else the one this page was reached by. */
  issuer?: string
  /** The issuer is plain http on a host that is not this computer: the Public URL setting is missing. */
  issuer_insecure?: boolean
}

export const MCP_SURFACES: McpSurface[] = ['mcp', 'api']
/** Where a token works: a token that names nothing is MCP only, as every token from before the field was. */
export const tokenSurfaces = (token: Pick<McpToken, 'surfaces'>): McpSurface[] => (token.surfaces && token.surfaces.length > 0 ? token.surfaces : ['mcp'])

/** The surfaces a token has an effective grant on, the page's own surface first. */
export const effectiveSurfaces = (token: McpToken, first?: McpSurface): McpSurface[] => {
  const carried = tokenSurfaces(token).filter((x) => token.effective?.[x])
  return first ? [...carried].sort((a, b) => Number(b === first) - Number(a === first)) : carried
}

export const MCP_LEVELS: McpLevel[] = ['off', 'read', 'account']
export const MCP_RANK: Record<McpLevel, number> = { off: 0, read: 1, account: 2 }
/** An unknown value reads as off, as the server does. */
export const mcpRank = (level: string): number => MCP_RANK[level as McpLevel] ?? 0

export const MCP_TOKEN_NAME_MAX = 80
export const MCP_DEFAULT_DAYS = 30
export const MCP_DAYS_CEILING = 365
/** The stored longest lifetime that means "no limit". */
export const MCP_NO_LIMIT = 0
