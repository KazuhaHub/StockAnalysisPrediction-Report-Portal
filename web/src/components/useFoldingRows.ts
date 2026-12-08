import { useEffect, useRef, useState, type Key } from 'react'

const OPEN_DELAY = 30
const UNMOUNT_DELAY = 450

/**
 * State for table rows whose detail unfolds and folds (Expand) rather than appearing:
 * - `wanted`: what the reader asked for, at once (drives the toggles and the open-row tint);
 * - `rendered`: rows whose detail is mounted; a row stays here while its fold plays out;
 * - `open`: rows whose fold is open; it follows `wanted` a beat later so a row mounts closed first.
 * Reopening a row while it is still folding shut cancels its pending unmount, so the detail never
 * disappears from a row the reader has just reopened.
 */
export function useFoldingRows<K extends Key>() {
  const [wanted, setWanted] = useState<K[]>([])
  const [rendered, setRendered] = useState<K[]>([])
  const [open, setOpen] = useState<K[]>([])
  const timers = useRef(new Map<K, ReturnType<typeof setTimeout>>())
  useEffect(() => {
    const all = timers.current
    return () => all.forEach(clearTimeout)
  }, [])
  const later = (key: K, fn: () => void, ms: number) => {
    clearTimeout(timers.current.get(key))
    timers.current.set(key, setTimeout(() => { timers.current.delete(key); fn() }, ms))
  }
  const toggle = (expanded: boolean, key: K) => {
    const add = (v: K[]) => (v.includes(key) ? v : [...v, key])
    const drop = (v: K[]) => v.filter((k) => k !== key)
    if (expanded) {
      setWanted(add)
      setRendered(add)
      later(key, () => setOpen(add), OPEN_DELAY)
    } else {
      setWanted(drop)
      setOpen(drop)
      later(key, () => setRendered(drop), UNMOUNT_DELAY)
    }
  }
  /** Forget every row, e.g. when the table shows another record. */
  const reset = () => {
    timers.current.forEach(clearTimeout)
    timers.current.clear()
    setWanted([]); setRendered([]); setOpen([])
  }
  return { wanted, rendered, open, toggle, reset }
}
