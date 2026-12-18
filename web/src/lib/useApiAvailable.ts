import { useAuth } from '../auth'

/**
 * Whether the REST API is usable by the signed-in account. The server resolves it (`api_available` on
 * /api/me; MCP has its own switch, `mcp_available`); a server that does not send it reads as false, so the
 * page and its entries stay hidden. This hook is the only way a screen reads it.
 */
export function useApiAvailable(): boolean {
  return useAuth().apiAvailable === true
}
