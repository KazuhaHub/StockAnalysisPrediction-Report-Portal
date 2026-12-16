import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import { EntryIcon } from './linkIcons'
import type { AppDisplayView } from '../lib/appDisplayV2'

const glyph = (el: HTMLElement) => el.querySelector('[role="img"]')?.getAttribute('aria-label') ?? el.querySelector('img')?.getAttribute('src')
const shown = (props: Parameters<typeof EntryIcon>[0]) => glyph(render(<EntryIcon {...props} />).container)

const INSTALL = '11111111-1111-4111-8111-111111111111'
const display = (icon: AppDisplayView['icon'], sha?: string): AppDisplayView => ({ icon, ...(sha ? { icon_sha256: sha } : {}), texts: [] })

describe('EntryIcon', () => {
  it('shows a chosen icon whatever the entry points at', () => {
    expect(shown({ icon: 'github', url: 'https://example.com' })).toBe('github')
    expect(shown({ icon: 'rocket', url: 'rp:apps:builtin:batch' })).toBe('rocket')
  })

  it('a plain link without a chosen icon keeps the link glyph', () => {
    expect(shown({ url: 'https://example.com' })).toBe('link')
    expect(shown({ icon: '', url: 'https://example.com' })).toBe('link')
  })

  it('a shortcut without a chosen icon follows what it opens', () => {
    expect(shown({ url: 'rp:run-analysis' })).toBe('play-circle')
    expect(shown({ url: 'rp:run-analysis:7' })).toBe('play-circle')
    expect(shown({ url: 'rp:queue' })).toBe('unordered-list')
    expect(shown({ url: 'rp:chat:3' })).toBe('message')
    expect(shown({ url: 'rp:apps' })).toBe('appstore')
    expect(shown({ url: 'rp:apps:builtin:recurring' })).toBe('clock-circle')
  })

  it('an entry pinned to an installed app follows that app’s own icon', () => {
    const key = `platform:${INSTALL}`
    expect(shown({ url: `rp:apps:${key}`, displays: { [key]: display('calendar') } })).toBe('calendar')
    const sha = 'a'.repeat(64)
    expect(shown({ url: `rp:apps:${key}`, displays: { [key]: display('calendar', sha) } })).toBe(`/api/app-platform/icons/${sha}.png`)
    // Its display not (yet) known: the apps glyph, never the link glyph.
    expect(shown({ url: `rp:apps:${key}` })).toBe('appstore')
  })

  it('an unknown stored icon name falls back to following, not to the link glyph', () => {
    expect(shown({ icon: 'does-not-exist', url: 'rp:queue' })).toBe('unordered-list')
  })
})
