import { screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// The real entry (main.tsx) for the share link path: it must mount SharedApp alone. App, SiteProvider and
// AuthProvider are replaced by probes, so a mount of any of them, or a request for /api/me or /api/site,
// is visible.
const probes = vi.hoisted(() => ({ app: vi.fn(), site: vi.fn(), auth: vi.fn() }))
vi.mock('./App', () => ({ default: () => { probes.app(); return <div>portal app</div> } }))
vi.mock('./site', () => ({ SiteProvider: ({ children }: { children: React.ReactNode }) => { probes.site(); return <>{children}</> }, useSite: () => ({}), readBootstrap: () => ({ siteEffect: 'mourning' }) }))
vi.mock('./auth', () => ({ AuthProvider: ({ children }: { children: React.ReactNode }) => { probes.auth(); return <>{children}</> }, useAuth: () => ({}) }))

const TOKEN = 'C'.repeat(43)
let fetchMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  vi.resetModules()
  Object.values(probes).forEach((p) => p.mockClear())
  document.body.innerHTML = '<div id="root"></div>'
  sessionStorage.clear()
  fetchMock = vi.fn(() => Promise.resolve(new Response(JSON.stringify({
    title: 'Entry report', symbol: '', name: '', date: '2026-11-20', version_label: '', body: 'Plain body', shared_by: 'Li Wei', expires_at: null, share_id: 7,
  }), { status: 200, headers: { 'Content-Type': 'application/json' } })))
  vi.stubGlobal('fetch', fetchMock)
  if (!window.matchMedia) {
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => undefined, removeEventListener: () => undefined, addListener: () => undefined, removeListener: () => undefined }))
  }
})
afterEach(() => { vi.unstubAllGlobals() })

describe('the entry point for /s', () => {
  it('mounts the shared page alone: no App, no SiteProvider, no AuthProvider, and no /api/me or /api/site', async () => {
    window.history.replaceState(null, '', `/s#${TOKEN}`)
    await import('./main')
    await screen.findByText('Entry report')
    expect(probes.app).not.toHaveBeenCalled()
    expect(probes.site).not.toHaveBeenCalled()
    expect(probes.auth).not.toHaveBeenCalled()
    const urls = fetchMock.mock.calls.map(([u]) => String(u))
    expect(urls).toEqual(['/api/share/open'])
    // The site-wide effect comes from the shell the server sent, not from a request.
    expect(document.documentElement.dataset.siteEffect).toBe('mourning')
    expect(urls.some((u) => /\/api\/(me|site)\b/.test(u))).toBe(false)
  })

  it('still mounts the application for any other path', async () => {
    window.history.replaceState(null, '', '/login')
    await import('./main')
    await screen.findByText('portal app')
    expect(probes.app).toHaveBeenCalled()
  })
})
