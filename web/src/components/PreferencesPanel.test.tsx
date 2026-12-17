import { describe, expect, it, beforeEach, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { PrefsProvider } from '../prefs'
import { getReaderPrefs, setReaderPrefs, FONT_DEFAULT } from '../reader'
import PreferencesPanel from './PreferencesPanel'

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({ t: (k: string, o?: Record<string, string>) => (o?.site ? `${k}(${o.site})` : k) }),
}))

const renderPanel = () => render(<PrefsProvider><PreferencesPanel /></PrefsProvider>)

describe('PreferencesPanel', () => {
  beforeEach(() => {
    localStorage.clear()
    setReaderPrefs({ fontSize: FONT_DEFAULT, fontWeight: 400, wide: false })
  })

  it('gathers theme, language, price colours and reading settings in one place', () => {
    renderPanel()
    for (const label of ['nav.theme', 'nav.language', 'marketColors.title', 'reader.fontSize', 'reader.fontWeight', 'reader.wide']) {
      expect(screen.getByText(label)).toBeTruthy()
    }
    // Says where the choices are kept, so a reader knows they follow the account.
    expect(screen.getByText('prefs.followsAccount')).toBeTruthy()
  })

  it('changes the theme and the price colours through the same preferences as everywhere else', async () => {
    const user = userEvent.setup()
    renderPanel()
    await user.click(screen.getByText('theme.dark'))
    expect(localStorage.getItem('rp_theme')).toBe('dark')

    const colours = screen.getByRole('radiogroup', { name: 'marketColors.title' })
    expect(within(colours).getByText('marketColors.site(marketColors.short.red_up)')).toBeTruthy()
    await user.click(within(colours).getByText('marketColors.green_up'))
    expect(localStorage.getItem('rp_market_colors')).toBe('green_up')
  })

  it('changes the reading settings', async () => {
    const user = userEvent.setup()
    renderPanel()
    await user.click(screen.getByText('reader.weightBold'))
    expect(getReaderPrefs().fontWeight).toBe(600)
    await user.click(screen.getByRole('switch', { name: 'reader.wide' }))
    expect(getReaderPrefs().wide).toBe(true)
  })
})

describe('PreferencesPanel icons and reset', () => {
  beforeEach(() => {
    localStorage.clear()
    setReaderPrefs({ fontSize: FONT_DEFAULT, fontWeight: 400, wide: false })
  })

  it('shows an icon on each theme choice, like the account panel', () => {
    renderPanel()
    for (const label of ['theme.light', 'theme.dark', 'theme.auto']) {
      const option = screen.getByText(label).closest('.ant-segmented-item') as HTMLElement
      expect(option.querySelector('svg')).toBeTruthy()
    }
  })

  it('puts the display settings back to their defaults', async () => {
    const user = userEvent.setup()
    renderPanel()
    await user.click(screen.getByText('theme.dark'))
    await user.click(screen.getByText('marketColors.green_up'))
    expect(localStorage.getItem('rp_theme')).toBe('dark')

    await user.click(screen.getByRole('button', { name: 'prefs.resetDisplay' }))
    // Defaults are "nothing saved": the theme follows the system and the colours follow the site.
    expect(localStorage.getItem('rp_theme')).toBeNull()
    expect(localStorage.getItem('rp_market_colors')).toBeNull()
    expect(screen.getByRole('radio', { name: /marketColors.site/ })).toHaveProperty('checked', true)
    const auto = screen.getByText('theme.auto').closest('.ant-segmented-item') as HTMLElement
    expect(auto.className).toContain('ant-segmented-item-selected')
  })

  it('puts the reading settings back to their defaults', async () => {
    const user = userEvent.setup()
    setReaderPrefs({ fontSize: 21, fontWeight: 600, wide: true })
    renderPanel()
    await user.click(screen.getByRole('button', { name: 'reader.reset' }))
    expect(getReaderPrefs()).toEqual({ fontSize: FONT_DEFAULT, fontWeight: 400, wide: false })
    expect(localStorage.getItem('rp_read_fs')).toBeNull()
  })
})
