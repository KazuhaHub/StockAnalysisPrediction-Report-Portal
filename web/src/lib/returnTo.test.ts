import { describe, expect, it } from 'vitest'
import { loginPathFor, nextFromSearch, nextQuery } from './returnTo'

describe('returnTo', () => {
  it('carries the OAuth consent page through a sign-in, and nothing else', () => {
    expect(loginPathFor('/oauth/consent', '?request=abc')).toBe('/login?next=%2Foauth%2Fconsent%3Frequest%3Dabc')
    expect(loginPathFor('/stock/600519', '')).toBe('/login')
    expect(loginPathFor('/', '')).toBe('/login')
  })

  it('reads the next path back, refusing anything that could leave this app', () => {
    expect(nextFromSearch('?next=%2Foauth%2Fconsent%3Frequest%3Dabc')).toBe('/oauth/consent?request=abc')
    for (const bad of ['https://evil.example.com/oauth/x', '//evil.example.com/oauth/x', '/\\evil.example.com', '/account', '', 'oauth/consent']) {
      expect(nextFromSearch(`?next=${encodeURIComponent(bad)}`), bad).toBe('')
    }
    expect(nextFromSearch('')).toBe('')
  })

  it('hands the same path to the identity provider start address', () => {
    expect(nextQuery('?next=%2Foauth%2Fconsent%3Frequest%3Dabc')).toBe('?next=%2Foauth%2Fconsent%3Frequest%3Dabc')
    expect(nextQuery('?local=1')).toBe('')
  })
})
