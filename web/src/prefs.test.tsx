import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import i18n from './i18n'
import userEvent from '@testing-library/user-event'
import { PrefsProvider, usePrefs, type ThemeMode } from './prefs'
import { syncAccountPreferences } from './lib/accountPrefs'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('./api/client', () => ({ api: apiMock }))

// A controllable system preference: `matches` is what the OS says, and `flip` fires the change event
// the provider listens for.
let systemDark = false
let listeners: Array<() => void> = []
const realMatchMedia = window.matchMedia

function flipSystem(dark: boolean) {
  systemDark = dark
  listeners.forEach((l) => l())
}

beforeEach(() => {
  systemDark = false
  listeners = []
  window.localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
  document.documentElement.style.colorScheme = ''
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      get matches() {
        return query.includes('dark') ? systemDark : false
      },
      media: query,
      onchange: null,
      addEventListener: (_: string, l: () => void) => listeners.push(l),
      removeEventListener: (_: string, l: () => void) => {
        listeners = listeners.filter((x) => x !== l)
      },
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  })
})

afterEach(() => {
  cleanup()
  Object.defineProperty(window, 'matchMedia', { configurable: true, value: realMatchMedia })
})

function Switch() {
  const { setMode } = usePrefs()
  return (
    <>
      {(['light', 'dark', 'auto'] as ThemeMode[]).map((m) => (
        <button key={m} onClick={() => setMode(m)}>
          {m}
        </button>
      ))}
    </>
  )
}

const root = () => document.documentElement

describe('the effective theme drives native colour scheme', () => {
  it('follows the system while the mode is auto', async () => {
    render(<PrefsProvider><Switch /></PrefsProvider>)
    expect(root().style.colorScheme).toBe('light')
    expect(root().dataset.theme).toBe('light')
    act(() => flipSystem(true))
    expect(root().style.colorScheme).toBe('dark')
    expect(root().dataset.theme).toBe('dark')
  })

  it('keeps native controls light when the reader chose light on a dark system', async () => {
    systemDark = true
    render(<PrefsProvider><Switch /></PrefsProvider>)
    expect(root().style.colorScheme).toBe('dark')
    await userEvent.click(screen.getByText('light'))
    expect(root().style.colorScheme).toBe('light')
    expect(root().dataset.theme).toBe('light')
    act(() => flipSystem(false))
    act(() => flipSystem(true))
    expect(root().style.colorScheme).toBe('light')
  })

  it('applies a stored dark choice on first render', () => {
    window.localStorage.setItem('rp_theme', 'dark')
    render(<PrefsProvider><Switch /></PrefsProvider>)
    expect(root().style.colorScheme).toBe('dark')
    expect(root().dataset.theme).toBe('dark')
  })
})

function MarketProbe() {
  const p = usePrefs()
  return (
    <div>
      <span data-testid="market">{p.marketColors}</span>
      <button onClick={() => p.setMarketColors('green_up')}>green</button>
      <button onClick={() => p.setMarketColors('site')}>site</button>
    </div>
  )
}

describe('price colour preference', () => {
  it('follows the site until the reader chooses, and remembers the choice in this browser', async () => {
    const user = userEvent.setup()
    const { unmount } = render(<PrefsProvider><MarketProbe /></PrefsProvider>)
    expect(screen.getByTestId('market').textContent).toBe('site')
    await user.click(screen.getByRole('button', { name: 'green' }))
    expect(screen.getByTestId('market').textContent).toBe('green_up')
    expect(window.localStorage.getItem('rp_market_colors')).toBe('green_up')
    unmount()

    render(<PrefsProvider><MarketProbe /></PrefsProvider>)
    expect(screen.getByTestId('market').textContent).toBe('green_up')
    await user.click(screen.getByRole('button', { name: 'site' }))
    expect(window.localStorage.getItem('rp_market_colors')).toBe('site')
  })

  it('ignores a stored value it does not know', () => {
    window.localStorage.setItem('rp_market_colors', 'purple_up')
    render(<PrefsProvider><MarketProbe /></PrefsProvider>)
    expect(screen.getByTestId('market').textContent).toBe('site')
  })
})

describe('preferences that follow the account', () => {
  afterEach(() => syncAccountPreferences(''))

  it('takes the account\'s theme and price colours after sign-in, and sends the reader\'s changes', async () => {
    const user = userEvent.setup()
    apiMock.patch.mockReset().mockResolvedValue({ preferences: {} })
    apiMock.get.mockReset().mockResolvedValue({ preferences: { theme: 'dark', market_colors: 'green_up' } })
    window.localStorage.clear()
    render(<PrefsProvider><MarketProbe /><Switch /></PrefsProvider>)
    expect(screen.getByTestId('market').textContent).toBe('site')
    await act(async () => { await syncAccountPreferences('alice') })
    expect(screen.getByTestId('market').textContent).toBe('green_up')
    expect(root().dataset.theme).toBe('dark')
    expect(window.localStorage.getItem('rp_theme')).toBe('dark')
    expect(window.localStorage.getItem('rp_market_colors')).toBe('green_up')
    expect(apiMock.patch).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'site' }))
    expect(apiMock.patch).toHaveBeenCalledWith('/api/me/preferences', { market_colors: null })
  })
})

describe('a language that settles after the reader changed', () => {
  afterEach(() => syncAccountPreferences(''))

  it('is not saved into the next account', async () => {
    apiMock.patch.mockReset().mockResolvedValue({ preferences: {} })
    apiMock.get.mockReset().mockResolvedValueOnce({ preferences: { lang: 'zh-TW' } }).mockResolvedValue({ preferences: {} })
    window.localStorage.clear()
    render(<PrefsProvider><Switch /></PrefsProvider>)
    await act(async () => { await syncAccountPreferences('alice') })
    // alice signs out and bob signs in before alice's language bundle has loaded.
    await act(async () => { await syncAccountPreferences('bob') })
    await waitFor(() => expect(i18n.language).toBe('zh-TW'), { timeout: 5000 })
    expect(apiMock.patch).not.toHaveBeenCalled()
  })
})

describe('resetting the display preferences', () => {
  afterEach(() => syncAccountPreferences(''))

  it('makes the account forget them, rather than storing the defaults', async () => {
    apiMock.patch.mockReset().mockResolvedValue({ preferences: {} })
    apiMock.get.mockReset().mockResolvedValue({ preferences: { theme: 'dark', market_colors: 'green_up', lang: 'zh-CN' } })
    window.localStorage.clear()
    let reset!: () => void
    function Grab() {
      reset = usePrefs().resetDisplay
      return null
    }
    render(<PrefsProvider><Grab /></PrefsProvider>)
    await act(async () => { await syncAccountPreferences('alice') })
    await act(async () => { reset() })
    await waitFor(() => {
      const sent = Object.assign({}, ...apiMock.patch.mock.calls.map((c) => c[1]))
      expect(sent).toEqual({ theme: null, lang: null, market_colors: null })
    })
    expect(root().dataset.theme).toBe('light') // the system is light in these tests
  })
})
