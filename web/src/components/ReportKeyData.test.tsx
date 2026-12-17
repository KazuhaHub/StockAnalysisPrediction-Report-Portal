import { App } from 'antd'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { CardsPayload, ReportFieldValue } from '../api/types'
import ReportKeyData from './ReportKeyData'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

const cards: CardsPayload = {
  keys: {
    expected_price: { type: 'price', source: 'system' },
    report_price: { type: 'price', source: 'system' },
    rating: { type: 'enum', label: 'Rating', source: 'extract', enumValues: [{ v: 'Buy', tone: 'up' }] },
  },
  items: [
    { id: 'quote', builtin: 'quote', hide: {} },
    { id: 'upside', label: 'Upside', formula: 'expected_price / live - 1', format: 'percent', color: 'sign', hide: { afterHorizon: true } },
    { id: 'rating', label: 'Rating', formula: 'rating', format: 'text', color: 'enum', hide: {} },
    { id: 'a', label: 'A', formula: 'expected_price', format: 'price', color: 'none', hide: {} },
    { id: 'b', label: 'B', formula: 'report_price', format: 'price', color: 'none', hide: {} },
    { id: 'c', label: 'C', formula: 'expected_price - report_price', format: 'price', color: 'none', hide: {} },
  ],
  maxVisible: 2,
  phoneMax: 1,
  today: '2027-06-01',
}
const fields: Record<string, ReportFieldValue> = {
  expected_price: { v: '9.95', src: 'system', type: 'price' },
  report_price: { v: '8.52', src: 'system', type: 'price' },
  rating: { v: 'Buy', src: 'rule', at: 'Summary:3', q: '- Rating: Buy', label: 'Rating', type: 'enum' },
}

function mount(f = fields) {
  return render(
    <App>
      <ReportKeyData reportID={7} date="2026-09-08" cards={cards} fields={f} horizon="2026-12-31" />
    </App>,
  )
}

describe('ReportKeyData', () => {
  it('shows every item, uncapped, on the report-date price, and never hides an old one', () => {
    mount()
    expect(screen.queryByTestId('card-items-more')).toBeNull()
    for (const id of ['upside', 'rating', 'a', 'b', 'c']) expect(screen.getByTestId(`card-item-${id}`)).toBeTruthy()
    // Past its horizon, which would hide it on the home card; on its own page it stays.
    const upside = screen.getByTestId('card-item-upside')
    expect(upside.textContent).toContain('+16.8%')
    expect(upside.textContent).toContain('card.asOfReportShort')
  })

  it('lists all fields with their sources and the line a rule read', () => {
    mount()
    fireEvent.click(screen.getByText(/run\.allFields/))
    const row = document.querySelector('[data-row-key="expected_price"]') as HTMLElement
    expect(within(row).getByText('reportFields.system.expected_price')).toBeTruthy()
    expect(within(row).getByText('9.95')).toBeTruthy()
    expect(screen.getByText('run.fieldSource.rule')).toBeTruthy()
    expect(screen.getByText('- Rating: Buy')).toBeTruthy()
  })

  it('renders nothing for a report without fields', () => {
    mount({})
    expect(screen.queryByTestId('report-key-data')).toBeNull()
  })
})
