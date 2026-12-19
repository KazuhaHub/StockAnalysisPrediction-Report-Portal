import { api } from '../api/client'

// Personal preferences that follow the account (ADR 0053).
//
// Each preference still lives where it always did (the theme and language in PrefsProvider, the
// reading settings in reader.ts) and is still written to localStorage, which paints the first frame
// and serves pages before sign-in. This module adds the account copy:
//
// - After sign-in, syncAccountPreferences reads the account's saved values and hands each to the
//   applier its owner registered; an applier registered after the read (a lazily loaded page) reads
//   the account again. A key the account never saved keeps the browser's value.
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
// Whether the current reader's read has answered: 'in' once the account's values were applied, 'out'
// when nobody is signed in, null while a read is under way (it reaches every applier when it answers)
// or after it failed (the browser's values stay in force for this sign-in).
let answered: 'in' | 'out' | null = null
// One fresh read shared by the appliers registered in the same moment (a page module registers a few).
let lateRead: Promise<Record<string, unknown> | null> | null = null

/**
 * Registers where a key's value lives. An applier registered after the read (a lazily loaded page)
 * still gets the account's value: it reads the account again rather than replaying the earlier answer,
 * which another tab may have changed since. While nobody is signed in a personal key is dropped at
 * once. Either may call apply or forget during registration, so call this after what they use exists.
 */
export function registerPreferenceApplier(key: PreferenceKey, apply: (value: string) => void, forget?: () => void): () => void {
  appliers.set(key, apply)
  if (forget) personal.set(key, forget)
  if (answered === 'out') forget?.()
  else if (answered === 'in') void track(settleLate(key, apply))
  return () => {
    if (appliers.get(key) === apply) appliers.delete(key)
    if (forget && personal.get(key) === forget) personal.delete(key)
  }
}

// Reads of the account's values still under way, so a page whose first screen depends on one (the
// home page's default view) can wait for them. A read stops counting after READ_WAIT_MS even if it has
// not answered, so a hung request delays such a page instead of blanking it; its answer still applies.
const READ_WAIT_MS = 5000
const inFlight = new Set<Promise<unknown>>()
const settlingListeners = new Set<() => void>()
function track<T>(p: Promise<T>): Promise<T> {
  inFlight.add(p)
  settlingListeners.forEach((l) => l())
  const done = () => {
    if (inFlight.delete(p)) settlingListeners.forEach((l) => l())
  }
  const timer = setTimeout(done, READ_WAIT_MS)
  void p
    .finally(() => {
      clearTimeout(timer)
      done()
    })
    .catch(() => {})
  return p
}

/** Whether a read of the account's values is under way (see READ_WAIT_MS). */
export function preferencesSettling(): boolean {
  return inFlight.size > 0
}

export function subscribePreferencesSettling(listener: () => void): () => void {
  settlingListeners.add(listener)
  return () => settlingListeners.delete(listener)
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
export function syncAccountPreferences(username: string): Promise<void> {
  const read = readAccount(username)
  return username ? track(read) : read // signing out reads nothing
}

async function readAccount(username: string): Promise<void> {
  const mine = (generation += 1)
  user = username
  known.clear()
  touched.clear()
  pending = {}
  answered = null
  lateRead = null
  if (!username) {
    answered = 'out'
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
  answered = 'in'
  for (const key of PREFERENCE_KEYS) if (!touched.has(key)) settle(key, saved[key])
}

async function settleLate(key: PreferenceKey, apply: (value: string) => void): Promise<void> {
  const mine = generation
  if (!lateRead) {
    lateRead = api
      .get<{ preferences?: Record<string, unknown> }>('/api/me/preferences')
      .then((res) => res?.preferences ?? {})
      .catch(() => null) // the browser's value stays in force
    const settled = lateRead
    void settled.then(() => {
      if (lateRead === settled) lateRead = null
    })
  }
  const saved = await lateRead
  // Not if the reader changed, the key was changed in this tab meanwhile, or the applier was replaced.
  if (!saved || mine !== generation || touched.has(key) || appliers.get(key) !== apply) return
  settle(key, saved[key])
}

// Applies the account's value of one key, or drops the browser's copy of a personal key it lacks.
function settle(key: PreferenceKey, v: unknown): void {
  if (typeof v !== 'string') {
    personal.get(key)?.()
    return
  }
  known.set(key, v)
  appliers.get(key)?.(v)
}
