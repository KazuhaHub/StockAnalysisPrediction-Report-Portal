import { describe, expect, it, beforeEach, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { PrefsProvider } from '../prefs'
import MarketColorsPicker from './MarketColorsPicker'

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({ t: (k: string, o?: Record<string, string>) => (o?.site ? `${k}(${o.site})` : k) }),
}))

describe('MarketColorsPicker', () => {
  beforeEach(() => localStorage.clear())

  it('offers follow-the-site, red up and green up, and keeps the choice', async () => {
    const user = userEvent.setup()
    render(<PrefsProvider><MarketColorsPicker /></PrefsProvider>)
    expect(screen.getByText('marketColors.title')).toBeTruthy()
    // With no site provider the site default is red_up, and the follow option says so.
    expect(screen.getByRole('combobox')).toBeTruthy()
    expect(screen.getByText('marketColors.site(marketColors.short.red_up)')).toBeTruthy()

    await user.click(screen.getByRole('combobox'))
    await user.click(await screen.findByText('marketColors.green_up'))
    expect(localStorage.getItem('rp_market_colors')).toBe('green_up')
  })
})
