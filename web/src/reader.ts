import { useSyncExternalStore } from 'react'
import { registerPreferenceApplier, savePreference } from './lib/accountPrefs'

// Reading preferences for the report view: body font size / weight and a wide
// layout toggle. Persisted in localStorage and shared across the reading pages
// (StockPage / RunPage) and AppLayout via a tiny external store, so the "Aa"
// popover, the rendered markdown, and the outer content width all stay in sync.

export const FONT_MIN = 13
export const FONT_MAX = 26
export const FONT_DEFAULT = 15
export const WEIGHTS = [400, 500, 600] as const

export interface ReaderPrefs {
  fontSize: number // px, applied as the .md-body base (headings/tables scale off it via em)
  fontWeight: number // 400 | 500 | 600
  wide: boolean // widen the reading column + lift the outer max-width on reading routes
}

const FS_KEY = 'rp_read_fs'
const FW_KEY = 'rp_read_fw'
const WIDE_KEY = 'rp_read_wide'

// Access via window.localStorage (jsdom provides it; a bare `localStorage` global
// is shadowed/undefined under some test runtimes) and tolerate it being blocked
// (private mode / opaque origin) by degrading to in-memory-only prefs.
function ls(): Storage | null {
  try {
    return typeof window !== 'undefined' ? window.localStorage : null
  } catch {
    return null
  }
}

export function clampFontSize(n: number): number {
  if (!Number.isFinite(n)) return FONT_DEFAULT
  return Math.min(FONT_MAX, Math.max(FONT_MIN, Math.round(n)))
}

export function normalizeWeight(n: number): number {
  return (WEIGHTS as readonly number[]).includes(n) ? n : 400
}

// Read a stored number, treating missing/blank/non-numeric as "unset" (null) so
// an absent key falls back to the default instead of being coerced to 0.
function readNum(key: string): number | null {
  const raw = ls()?.getItem(key)
  if (raw == null || raw === '') return null
  const n = Number(raw)
  return Number.isFinite(n) ? n : null
}

function loadInitial(): ReaderPrefs {
  const fs = readNum(FS_KEY)
  const fw = readNum(FW_KEY)
  return {
    fontSize: fs == null ? FONT_DEFAULT : clampFontSize(fs),
    fontWeight: fw == null ? 400 : normalizeWeight(fw),
    wide: ls()?.getItem(WIDE_KEY) === '1',
  }
}

let state: ReaderPrefs = loadInitial()
const subs = new Set<() => void>()

export function getReaderPrefs(): ReaderPrefs {
  return state
}

export function setReaderPrefs(p: Partial<ReaderPrefs>): void {
  const next: ReaderPrefs = { ...state }
  const writes: Array<[string, string]> = []
  if (p.fontSize !== undefined) {
    next.fontSize = clampFontSize(p.fontSize)
    writes.push([FS_KEY, String(next.fontSize)])
    savePreference('reader.font_size', String(next.fontSize))
  }
  if (p.fontWeight !== undefined) {
    next.fontWeight = normalizeWeight(p.fontWeight)
    writes.push([FW_KEY, String(next.fontWeight)])
    savePreference('reader.font_weight', String(next.fontWeight))
  }
  if (p.wide !== undefined) {
    next.wide = p.wide
    writes.push([WIDE_KEY, p.wide ? '1' : '0'])
    savePreference('reader.wide', p.wide ? 'true' : 'false')
  }
  // Commit + notify first, so a blocked or throwing Storage (Safari private mode,
  // quota exhausted) degrades to in-memory-only prefs rather than aborting the
  // update and leaking the error into the antd onChange handler.
  state = next
  subs.forEach((f) => f())
  const store = ls()
  if (store) {
    try {
      for (const [k, v] of writes) store.setItem(k, v)
    } catch {
      /* storage blocked/full: keep the applied in-memory value */
    }
  }
}

/**
 * Back to the defaults: nothing saved in this browser, and the account forgets its values too, so
 * every device falls back to the defaults rather than to a copy of them.
 */
export function resetReaderPrefs(): void {
  state = { fontSize: FONT_DEFAULT, fontWeight: 400, wide: false }
  subs.forEach((f) => f())
  const store = ls()
  if (store) {
    try {
      for (const k of [FS_KEY, FW_KEY, WIDE_KEY]) store.removeItem(k)
    } catch {
      /* storage blocked: the in-memory defaults still apply */
    }
  }
  savePreference('reader.font_size', null)
  savePreference('reader.font_weight', null)
  savePreference('reader.wide', null)
}

function subscribe(cb: () => void): () => void {
  subs.add(cb)
  return () => {
    subs.delete(cb)
  }
}

// Shared reactive hook — components re-render when any reading pref changes.
export function useReaderPrefs(): ReaderPrefs {
  return useSyncExternalStore(subscribe, getReaderPrefs, getReaderPrefs)
}

// The account's saved reading settings (lib/accountPrefs) arrive through the ordinary setter, which
// clamps them like any other input.
registerPreferenceApplier('reader.font_size', (v) => setReaderPrefs({ fontSize: Number(v) }))
registerPreferenceApplier('reader.font_weight', (v) => setReaderPrefs({ fontWeight: Number(v) }))
registerPreferenceApplier('reader.wide', (v) => setReaderPrefs({ wide: v === 'true' }))
