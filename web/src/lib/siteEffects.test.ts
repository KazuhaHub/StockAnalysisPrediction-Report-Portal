import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { SITE_EFFECTS, applySiteEffect, toSiteEffect } from './siteEffects'

const src = join(__dirname, '..')

describe('site effects', () => {
  afterEach(() => applySiteEffect('none'))

  it('reads an unknown or missing preset as none', () => {
    expect(toSiteEffect('mourning')).toBe('mourning')
    for (const v of [undefined, null, '', 'fireworks', 1]) expect(toSiteEffect(v)).toBe('none')
  })

  it('marks the document while an effect is on and leaves no mark after', () => {
    applySiteEffect('mourning')
    expect(document.documentElement.dataset.siteEffect).toBe('mourning')
    applySiteEffect('none')
    expect(document.documentElement.hasAttribute('data-site-effect')).toBe(false)
  })

  it('offers exactly the presets the server accepts', () => {
    const go = readFileSync(join(src, '../../internal/app/apiui.go'), 'utf8')
    const list = go.match(/var siteEffects = \[\]string\{siteEffectNone, ([^}]*)\}/)?.[1] ?? ''
    expect(['none', ...[...list.matchAll(/"(\w+)"/g)].map((m) => m[1])]).toEqual([...SITE_EFFECTS])
  })

  // On the root element: a filter on anything below it would re-anchor the page's fixed elements.
  it('drains the colour from the whole page, on the root element, for mourning', () => {
    const css = readFileSync(join(src, 'index.css'), 'utf8')
    expect(css).toMatch(/:root\[data-site-effect='mourning'\]\s*\{\s*filter:\s*grayscale\(1\)/)
  })
})
