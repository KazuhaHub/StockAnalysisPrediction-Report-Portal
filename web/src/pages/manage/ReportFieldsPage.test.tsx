import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary from './AdminDraftBoundary'
import ReportFieldsPage from './ReportFieldsPage'

const h = vi.hoisted(() => {
  class FakeApiError extends Error {
    status: number
    code?: string
    data?: unknown
    constructor(status: number, message: string, code?: string, data?: unknown) {
      super(message)
      this.status = status
      this.code = code
      this.data = data
    }
  }
  return { api: { get: vi.fn(), post: vi.fn() }, FakeApiError, notifyError: vi.fn() }
})
vi.mock('../../api/client', () => ({ api: h.api, errText: (e: Error) => e.message, ApiError: h.FakeApiError }))
vi.mock('../../lib/notify', () => ({ notifyError: h.notifyError }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o ? `${key} ${Object.values(o).join(' ')}` : key) }),
}))

const stored = {
  revision: 3,
  fields: [
    { key: 'expected_price', label: '', type: 'price', rtypes: ['Decision'], source: 'system', internalOnly: false },
    { key: 'rating', label: 'Rating', type: 'enum', rtypes: ['Decision'], source: 'extract', internalOnly: false, enumValues: [{ v: 'Buy', tone: 'up' }], rule: { kind: 'label', section: 'Summary', contains: 'Rating' } },
  ],
  rtypes: ['Decision', 'Research'],
  coverage: { rating: { hits: 18, total: 20 } },
  usedBy: { rating: ['Rating line'] },
  reextract: {},
}

function mount() {
  const router = createMemoryRouter(
    [{ path: '*', element: <ConfigProvider theme={{ token: { motion: false } }}><App><AdminDraftBoundary><ReportFieldsPage /></AdminDraftBoundary></App></ConfigProvider> }],
    { initialEntries: ['/manage/fields'] },
  )
  render(<RouterProvider router={router} />)
}

const openField = async (name: string) => fireEvent.click(await screen.findByRole('button', { name: new RegExp(`common.edit ${name}`) }))

beforeEach(() => {
  h.api.get.mockReset().mockImplementation(async () => structuredClone(stored))
  h.api.post.mockReset().mockResolvedValue({ ok: true, revision: 4 })
  h.notifyError.mockReset()
})

describe('the report fields console', () => {
  it('lists the system fields first and the administrator-defined ones', async () => {
    mount()
    expect(await screen.findByText('reportFields.system.expected_price')).toBeTruthy()
    expect(screen.getByText('Rating')).toBeTruthy()
    expect(screen.getByText('Rating line')).toBeTruthy()
    expect(screen.getByText('18 / 20')).toBeTruthy()
  })

  it('cannot delete a system field and fixes its key and type', async () => {
    mount()
    await openField('reportFields.system.expected_price')
    expect(screen.queryByRole('button', { name: /common.delete reportFields.system.expected_price/ })).toBeNull()
    expect((await screen.findByLabelText('reportFields.key') as HTMLInputElement).disabled).toBe(true)
    const type = screen.getByLabelText('reportFields.type')
    expect(type.closest('.ant-select')?.className).toContain('ant-select-disabled')
    // The label placeholder is the translated system name.
    expect((screen.getByLabelText('reportFields.label') as HTMLInputElement).placeholder).toBe('reportFields.system.expected_price')
  })

  it('validates the key of a new field', async () => {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: /reportFields.add/ }))
    const key = await screen.findByLabelText('reportFields.key')
    fireEvent.change(key, { target: { value: 'live' } })
    expect((await screen.findAllByText('reportFields.keyError.reserved')).length).toBeGreaterThan(0)
    fireEvent.change(key, { target: { value: 'Bad Key' } })
    expect((await screen.findAllByText('reportFields.keyError.format')).length).toBeGreaterThan(0)
    fireEvent.change(key, { target: { value: 'rating' } })
    expect((await screen.findAllByText('reportFields.keyError.taken')).length).toBeGreaterThan(0)
    expect((screen.getByRole('button', { name: 'reportFields.apply' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('posts the drawer field to the dry run and shows hits and a miss reason', async () => {
    h.api.post.mockResolvedValue({
      hits: 1,
      total: 2,
      rows: [
        { id: 1, symbol: '600000', name: 'Alpha', title: 'a', date: '2026-12-15', ok: true, value: 'Buy', at: 'Summary:3', line: 'Rating: Buy (kept)' },
        { id: 2, symbol: '600001', name: 'Beta', title: 'b', date: '2026-12-14', ok: false, miss: 'no_line' },
      ],
    })
    mount()
    await openField('Rating')
    fireEvent.click(await screen.findByRole('tab', { name: 'reportFields.tab.dry' }))
    fireEvent.click(await screen.findByRole('button', { name: /reportFields.dry.run/ }))
    await waitFor(() => expect(h.api.post).toHaveBeenCalledTimes(1))
    const [url, body] = h.api.post.mock.calls[0]
    expect(url).toBe('/api/admin/report-fields/dry-run')
    expect(body.key).toBe('rating')
    expect(body.source).toBe('extract')
    expect(body.rule).toEqual({ kind: 'label', section: 'Summary', contains: 'Rating' })
    expect((await screen.findByTestId('dry-summary')).textContent).toBe('reportFields.dry.summary 1 2')
    expect(screen.getByText('reportFields.miss.no_line')).toBeTruthy()
    // The matched value is highlighted inside its line.
    expect(document.querySelector('mark')?.textContent).toBe('Buy')
  })

  it('saves the whole dictionary with the revision it was read at', async () => {
    mount()
    await openField('Rating')
    fireEvent.change(await screen.findByLabelText('reportFields.label'), { target: { value: 'Analyst rating' } })
    fireEvent.click(screen.getByRole('button', { name: 'reportFields.apply' }))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(h.api.post).toHaveBeenCalledTimes(1))
    const [url, body] = h.api.post.mock.calls[0]
    expect(url).toBe('/api/admin/report-fields')
    expect(body.revision).toBe(3)
    expect(body.fields.map((f: { key: string }) => f.key)).toEqual(['expected_price', 'rating'])
    expect(body.fields[1].label).toBe('Analyst rating')
  })

  it('names the card item that still reads a field when the save is refused', async () => {
    h.api.post.mockRejectedValue(new h.FakeApiError(409, 'in use', 'field_in_use', { item: 'Upside' }))
    mount()
    await openField('Rating')
    fireEvent.change(await screen.findByLabelText('reportFields.label'), { target: { value: 'R' } })
    fireEvent.click(screen.getByRole('button', { name: 'reportFields.apply' }))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(h.notifyError).toHaveBeenCalledWith('reportFields.inUse Upside'))
  })

  it('offers to re-extract after a rule changed', async () => {
    mount()
    await openField('Rating')
    fireEvent.click(await screen.findByRole('tab', { name: 'reportFields.tab.source' }))
    fireEvent.change(await screen.findByLabelText('reportFields.rule.contains'), { target: { value: 'Verdict' } })
    fireEvent.click(screen.getByRole('button', { name: 'reportFields.apply' }))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    const offer = await screen.findByRole('button', { name: /reportFields.reextract.button/ })
    h.api.post.mockClear()
    fireEvent.click(offer)
    await waitFor(() => expect(h.api.post).toHaveBeenCalledWith('/api/admin/report-fields/rating/reextract', {}))
    expect(within(document.body).queryByRole('button', { name: /reportFields.reextract.button/ })).toBeNull()
  })
})
