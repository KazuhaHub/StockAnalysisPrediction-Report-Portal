import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ReportActions from './ReportActions'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), patch: vi.fn(), put: vi.fn(), del: vi.fn() }))
const gates = vi.hoisted(() => ({ edit: true, narrow: false }))
vi.mock('../api/client', () => ({ api, errText: String, ApiError: class extends Error {} }))
vi.mock('../auth', () => ({ useAuth: () => ({ admin: false, can: (p: string) => p === 'report_edit' && gates.edit }) }))
vi.mock('../lib/useNarrow', () => ({ useNarrow: () => gates.narrow, NARROW_QUERY: '(max-width: 767px)' }))
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en-US' } }) }))

const report = { title: 'T', date: '2026-12-06', source: '', html: '', md: '' }

function mount(onCompare?: () => void) {
  render(
    <MemoryRouter>
      <ConfigProvider theme={{ token: { motion: false } }}>
        <App>
          <ReportActions reportId={7} report={report} symbol="688489" date="2026-12-06" name="N" onCompare={onCompare} />
        </App>
      </ConfigProvider>
    </MemoryRouter>,
  )
}

beforeEach(() => {
  Object.values(api).forEach((m) => m.mockReset())
  api.get.mockImplementation((url: string) => Promise.resolve(url === '/api/shares/policy' ? { allowed: true, max_days: 30 } : { shares: [] }))
  gates.edit = true
  gates.narrow = false
})

const more = () => screen.getByRole('button', { name: 'common.more' })

describe('the report action bar', () => {
  it('labels Share and Export, shows reading settings as an icon, and keeps Compare and Edit in More', async () => {
    mount(() => {})
    expect((await screen.findByRole('button', { name: /share\.button/ })).textContent).toContain('share.button')
    expect(screen.getByRole('button', { name: /stock\.export/ }).textContent).toContain('stock.export')
    const reader = screen.getByRole('button', { name: 'reader.title' })
    expect(reader.textContent).toBe('')
    expect(reader.getAttribute('title')).toBe('reader.title')
    expect(screen.queryByRole('button', { name: 'compare.button' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'reportEditor.edit' })).toBeNull()
    fireEvent.click(more())
    expect(await screen.findByText('compare.button')).toBeTruthy()
    expect(screen.getByText('reportEditor.edit')).toBeTruthy()
  })

  it('draws its own triggers borderless, and leaves the buttons inside their dialogs alone', async () => {
    mount(() => {})
    const share = await screen.findByRole('button', { name: /share\.button/ })
    for (const b of [share, screen.getByRole('button', { name: /stock\.export/ }), screen.getByRole('button', { name: 'reader.title' }), more()]) {
      expect(b.className).toContain('ant-btn-variant-text')
    }
    fireEvent.click(share)
    const create = await screen.findByRole('button', { name: /share\.create/ })
    expect(create.className).not.toContain('ant-btn-variant-text')
  })

  it('runs Compare from the menu', async () => {
    const onCompare = vi.fn()
    mount(onCompare)
    fireEvent.click(more())
    fireEvent.click(await screen.findByText('compare.button'))
    expect(onCompare).toHaveBeenCalledTimes(1)
  })

  it('hands the report to the editor as ?from, whatever kind it is', async () => {
    // Which of the three edits it becomes is the server's answer (ADR 0026), not the reading page's
    // guess: the page would otherwise need the report's version and whether a hand-written form exists.
    render(
      <MemoryRouter initialEntries={['/stock/x']}>
        <ConfigProvider theme={{ token: { motion: false } }}><App>
          <Routes>
            <Route path="/stock/x" element={<ReportActions reportId={5} report={report} />} />
            <Route path="/report/new" element={<div>editor</div>} />
          </Routes>
        </App></ConfigProvider>
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'common.more' }))
    fireEvent.click(await screen.findByText('reportEditor.edit'))
    expect(await screen.findByText('editor')).toBeTruthy()
  })

  it('has no More button when there is nothing to put in it', async () => {
    gates.edit = false
    mount()
    await screen.findByRole('button', { name: /share\.button/ })
    expect(screen.queryByRole('button', { name: 'common.more' })).toBeNull()
  })

  it('keeps only icons on a phone, each still named', async () => {
    gates.narrow = true
    mount(() => {})
    const share = await screen.findByRole('button', { name: /share\.button/ })
    const exp = screen.getByRole('button', { name: 'stock.export' })
    for (const b of [share, exp]) {
      expect(b.textContent).toBe('')
      expect(b.getAttribute('title')).toBeTruthy()
    }
  })
})

describe('Export without a stock', () => {
  it('offers no day archive when the page has no symbol', async () => {
    render(
      <MemoryRouter><ConfigProvider theme={{ token: { motion: false } }}><App>
        <ReportActions reportId={7} report={report} />
      </App></ConfigProvider></MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('button', { name: /stock\.export/ }))
    await waitFor(() => expect(screen.getByText('stock.exportPdf')).toBeTruthy())
    expect(screen.queryByText('stock.exportDay')).toBeNull()
  })
})
