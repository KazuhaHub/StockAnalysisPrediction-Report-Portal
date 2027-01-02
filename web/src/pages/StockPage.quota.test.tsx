import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import StockPage from './StockPage'
import { readPrefetched } from '../lib/prefetch'

const STOCK = vi.hoisted(() => ({
  symbol: '001238', market: 'sz', name: 'Test Co', selDate: '2026-07-07', selKind: 'Research', selId: 1,
  kinds: ['Research', 'Trading'], subtabs: [], timeline: [], rep: null,
  read_quota_blocked: { limit: 300, used: 300, resets_at: '2026-12-27T00:00:00Z', export_allowed: true },
}))
vi.mock('../appAccess', async (orig) => ({
  ...(await orig<typeof import('../appAccess')>()),
  useAppAccess: () => ({ ready: true, isOpen: () => false }),
}))
vi.mock('../auth', () => ({ useAuth: () => ({ user: 'alice', admin: false, can: () => false }) }))
vi.mock('../api/client', () => ({
  api: { get: (url: string) => (String(url).startsWith('/api/quote/') ? new Promise(() => {}) : Promise.resolve(STOCK)) },
  qs: () => '',
  ApiError: class extends Error {},
}))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))
vi.mock('react-router', () => ({
  useParams: () => ({ symbol: '001238' }),
  useSearchParams: () => [new URLSearchParams(''), vi.fn()],
  useNavigate: () => vi.fn(),
  Link: ({ to, children }: { to: string; children: ReactNode }) => <a href={to}>{children}</a>,
}))
vi.mock('../reader', () => ({ useReaderPrefs: () => ({ fontSize: 15, fontWeight: 400, wide: false }) }))
vi.mock('../components/Markdown', () => ({ default: () => <div>markdown-body</div> }))
vi.mock('../components/ReportActions', () => ({ default: () => <div>report-actions</div> }))
vi.mock('../components/FavoriteButton', () => ({ FavoriteButton: () => null }))

describe('StockPage with the reading limit reached', () => {
  it('shows the blocked panel, keeps the timeline, and caches nothing', async () => {
    render(<StockPage />)
    expect(await screen.findByText('readQuota.title')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'readQuota.export' })).toBeTruthy()
    expect(screen.queryByText('markdown-body')).toBeNull()
    expect(screen.queryByText('report-actions')).toBeNull()
    expect(screen.getAllByText('stock.timeline').length).toBeGreaterThan(0)
    expect(readPrefetched('/api/stock/001238', 60_000)).toBeUndefined()
  })
})
