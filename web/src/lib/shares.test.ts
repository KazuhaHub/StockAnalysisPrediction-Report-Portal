import { describe, expect, it } from 'vitest'
import { daysFromNow, defaultLifetime, generatePasscode, lifetimePresets, passcodeValid, shareUrl } from './shares'

describe('lifetimePresets', () => {
  it('offers never only when there is no limit', () => {
    expect(lifetimePresets(-1)).toEqual({ days: [1, 7, 30, 90], never: true })
    for (const max of [1, 7, 30, 90, 3650]) expect(lifetimePresets(max).never).toBe(false)
  })
  it('caps the presets at the maximum and keeps the maximum itself on the list', () => {
    expect(lifetimePresets(30).days).toEqual([1, 7, 30])
    expect(lifetimePresets(14).days).toEqual([1, 7, 14])
    expect(lifetimePresets(1).days).toEqual([1])
    expect(lifetimePresets(365).days).toEqual([1, 7, 30, 90])
  })
  it('opens on seven days where allowed, else the longest allowed', () => {
    expect(defaultLifetime(-1)).toBe(7)
    expect(defaultLifetime(30)).toBe(7)
    expect(defaultLifetime(3)).toBe(3)
  })
})

describe('passcodes', () => {
  it('generates ten unambiguous characters that satisfy the server bounds', () => {
    const seen = new Set<string>()
    for (let i = 0; i < 50; i++) {
      const code = generatePasscode()
      expect(code).toHaveLength(10)
      expect(code).not.toMatch(/[01OIl]/)
      expect(passcodeValid(code)).toBe(true)
      seen.add(code)
    }
    expect(seen.size).toBe(50)
  })
  it('bounds the passcode in bytes, not characters', () => {
    expect(passcodeValid('12345')).toBe(false)
    expect(passcodeValid('123456')).toBe(true)
    expect(passcodeValid('a'.repeat(72))).toBe(true)
    expect(passcodeValid('a'.repeat(73))).toBe(false)
    // 25 three-byte characters are 75 bytes.
    expect(passcodeValid('\u53e3'.repeat(25))).toBe(false)
    expect(passcodeValid('\u53e3'.repeat(24))).toBe(true)
  })
})

describe('shareUrl', () => {
  it('carries the token in the fragment, never in the path or query', () => {
    expect(shareUrl('abc', 'https://portal.example')).toBe('https://portal.example/s#abc')
  })
})

describe('daysFromNow', () => {
  it('rounds up', () => {
    const now = Date.parse('2026-01-01T00:00:00Z')
    expect(daysFromNow('2026-01-02T00:00:01Z', now)).toBe(2)
    expect(daysFromNow('2026-01-02T00:00:00Z', now)).toBe(1)
  })
})
