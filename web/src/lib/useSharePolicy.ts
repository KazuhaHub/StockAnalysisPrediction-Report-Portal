import { useEffect, useState } from 'react'
import { api } from '../api/client'
import type { SharePolicy } from '../api/shares'

// The signed-in reader's share policy (ADR 0049): whether sharing is offered at all, and the longest
// lifetime they may give a link (-1 for no limit; an administrator gets the portal-wide ceiling). `null`
// until the first answer, and after a failed one, which every caller treats as "not offered". A screen
// that needs the limit itself (an edit dialog) waits for `policy` and, when `failed`, says so and offers
// `retry` instead of guessing a number.
export function useSharePolicy(enabled = true) {
  const [policy, setPolicy] = useState<SharePolicy | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    if (!enabled) return
    let alive = true
    setLoaded(false)
    Promise.resolve()
      .then(() => api.get<SharePolicy>('/api/shares/policy'))
      .then((p) => { if (alive) setPolicy(p && typeof p.allowed === 'boolean' ? p : null) })
      .catch(() => { if (alive) setPolicy(null) })
      .finally(() => { if (alive) setLoaded(true) })
    return () => { alive = false }
  }, [enabled, attempt])
  return { policy, loaded, failed: loaded && policy === null, retry: () => setAttempt((n) => n + 1) }
}
