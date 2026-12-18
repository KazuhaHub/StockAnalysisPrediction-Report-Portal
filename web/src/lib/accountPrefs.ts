import { api } from '../api/client'

// Personal preferences that follow the account (ADR 0053).
//
// Each preference still lives where it always did (the theme and language in PrefsProvider, the
// reading settings in reader.ts) and is still written to localStorage, which paints the first frame
// and serves pages before sign-in. This module adds the account copy:
//
// - After sign-in, syncAccountPreferences reads the account's saved values and hands each to the
//   applier its owner registered. A key the account never saved keeps the browser's value.
// - Every change reports itself through savePreference, which sends it while someone is signed in.
//
// To add a preference: an entry in PREFERENCE_KEYS, the matching rule in userPreferenceRegistry
// (internal/app/user_prefs.go), a registerPreferenceApplier call where the value lives, and a
// savePreference call in its setter. The table does not change.

export const PREFERENCE_KEYS = [
  'theme',
  'lang',
  'market_colors',
  'reader.font_size',
  'reader.font_weight',
  'reader.wide',
  'home.views',
  'home.view_default',
] as const
export type PreferenceKey = (typeof PREFERENCE_KEYS)[number]

const appliers = new Map<PreferenceKey, (value: string) => void>()
// Keys that belong to the reader rather than to the browser: when the account holds none (or nobody is
// signed in) the browser's copy is dropped, so the next person at a shared browser does not inherit it.
const personal = new Map<PreferenceKey, () => void>()
// The value the account holds for each key, as far as this tab knows. A setter reporting a value the
// account already holds sends nothing, which is how an applier calling the ordinary setter stays quiet.
const known = new Map<PreferenceKey, string | null>()
// Keys changed in this tab since the current read began: the reader's own change is newer than
// whatever that read answers, so the answer must not undo it.
const touched = new Set<PreferenceKey>()
// Writes go one at a time, and changes made while one is out are folded into the next, so a burst (a
// slider dragged across its range) ends with the last value in the account, not whichever landed last.
let pending: Partial<Record<PreferenceKey, string | null>> = {}
let sending = false
let user = ''
let generation = 0

export function registerPreferenceApplier(key: PreferenceKey, apply: (value: string) => void, forget?: () => void): () => void {
  appliers.set(key, apply)
  if (forget) personal.set(key, forget)
  return () => {
    if (appliers.get(key) === apply) appliers.delete(key)
    if (forget && personal.get(key) === forget) personal.delete(key)
  }
}

/** The current reader's generation: a setter that settles later passes it back to savePreference. */
export function preferenceGeneration(): number {
  return generation
}

/**
 * Report a change; null resets the key to its default. Sends it to the account while signed in. A
 * setter that finishes asynchronously passes the generation it started under, so a change begun for
 * one reader is never sent to the next one's account.
 */
export function savePreference(key: PreferenceKey, value: string | null, startedUnder = generation): void {
  if (!user || startedUnder !== generation || known.get(key) === value) return
  known.set(key, value)
  touched.add(key)
  pending[key] = value
  void flush()
}

async function flush(): Promise<void> {
  if (sending) return
  const mine = generation
  while (mine === generation && Object.keys(pending).length > 0) {
    const batch = pending
    pending = {}
    sending = true
    try {
      await api.patch('/api/me/preferences', batch)
    } catch {
      // The browser copy is already saved; forget what this tab believed the account holds, so the
      // next change of these keys is sent again.
      if (mine === generation) for (const key of Object.keys(batch) as PreferenceKey[]) known.delete(key)
    } finally {
      sending = false
    }
  }
}

/**
 * Called whenever the signed-in identity changes ('' when nobody is). Reads the account's values and
 * applies them, unless the identity changed again before the answer came. Unsent changes of the
 * previous reader are dropped.
 */
export async function syncAccountPreferences(username: string): Promise<void> {
  const mine = (generation += 1)
  user = username
  known.clear()
  touched.clear()
  pending = {}
  if (!username) {
    personal.forEach((forget) => forget())
    return
  }
  let saved: Record<string, unknown>
  try {
    const res = await api.get<{ preferences?: Record<string, unknown> }>('/api/me/preferences')
    saved = res?.preferences ?? {}
  } catch {
    return // the browser's values stay in force
  }
  if (mine !== generation) return
  for (const key of PREFERENCE_KEYS) {
    const v = saved[key]
    if (touched.has(key)) continue
    if (typeof v !== 'string') {
      personal.get(key)?.()
      continue
    }
    known.set(key, v)
    appliers.get(key)?.(v)
  }
}
