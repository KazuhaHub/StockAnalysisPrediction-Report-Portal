import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api } from '../api/client'
import type { DirectoryOu, DirectoryOusResp, DirectoryReachResp, DirectoryResolveResp } from '../api/types'
import { indexOus } from './recipientPickerLogic'

/** Every OU of the directory (one small request: the browser, search coverage and chips all need the tree). */
export function useDirectoryOus() {
  const [state, setState] = useState<{ ous: DirectoryOu[] | null; error: boolean }>({ ous: null, error: false })
  const [nonce, setNonce] = useState(0)
  useEffect(() => {
    let live = true
    setState((s) => (s.error ? { ous: s.ous, error: false } : s))
    api
      .get<DirectoryOusResp>('/api/directory/ous')
      .then((r) => live && setState({ ous: r.ous ?? [], error: false }))
      .catch(() => live && setState({ ous: null, error: true }))
    return () => {
      live = false
    }
  }, [nonce])
  const byId = useMemo(() => indexOus(state.ous ?? []), [state.ous])
  const reload = useCallback(() => setNonce((n) => n + 1), [])
  return { ous: state.ous ?? [], loaded: state.ous !== null, byId, loading: state.ous === null && !state.error, error: state.error, reload }
}
export type DirectoryOus = ReturnType<typeof useDirectoryOus>

const REACH_DEBOUNCE_MS = 250

/**
 * How many people a selection reaches, asked of the server (the union of every OU's subtree and the
 * accounts, each counted once). Debounced, since a draft changes with every tick of a checkbox.
 * `count` is null until the answer for the CURRENT selection is in.
 */
export function useReach(principals: readonly string[], enabled: boolean) {
  const key = principals.join('\n')
  const [state, setState] = useState<{ key: string; count: number | null; failed: boolean }>({ key: '', count: null, failed: false })
  useEffect(() => {
    if (!enabled || principals.length === 0) return
    let live = true
    const timer = setTimeout(() => {
      api
        .post<DirectoryReachResp>('/api/directory/reach', { principals })
        .then((r) => live && setState({ key, count: r.count, failed: false }))
        .catch(() => live && setState({ key, count: null, failed: true }))
    }, REACH_DEBOUNCE_MS)
    return () => {
      live = false
      clearTimeout(timer)
    }
    // `principals` is represented by `key`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, enabled])
  const current = enabled && principals.length > 0 && state.key === key
  return { count: current ? state.count : null, failed: current && state.failed }
}

export const RESOLVE_CHUNK = 500
const RETRY_BASE_MS = 2000
const RETRY_MAX_MS = 30000

/**
 * Display names for stored principals (`g:<id>` / `u:<name>`), resolved in batches. Until a name is
 * known, and for a principal that no longer exists, the raw string is shown: printing nothing would
 * quietly drop a recipient from a list somebody is reading to check who a thing goes to.
 */
export function usePrincipalNames(principals: readonly string[]) {
  const [names, setNames] = useState<Record<string, string>>({})
  const asked = useRef(new Set<string>())
  const failures = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [retryNonce, setRetryNonce] = useState(0)
  const key = principals.join('\n')
  useEffect(() => () => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
  }, [])
  useEffect(() => {
    const need = [...new Set(principals)].filter((p) => !asked.current.has(p))
    if (need.length === 0) return
    need.forEach((p) => asked.current.add(p))
    for (let i = 0; i < need.length; i += RESOLVE_CHUNK) {
      const chunk = need.slice(i, i + RESOLVE_CHUNK)
      api
        .post<DirectoryResolveResp>('/api/directory/resolve', { principals: chunk })
        .then((r) => {
          setNames((prev) => {
            const next = { ...prev }
            for (const it of r.items ?? []) if (!it.missing) next[it.principal] = it.kind === 'group' ? it.name : it.display || it.name
            return next
          })
        })
        .then(() => {
          failures.current = 0
        })
        .catch(() => {
          // A failed lookup is asked again: on the next change of the list, or after a backoff.
          chunk.forEach((p) => asked.current.delete(p))
          if (timer.current) return
          const wait = Math.min(RETRY_BASE_MS * 2 ** failures.current, RETRY_MAX_MS)
          failures.current += 1
          timer.current = setTimeout(() => {
            timer.current = null
            setRetryNonce((n) => n + 1)
          }, wait)
        })
    }
    // `principals` is represented by `key`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, retryNonce])
  return useCallback((p: string) => names[p] ?? p, [names])
}
