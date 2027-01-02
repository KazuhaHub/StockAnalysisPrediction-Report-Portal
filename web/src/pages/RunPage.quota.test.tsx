import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import RunPage from './RunPage'

const block = { limit: 300, used: 300, resets_at: '2026-12-27T00:00:00Z', export_allowed: false }
const RUN = {
  key: 'k', symbol: '000021', name: 'Test Co', date: '2026-09-03', selId: 11,
  tabs: [
    { id: 10, label: 'Trade', rtype: 'Trade', title: 'A', version: 'default' },
    { id: 11, label: 'Decision', rtype: 'Decision', title: 'B', version: 'default' },
  ],
  rep: null,
  read_quota_blocked: block,
}

vi.mock('../auth', () => ({ useAuth: () => ({ user: 'alice', admin: false, can: () => false }) }))
vi.mock('../api/client', () => ({
  api: { get: () => Promise.resolve(RUN) },
  qs: () => '',
  ApiError: class extends Error {},
}))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))
vi.mock('react-router', () => ({
  useParams: () => ({ key: 'k' }),
  useSearchParams: () => [new URLSearchParams(''), vi.fn()],
  useNavigate: () => vi.fn(),
  Link: ({ to, children }: { to: string; children: ReactNode }) => <a href={to}>{children}</a>,
}))
vi.mock('../reader', () => ({ useReaderPrefs: () => ({ fontSize: 15, fontWeight: 400, wide: false }) }))
vi.mock('../components/Markdown', () => ({ default: () => <div>markdown-body</div> }))
vi.mock('../components/ReportActions', () => ({ default: () => <div>report-actions</div> }))
vi.mock('../components/VersionSwitcher', () => ({ default: ({ reportId }: { reportId: number }) => <div>versions:{reportId}</div> }))

describe('RunPage with the reading limit reached', () => {
  it('shows the blocked panel in place of the body and keeps navigation', async () => {
    render(<RunPage />)
    expect(await screen.findByText('readQuota.title')).toBeTruthy()
    expect(screen.queryByText('markdown-body')).toBeNull()
    expect(screen.queryByText('report-actions')).toBeNull()
    expect(screen.getByText('stock.back')).toBeTruthy()
    expect(screen.getByText('Trade')).toBeTruthy()
    expect(screen.getByText('versions:11')).toBeTruthy()
  })
})
