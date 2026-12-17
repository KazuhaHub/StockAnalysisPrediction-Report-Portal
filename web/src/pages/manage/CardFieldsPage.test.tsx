import { App, ConfigProvider } from 'antd'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminDraftBoundary from './AdminDraftBoundary'
import CardFieldsPage from './CardFieldsPage'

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
vi.mock('../../lib/useHomeQuotes', () => ({ useHomeQuoteBatch: () => ({ quotes: new Map(), answered: true }) }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, o?: Record<string, unknown>) => (o ? `${key} ${Object.values(o).join(' ')}` : key) }),
}))

const hide = { afterHorizon: true }
const keys = [
  { key: 'expected_price', label: '', type: 'price', source: 'system', rtypes: ['Decision'], internalOnly: false },
  { key: 'report_price', label: '', type: 'price', source: 'system', rtypes: ['Decision'], internalOnly: false },
  { key: 'target', label: 'Target', type: 'price', source: 'ingest', rtypes: ['Decision'], internalOnly: false },
  { key: 'rating', label: 'Rating', type: 'enum', source: 'extract', rtypes: ['Decision'], internalOnly: false, enumValues: [{ v: 'Buy', tone: 'up' }] },
]
const stored = {
  layout: {
    revision: 5,
    maxVisible: 4,
    phoneMax: 2,
    items: [
      { id: 'quote', builtin: 'quote', enabled: true },
      { id: 'upside', enabled: true, label: 'Upside', formula: 'expected_price / live - 1', format: 'percent', color: 'sign', hide },
    ],
  },
  keys,
  broken: {},
  limits: { items: 8, label: 24, formula: 200, maxAgeDays: 3650 },
}
const sample = { symbol: '600000', name: 'Alpha', date: '2026-12-15', values: { expected_price: { v: '12', r: 1, d: '2026-12-15' }, report_price: { v: '10', r: 1, d: '2026-12-15' }, rating: { v: 'Buy', r: 1, d: '2026-12-15' } } }

let layout = stored.layout
function mount() {
  const router = createMemoryRouter(
    [{ path: '*', element: <ConfigProvider theme={{ token: { motion: false } }}><App><AdminDraftBoundary><CardFieldsPage /></AdminDraftBoundary></App></ConfigProvider> }],
    { initialEntries: ['/manage/cards'] },
  )
  render(<RouterProvider router={router} />)
}

beforeEach(() => {
  layout = structuredClone(stored.layout)
  h.api.get.mockReset().mockImplementation(async (url: string) => (url.includes('/sample') ? structuredClone(sample) : { ...structuredClone(stored), layout: structuredClone(layout) }))
  h.api.post.mockReset().mockResolvedValue({ ok: true, revision: 6 })
  h.notifyError.mockReset()
})

const openAdd = async () => {
  fireEvent.click(await screen.findByRole('button', { name: /cardFields.add$/ }))
  return screen.findByLabelText('cardFields.formula')
}

describe('the home cards console', () => {
  it('lists the layout in its stored order', async () => {
    mount()
    const rows = await screen.findAllByTestId(/^card-item-row-/)
    expect(rows.map((r) => r.dataset.testid)).toEqual(['card-item-row-quote', 'card-item-row-upside'])
    expect(within(rows[1]).getByText('Upside')).toBeTruthy()
  })

  it('keeps the live price line switchable and movable but never deletable', async () => {
    mount()
    const row = await screen.findByTestId('card-item-row-quote')
    expect(within(row).getByRole('switch')).toBeTruthy()
    expect(within(row).queryByRole('button', { name: /common.delete/ })).toBeNull()
    expect(within(row).queryByRole('button', { name: /common.edit/ })).toBeNull()
    expect(within(await screen.findByTestId('card-item-row-upside')).getByRole('button', { name: /common.delete/ })).toBeTruthy()
  })

  it('refuses an unknown key in the formula and blocks OK', async () => {
    mount()
    const formula = await openAdd()
    fireEvent.change(screen.getByLabelText('cardFields.label'), { target: { value: 'Mine' } })
    fireEvent.change(formula, { target: { value: 'nope / 2' } })
    expect(await screen.findByText(/cardFields.formulaError.unknown_key/)).toBeTruthy()
    expect((screen.getByRole('button', { name: 'common.ok' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.change(formula, { target: { value: 'expected_price / 2' } })
    await waitFor(() => expect((screen.getByRole('button', { name: 'common.ok' }) as HTMLButtonElement).disabled).toBe(false))
    expect(screen.getByTestId('formula-result').textContent).toContain('6')
  })

  it('inserts a chosen field key into the formula', async () => {
    mount()
    const formula = (await openAdd()) as HTMLInputElement
    fireEvent.click(screen.getByRole('button', { name: /cardFields.insertField/ }))
    fireEvent.click(await screen.findByText('Target'))
    await waitFor(() => expect(formula.value).toBe('target'))
  })

  it('switches the format to text for a lone enum field, and back for arithmetic', async () => {
    mount()
    const formula = await openAdd()
    const shown = (label: string) => screen.getByLabelText(label).closest('.ant-select')!.textContent
    fireEvent.change(formula, { target: { value: 'rating' } })
    await waitFor(() => expect(shown('cardFields.formatLabel')).toContain('cardFields.format.text'))
    expect(shown('cardFields.colorLabel')).toContain('cardFields.color.enum')
    fireEvent.change(formula, { target: { value: 'target / live - 1' } })
    await waitFor(() => expect(shown('cardFields.formatLabel')).not.toContain('cardFields.format.text'))
    expect(shown('cardFields.colorLabel')).toContain('cardFields.color.sign')
  })

  it('does not let a ninth formula item be switched on', async () => {
    const many = Array.from({ length: 9 }, (_, n) => ({ id: `i${n}`, enabled: n < 8, label: `Item ${n}`, formula: 'target', format: 'price', color: 'none', hide }))
    layout = { ...stored.layout, items: [{ id: 'quote', builtin: 'quote', enabled: true }, ...many] } as typeof layout
    mount()
    const off = await screen.findByTestId('card-item-row-i8')
    expect((within(off).getByRole('switch') as HTMLButtonElement).disabled).toBe(true)
    expect((within(await screen.findByTestId('card-item-row-i0')).getByRole('switch') as HTMLButtonElement).disabled).toBe(false)
  })

  it('saves the layout with the revision it was read at', async () => {
    mount()
    const row = await screen.findByTestId('card-item-row-quote')
    fireEvent.click(within(row).getByRole('switch'))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    await waitFor(() => expect(h.api.post).toHaveBeenCalledTimes(1))
    const [url, body] = h.api.post.mock.calls[0]
    expect(url).toBe('/api/admin/card-fields')
    expect(body.revision).toBe(5)
    expect(body.maxVisible).toBe(4)
    expect(body.phoneMax).toBe(2)
    expect(body.items[0]).toEqual({ id: 'quote', builtin: 'quote', enabled: false })
    expect(body.items[1].formula).toBe('expected_price / live - 1')
  })

  it('shows a refused item on the row the server names', async () => {
    h.api.post.mockRejectedValue(
      new h.FakeApiError(400, 'bad', 'card_fields_invalid', { item: 'upside', reason: 'formula', formula: { code: 'unknown_key', pos: 3 } }),
    )
    mount()
    fireEvent.click(within(await screen.findByTestId('card-item-row-quote')).getByRole('switch'))
    fireEvent.click(await screen.findByRole('button', { name: 'common.save' }))
    const row = await screen.findByTestId('card-item-row-upside')
    expect((await within(row).findByRole('alert')).textContent).toContain('cardFields.formulaError.unknown_key')
    expect(h.notifyError).toHaveBeenCalled()
  })

  it('renders the real card for the sample in the preview', async () => {
    mount()
    const preview = await screen.findByTestId('card-preview')
    // 12 / 10 - 1: no live quote, so the price at report stands in.
    await waitFor(() => expect(within(preview).getByTestId('card-item-upside').textContent).toContain('+20.0%'))
  })
})
