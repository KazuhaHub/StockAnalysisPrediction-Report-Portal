import { useCallback, useEffect, useState } from 'react'
import { api } from '../api/client'
import type { ScopesInfo } from './scopes'

/** GET /api/scopes: the permission registry and what the signed-in account may grant (ADR 0054). */
export function useScopes(enabled = true): { info: ScopesInfo | null; error: boolean; reload: () => void } {
  const [info, setInfo] = useState<ScopesInfo | null>(null)
  const [error, setError] = useState(false)
  const load = useCallback(() => {
    setError(false)
    api.get<ScopesInfo>('/api/scopes')
      // An answer without the registry is no answer: the forms then say so instead of offering an empty grid.
      .then((r) => (r && Array.isArray(r.resources) && r.account && Array.isArray(r.account.grantable) ? setInfo(r) : setError(true)))
      .catch(() => setError(true))
  }, [])
  useEffect(() => { if (enabled) load() }, [enabled, load])
  return { info, error, reload: load }
}
