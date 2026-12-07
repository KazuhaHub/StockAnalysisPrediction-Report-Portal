import { useCallback, useEffect, useState } from 'react'
import { api } from '../api/client'
import type { McpTokenList } from '../api/mcp'
import type { LoadOpts } from './loadFailure'
import { useLoadFailure } from './useOnReconnect'

/** The signed-in account's MCP answer: its policy, the portal address and its credentials. */
export interface McpTokenSource {
  data: McpTokenList | null
  error: string
  loading: boolean
  reload: (opts?: LoadOpts) => Promise<void>
}

/**
 * Loads GET /api/me/mcp/tokens once for whoever reads it. The connect page calls this a single time and hands
 * the result to everything on it (the address, the guide, the token panel), so the page makes one request and
 * shows one loading state. `enabled` false leaves the request to a caller that passes its own source.
 */
export function useMcpTokenSource(enabled = true): McpTokenSource {
  const { failure, retryKey } = useLoadFailure()
  const [data, setData] = useState<McpTokenList | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(enabled)

  const reload = useCallback(async (opts?: LoadOpts) => {
    try {
      const r = await api.get<McpTokenList>('/api/me/mcp/tokens')
      setData({ ...r, tokens: r.tokens ?? [] })
      setError('')
      setLoading(false)
    } catch (e) {
      // A lost connection is not an answer: the reader keeps waiting and loads again when it returns.
      const text = failure(e, opts)
      if (text !== null) { setError(text); setLoading(false) }
    }
  }, [failure])
  useEffect(() => { if (enabled) void reload() }, [reload, retryKey, enabled])

  return { data, error, loading, reload }
}
