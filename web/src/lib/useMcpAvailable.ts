import { useAuth } from '../auth'

/**
 * Whether MCP is usable by the signed-in account: the portal switch is on and the account's unit grants
 * more than off. The server resolves it (`mcp_available` on /api/me); this hook is the only way a screen
 * reads it, so the launcher tile, the home hint, the account page's token section and the connect page
 * itself always agree. When it is false every account-side MCP surface is hidden outright and nothing
 * explains why. The administrators' console (/manage/mcp) does not use it.
 */
export function useMcpAvailable(): boolean {
  return useAuth().mcpAvailable === true
}
