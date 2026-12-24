import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useState, type CSSProperties, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation } from 'react-router'
import { api } from './api/client'
import type { HomeMoreStyle, SiteSettings, VersionDisplay } from './api/types'
import { BrandIcon } from './components/icons'
import { clearSWUpdate, trackSWUpdates } from './lib/swUpdate'
import { pageTitle, routeTitle } from './lib/pageTitle'
import { startVisiblePoll } from './lib/visiblePoll'
import { isMarketColors } from './lib/marketTone'
import { SiteEffectContext, applySiteEffect, toSiteEffect } from './lib/siteEffects'
import { SiteMarketColorsContext } from './lib/useMarketTone'

const DEFAULT_FAVICON = '/favicon.svg'
const DEFAULT_SETTINGS: SiteSettings = {
  siteTitle: '',
  siteLogoUrl: '',
  homeMoreStyle: 'expand',
  footerText: '',
  footerShowInfo: true,
  versionDisplay: 'footer',
  pwaEnabled: true,
  pwaIconUrl: '',
  marketColors: 'red_up',
  siteEffect: 'none',
}

interface SiteCtx {
  settings: SiteSettings
  title: string
  logoUrl: string
  refresh: () => Promise<SiteSettings>
}

const Ctx = createContext<SiteCtx | null>(null)

/**
 * The logo address, only when it can be nothing but an image location: a web URL, a path (same-site or protocol-relative)
 * or an image data URL. Anything with another scheme (javascript:, data:text/html, ...) is dropped, so an administrator's
 * text never reaches the favicon link or an img element as a script URL.
 */
export function safeLogoUrl(raw: unknown): string {
  const value = String(raw ?? '').trim()
  if (/^(https?:\/\/|\/|data:image\/)/i.test(value)) return value
  // A relative path has no scheme: no ":" before the first "/", "?" or "#".
  if (value && !/^[^/?#]*:/.test(value)) return value
  return ''
}

function normalizeSettings(s?: Partial<SiteSettings> | null): SiteSettings {
  const moreStyle = String(s?.homeMoreStyle ?? '').trim().toLowerCase()
  const rawVersionDisplay = String(s?.versionDisplay ?? '').trim().toLowerCase()
  const legacyShowVersion = (s as Partial<SiteSettings> & { footerShowVersion?: boolean } | null | undefined)?.footerShowVersion
  const versionDisplay = (
    ['hidden', 'footer', 'header'].includes(rawVersionDisplay)
      ? rawVersionDisplay
      : legacyShowVersion === false
        ? 'hidden'
        : 'footer'
  ) as VersionDisplay
  return {
    siteTitle: (s?.siteTitle ?? '').trim(),
    siteLogoUrl: safeLogoUrl(s?.siteLogoUrl),
    homeMoreStyle: (['expand', 'modal', 'popover'].includes(moreStyle) ? moreStyle : 'expand') as HomeMoreStyle,
    footerText: (s?.footerText ?? '').trim(),
    footerShowInfo: s?.footerShowInfo !== false,
    versionDisplay,
    pwaEnabled: s?.pwaEnabled !== false,
    pwaIconUrl: (s?.pwaIconUrl ?? '').trim(),
    marketColors: isMarketColors(s?.marketColors) ? s.marketColors : 'red_up',
    siteEffect: toSiteEffect(s?.siteEffect),
  }
}

/**
 * The public site settings the server embedded in the shell as an inert JSON block
 * (`<script type="application/json" id="rp-bootstrap">`), read synchronously before the first render. Null when the shell
 * carries none (the dev server, a test) or the block is not valid: the defaults stand until /api/site answers.
 */
export function readBootstrap(): SiteSettings | null {
  try {
    const text = document.getElementById('rp-bootstrap')?.textContent
    return text ? normalizeSettings(JSON.parse(text) as Partial<SiteSettings>) : null
  } catch {
    return null
  }
}

function faviconLink(): HTMLLinkElement {
  let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  if (!link) {
    link = document.createElement('link')
    link.rel = 'icon'
    document.head.appendChild(link)
  }
  return link
}

export function SiteProvider({ children }: { children: ReactNode }) {
  const { t, i18n } = useTranslation()
  const loc = useLocation()
  // The server embeds the public site settings in the shell (see readBootstrap), so the first paint is already branded
  // and nothing waits for /api/site. The read below only keeps them current.
  const [settings, setSettings] = useState<SiteSettings>(() => readBootstrap() ?? DEFAULT_SETTINGS)

  const refresh = useCallback(async () => {
    const next = normalizeSettings(await api.get<SiteSettings>('/api/site'))
    // Nothing is swapped unless the settings actually changed (an administrator just edited them): the same values keep
    // the same object, so nothing that shows them renders again.
    setSettings((current) => (JSON.stringify(current) === JSON.stringify(next) ? current : next))
    return next
  }, [])

  useEffect(() => {
    // Load once on mount whatever the tab's visibility — a link opened in a background tab
    // still has to show this portal's title and favicon in the tab strip.
    refresh().catch(() => {})
    const onRestored = () => { void refresh().catch(() => {}) }
    window.addEventListener('rp:connection-restored', onRestored)
    // Then keep the chrome live without a full reload, but only while
    // somebody is looking: the previous plain interval kept asking every minute in a tab left
    // open behind others, for a page nobody could see. Becoming visible refreshes immediately,
    // so an admin's edit still reaches a returning reader at once.
    const stopPoll = startVisiblePoll(
      () =>
        refresh()
          .then(() => {})
          .catch(() => {}),
      60000,
      { skipLeading: true },
    )
    return () => { stopPoll(); window.removeEventListener('rp:connection-restored', onRestored) }
  }, [refresh])

  // Before paint, so a page in mourning never shows in colour first.
  useLayoutEffect(() => applySiteEffect(settings.siteEffect), [settings.siteEffect])

  const title = settings.siteTitle || t('brand')
  const logoUrl = settings.siteLogoUrl

  // The tab shows which page this is, not only which portal. The site name stays as the second
  // half, so a row of tabs is still recognisably one deployment.
  useEffect(() => {
    document.title = pageTitle(routeTitle(loc.pathname, t), title)
  }, [title, loc.pathname, t])

  // The document language, which was hard-coded to zh in index.html. A screen reader picks its
  // pronunciation from this: an English UI announced with Chinese phonetics is unintelligible, and
  // it is the one accessibility property no amount of correct markup can compensate for.
  useEffect(() => {
    if (i18n.language) document.documentElement.lang = i18n.language
  }, [i18n.language])

  useEffect(() => {
    const link = faviconLink()
    if (logoUrl) {
      link.href = logoUrl
      link.removeAttribute('type')
    } else {
      link.href = DEFAULT_FAVICON
      link.type = 'image/svg+xml'
    }
  }, [logoUrl])

  useEffect(() => {
    if (!('serviceWorker' in navigator)) return
    if (settings.pwaEnabled) {
      navigator.serviceWorker
        .register('/sw.js')
        .then(trackSWUpdates)
        .catch(() => {})
    } else {
      clearSWUpdate()
      navigator.serviceWorker.getRegistration('/sw.js').then((reg) => reg?.unregister()).catch(() => {})
    }
  }, [settings.pwaEnabled])

  // A new build no longer takes the page out from under the reader. The service worker installs
  // and waits; the banner reports it beside the /api/version signal, and the user decides when.
  // See lib/swUpdate.ts for why the two answers had to become one.

  const value = useMemo<SiteCtx>(() => ({ settings, title, logoUrl, refresh }), [settings, title, logoUrl, refresh])

  return (
    <Ctx.Provider value={value}>
      <SiteMarketColorsContext.Provider value={settings.marketColors}>
        <SiteEffectContext.Provider value={settings.siteEffect}>{children}</SiteEffectContext.Provider>
      </SiteMarketColorsContext.Provider>
    </Ctx.Provider>
  )
}

export function useSite(): SiteCtx {
  const c = useContext(Ctx)
  if (!c) throw new Error('useSite must be used within SiteProvider')
  return c
}

/**
 * The site context when there is one. For components that also render outside the provider — the
 * announcement row is drawn by isolated tests and previews — and can fall back on their own.
 */
export function useOptionalSite(): SiteCtx | null {
  return useContext(Ctx)
}

export function SiteLogo({
  size = 22,
  color,
  style,
  className,
}: {
  size?: number
  color?: string
  style?: CSSProperties
  className?: string
}) {
  const { logoUrl } = useSite()
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    setFailed(false)
  }, [logoUrl])

  if (logoUrl && !failed) {
    return (
      <img
        src={logoUrl}
        alt=""
        aria-hidden="true"
        className={className}
        onError={() => setFailed(true)}
        style={{
          width: size,
          height: size,
          objectFit: 'contain',
          display: 'inline-block',
          verticalAlign: '-0.15em',
          flexShrink: 0,
          ...style,
        }}
      />
    )
  }

  return <BrandIcon className={className} style={{ color, fontSize: size, flexShrink: 0, ...style }} />
}
