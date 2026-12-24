import { createContext, useContext } from 'react'

// Site-wide effects: presets an administrator switches on for everyone (Site settings), never tied to a
// date and never a personal choice. To add one: a name here and in siteEffects (internal/app/apiui.go),
// its label and hint in the locales, and its drawing: a CSS rule on `data-site-effect`, or a component
// that asks useSiteEffect.
export const SITE_EFFECTS = ['none', 'christmas', 'mourning'] as const
export type SiteEffect = (typeof SITE_EFFECTS)[number]

/** Anything unknown, such as a preset from a newer release, reads as no effect. */
export function toSiteEffect(v: unknown): SiteEffect {
  return SITE_EFFECTS.find((e) => e === v) ?? 'none'
}

/** Marks the document, for the effects that are plain CSS over the whole page. */
export function applySiteEffect(effect: SiteEffect): void {
  const el = document.documentElement
  if (effect === 'none') delete el.dataset.siteEffect
  else el.dataset.siteEffect = effect
}

export const SiteEffectContext = createContext<SiteEffect>('none')

export function useSiteEffect(): SiteEffect {
  return useContext(SiteEffectContext)
}
