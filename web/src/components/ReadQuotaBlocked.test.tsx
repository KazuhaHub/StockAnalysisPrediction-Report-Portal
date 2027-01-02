import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import ReadQuotaBlocked from './ReadQuotaBlocked'
import { formatReportDateTime } from '../lib/datetime'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: unknown) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

const block = { limit: 300, used: 300, resets_at: '2026-12-27T00:00:00Z', export_allowed: false }

const mount = (allowed: boolean) =>
  render(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<ReadQuotaBlocked block={{ ...block, export_allowed: allowed }} />} />
        <Route path="/exports" element={<div>export page</div>} />
      </Routes>
    </MemoryRouter>,
  )

describe('ReadQuotaBlocked', () => {
  it('says the limit, the local reset time and that opened reports stay available', () => {
    mount(false)
    expect(screen.getByText('readQuota.title')).toBeTruthy()
    expect(screen.getByText(`readQuota.reached:{"limit":300}`)).toBeTruthy()
    expect(screen.getByText(`readQuota.resets:${JSON.stringify({ time: formatReportDateTime(block.resets_at) })}`)).toBeTruthy()
    expect(screen.getByText('readQuota.stillOpen')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'readQuota.export' })).toBeNull()
  })

  it('says a request is too large when the limit itself is not reached', () => {
    render(
      <MemoryRouter>
        <ReadQuotaBlocked block={{ ...block, used: 290, needed: 20 }} />
      </MemoryRouter>,
    )
    expect(screen.getByText('readQuota.titleTooMany')).toBeTruthy()
    expect(screen.getByText(`readQuota.tooMany:{"needed":20,"remaining":10,"limit":300}`)).toBeTruthy()
    expect(screen.queryByText('readQuota.title')).toBeNull()
  })

  it('offers the export page only when the unit allows export', async () => {
    mount(true)
    await userEvent.click(screen.getByRole('button', { name: 'readQuota.export' }))
    expect(screen.getByText('export page')).toBeTruthy()
  })
})
