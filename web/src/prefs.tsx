import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import dayjs from 'dayjs'
import type { Locale as AntdLocale } from 'antd/es/locale'
import i18n, { LOCALE_KEY } from './i18n'
import base from './locales/bundles/zh-CN'
import { BASE_LANG, LANGS, findLang, normalizeSaved, detectLang, type LangBundle } from './locales'
import { MARKET_COLORS_KEY, isMarketColorsPref, type MarketColorsPref } from './lib/marketTone'
import { ReaderMarketColorsContext } from './lib/useMarketTone'
import { preferenceGeneration, registerPreferenceApplier, savePreference } from './lib/accountPrefs'

export type ThemeMode = 'light' | 'dark' | 'auto'

const THEME_KEY = 'rp_theme'

export interface LangOption {
  code: string
  label: string
}

interface PrefsCtx {
  mode: ThemeMode
  dark: boolean
  lang: string
  antd: AntdLocale // antd ConfigProvider locale for the active language
  langs: LangOption[]
  setMode: (m: ThemeMode) => void
  setLang: (code: string) => void
  /** Which colour means a rise for this reader: the site default, or one convention (lib/marketTone). */
  marketColors: MarketColorsPref
  setMarketColors: (v: MarketColorsPref) => void
  /** Theme, language and price colours back to their defaults, here and in the account. */
  resetDisplay: () => void
}

const Ctx = createContext<PrefsCtx | null>(null)
const LANG_OPTIONS: LangOption[] = LANGS.map((l) => ({ code: l.code, label: l.label }))

function systemDark(): boolean {
  return window.matchMedia('(prefers-color-scheme: dark)').matches
}

export function PrefsProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(() => {
    const s = localStorage.getItem(THEME_KEY)
    return s === 'light' || s === 'dark' || s === 'auto' ? s : 'auto'
  })
  // Explicit saved choice wins; first visit (nothing saved) follows the browser language.
  const [lang, setLangState] = useState<string>(() => {
    const saved = localStorage.getItem(LOCALE_KEY)
    return saved ? normalizeSaved(saved) : detectLang()
  })
  // Kept in this browser like the theme and the language. Never derived from the language: a reader
  // of any language may follow any market.
  const [marketColors, setMarketColorsState] = useState<MarketColorsPref>(() => {
    const s = localStorage.getItem(MARKET_COLORS_KEY)
    return isMarketColorsPref(s) ? s : 'site'
  })
  const [antd, setAntd] = useState<AntdLocale>(base.antd)
  const [sysDark, setSysDark] = useState(systemDark)
  const reqRef = useRef(0) // sequence token: only the latest language request may apply (guards out-of-order lazy loads)

  // When following the system, listen for system theme changes
  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)')
    const on = () => setSysDark(mq.matches)
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  }, [])

  const dark = mode === 'auto' ? sysDark : mode === 'dark'

  // Native UI (scrollbars, form controls, the boot splash) follows the document's color-scheme, not
  // antd's tokens. index.css only declares 'light dark', which means "whatever the OS says", so a
  // reader who chose light on a dark OS kept dark scrollbars. Pin it to the effective theme before
  // paint; public/theme-boot.js sets the same attributes before the app loads.
  useLayoutEffect(() => {
    const el = document.documentElement
    el.style.colorScheme = dark ? 'dark' : 'light'
    el.dataset.theme = dark ? 'dark' : 'light'
  }, [dark])

  const setMode = useCallback((m: ThemeMode) => {
    setModeState(m)
    localStorage.setItem(THEME_KEY, m)
    savePreference('theme', m)
  }, [])

  const setMarketColors = useCallback((v: MarketColorsPref) => {
    if (!isMarketColorsPref(v)) return
    setMarketColorsState(v)
    localStorage.setItem(MARKET_COLORS_KEY, v)
    // 'site' is the default, so the account forgets the key rather than storing it.
    savePreference('market_colors', v === 'site' ? null : v)
  }, [])

  // apply activates a loaded bundle: register its strings once, then switch i18n + dayjs + antd.
  const apply = useCallback((code: string, b: LangBundle) => {
    if (!i18n.hasResourceBundle(code, 'translation')) {
      i18n.addResourceBundle(code, 'translation', b.translation)
    }
    dayjs.locale(b.dayjs)
    setAntd(b.antd)
    void i18n.changeLanguage(code)
  }, [])

  // remember=false switches without saving the choice: a reset goes back to following the browser.
  const switchLang = useCallback(
    (code: string, remember: boolean) => {
      const meta = findLang(code)
      if (!meta) return
      const req = (reqRef.current += 1)
      const reader = preferenceGeneration() // the bundle may load after another reader signed in
      // Apply (and only then persist / update state) after the bundle loads, and only if this
      // is still the latest request — so out-of-order lazy loads can't leave the UI on a
      // language the switcher doesn't show, and a failed load never desyncs or persists.
      meta.load().then(
        (m) => {
          if (req !== reqRef.current) return
          apply(code, m.default)
          setLangState(code)
          if (!remember) return
          localStorage.setItem(LOCALE_KEY, code)
          savePreference('lang', code, reader)
        },
        () => {
          /* bundle failed to load (e.g. a stale chunk after redeploy): keep the current language */
        },
      )
    },
    [apply],
  )
  const setLang = useCallback((code: string) => switchLang(code, true), [switchLang])

  // Defaults are "nothing saved": the theme follows the system, the language the browser and the
  // price colours the site. null makes the account forget each key, so other devices follow too.
  const resetDisplay = useCallback(() => {
    setModeState('auto')
    localStorage.removeItem(THEME_KEY)
    savePreference('theme', null)
    setMarketColorsState('site')
    localStorage.removeItem(MARKET_COLORS_KEY)
    savePreference('market_colors', null)
    localStorage.removeItem(LOCALE_KEY)
    savePreference('lang', null)
    switchLang(detectLang(), false)
  }, [switchLang])

  // On mount, activate the saved language. The base language's strings + antd are already
  // bundled (only dayjs needs setting); other languages are lazy-loaded and swapped in.
  useEffect(() => {
    // Self-heal a stored legacy code (e.g. 'zh' → 'zh-CN'), but leave a first-visit detection
    // unpersisted so it keeps following the browser until the user explicitly picks a language.
    const saved = localStorage.getItem(LOCALE_KEY)
    if (saved && saved !== lang) localStorage.setItem(LOCALE_KEY, lang)
    if (lang === BASE_LANG) {
      dayjs.locale(base.dayjs)
      return
    }
    const req = (reqRef.current += 1)
    findLang(lang)?.load().then(
      (m) => {
        if (req === reqRef.current) apply(lang, m.default)
      },
      () => {
        // saved/detected chunk unreachable → fall back to the bundled base so the switcher and
        // the rendered UI stay consistent (base strings/antd are already active).
        if (req === reqRef.current) setLangState(BASE_LANG)
      },
    )
    // run once on mount
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // The account's saved values (lib/accountPrefs) arrive through the ordinary setters. An unknown
  // value is ignored by each setter's own check, so a newer release's value cannot break this one.
  useEffect(() => {
    const off = [
      registerPreferenceApplier('theme', (v) => {
        if (v === 'light' || v === 'dark' || v === 'auto') setMode(v)
      }),
      // A language this build has no bundle for is left alone: sending the fallback back would
      // overwrite what a newer release saved.
      registerPreferenceApplier('lang', (v) => {
        if (findLang(v)) setLang(v)
      }),
      registerPreferenceApplier('market_colors', (v) => setMarketColors(v as MarketColorsPref)),
    ]
    return () => off.forEach((f) => f())
  }, [setMode, setLang, setMarketColors])

  // Keep CSS variables and the body background in sync with dark mode (used by markdown borders, etc.)
  useEffect(() => {
    document.documentElement.style.setProperty('--rp-border', dark ? 'rgba(255,255,255,0.16)' : 'rgba(0,0,0,0.12)')
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  }, [dark])

  const value = useMemo(
    () => ({ mode, dark, lang, antd, langs: LANG_OPTIONS, setMode, setLang, marketColors, setMarketColors, resetDisplay }),
    [mode, dark, lang, antd, setMode, setLang, marketColors, setMarketColors, resetDisplay],
  )
  return (
    <Ctx.Provider value={value}>
      <ReaderMarketColorsContext.Provider value={marketColors}>{children}</ReaderMarketColorsContext.Provider>
    </Ctx.Provider>
  )
}

export function usePrefs(): PrefsCtx {
  const c = useContext(Ctx)
  if (!c) throw new Error('usePrefs must be used within PrefsProvider')
  return c
}

/**
 * The preferences when a provider is above, else null. For shared code that also renders where there is none (a test,
 * an embed) and can fall back to i18next's language; `usePrefs` is for everything that is always inside the provider.
 */
export function useOptionalPrefs(): PrefsCtx | null {
  return useContext(Ctx)
}
