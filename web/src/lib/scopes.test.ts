import i18next from 'i18next'
import { describe, expect, it } from 'vitest'
import type { Translate } from './translate'
import { accountLimits, clampGrid, expandScopes, gridFromScopes, legacyScopes, machineLimits, scopeSentence, scopeTagText, scopeWords, scopesFromGrid, sameScopes, type ScopeResource } from './scopes'

const res = (name: string, over: Partial<ScopeResource> = {}): ScopeResource => ({
  name, levels: ['read', 'write'], machine: 'write', account: 'write', app: 'write', needs_run: false, needs_recurring: false, ...over,
})
const RESOURCES: ScopeResource[] = [
  res('reports'), res('tracking'), res('predictions', { levels: ['read'], machine: 'read', account: 'read', app: 'read' }),
  res('runs', { machine: '', needs_run: true }), res('schedules', { machine: '', needs_run: true, needs_recurring: true }),
  res('notifications', { levels: ['write'], machine: '', account: '' }), res('extensions', { machine: '', account: '' }),
]

describe('scope grid helpers', () => {
  it('reads a stored list as the highest level per resource, whatever order or redundancy it comes in', () => {
    expect(gridFromScopes(['reports:read', 'reports:write', 'tracking:read'])).toEqual({ reports: 'write', tracking: 'read' })
    expect(gridFromScopes(null)).toEqual({})
  })
  it('writes the canonical list: highest level per resource, in registry order, nothing for none', () => {
    expect(scopesFromGrid({ tracking: 'read', reports: 'write', runs: 'none' })).toEqual(['reports:write', 'tracking:read'])
  })
  it('expands write to include read', () => {
    expect(expandScopes(['reports:write', 'tracking:read'])).toEqual(['reports:read', 'reports:write', 'tracking:read'])
  })
  it('compares grants regardless of order and redundancy', () => {
    expect(sameScopes(['reports:write'], ['reports:write', 'reports:read'])).toBe(true)
    expect(sameScopes(['reports:write'], ['reports:read'])).toBe(false)
  })
  it('maps a legacy machine scope to the grants of ADR 0054', () => {
    expect(legacyScopes('query')).toEqual(['reports:read', 'tracking:read', 'predictions:read'])
    expect(legacyScopes('ingest')).toEqual(['reports:write', 'tracking:write'])
    expect(legacyScopes('all')).toEqual(['reports:write', 'tracking:write', 'predictions:read'])
    expect(legacyScopes('notify:svc')).toEqual([])
  })
  it('limits a machine token to what machines may hold', () => {
    const l = machineLimits(RESOURCES)
    expect(l.reports).toEqual({ max: 'write' })
    expect(l.predictions).toEqual({ max: 'read' })
    expect(l.runs).toEqual({ max: 'none', reason: 'machine' })
  })
  it('limits an account token to what the account can grant now, and to read at the read level', () => {
    const grantable = ['reports:read', 'reports:write', 'predictions:read', 'runs:read']
    const l = accountLimits(RESOURCES, grantable, 'account')
    expect(l.reports).toEqual({ max: 'write' })
    expect(l.tracking).toEqual({ max: 'none', reason: 'account' })
    expect(l.runs).toEqual({ max: 'read', reason: 'account' })
    expect(accountLimits(RESOURCES, grantable, 'read').reports).toEqual({ max: 'read', reason: 'level' })
  })
  it('clamps a grid to its limits', () => {
    const l = machineLimits(RESOURCES)
    expect(clampGrid({ reports: 'write', runs: 'read', predictions: 'write' }, l)).toEqual({ reports: 'write', predictions: 'read' })
  })
})

describe('scope words in the real locales', () => {
  const ALL = ['reports:read', 'reports:write', 'tracking:read', 'tracking:write', 'predictions:read', 'runs:read', 'runs:write', 'schedules:read', 'schedules:write', 'notifications:write', 'extensions:read', 'extensions:write']
  for (const lang of ['zh-CN', 'zh-TW', 'en-US']) {
    it(`${lang} has a sentence, a name and a tag word for every scope, none read as a namespace`, async () => {
      const i18n = i18next.createInstance()
      await i18n.init({ lng: lang, resources: { [lang]: { translation: (await import(`../locales/${lang}.json`)).default } }, interpolation: { escapeValue: false } })
      const t = i18n.t.bind(i18n) as unknown as Translate
      for (const scope of ALL) {
        const [name, level] = scope.split(':')
        expect(scopeSentence(t, scope)).not.toMatch(/^(scopes\.|read$|write$)/)
        expect(scopeSentence(t, scope).length).toBeGreaterThan(3)
        expect(scopeTagText(t, name, level as 'read' | 'write')).not.toContain('scopes.')
        expect(scopeWords(t, scope)).not.toContain('scopes.')
        expect(t(`scopes.resourceHint.${name}`)).not.toBe(`scopes.resourceHint.${name}`)
      }
    })
  }
})
