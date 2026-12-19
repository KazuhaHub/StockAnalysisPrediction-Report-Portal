import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FieldsPicker } from './HomeViewControls'
import { prepareCards } from '../lib/cardFields'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))
afterEach(cleanup)

const cardsOf = (n: number) =>
  prepareCards({
    items: Array.from({ length: n }, (_, i) => ({ id: `f${i + 1}`, label: `Field ${String(i + 1).padStart(2, '0')}`, formula: `k${i + 1}`, format: 'number' as const, hide: {} })),
    keys: Object.fromEntries(Array.from({ length: n }, (_, i) => [`k${i + 1}`, { type: 'number' as const, source: 'ingest' as const }])),
    maxVisible: 4,
    phoneMax: 2,
    today: '2026-12-18',
  })
const rows = () => [...document.querySelectorAll('.rp-home-fields__row')].map((r) => r.textContent)

// The field list scrolls in a box of its own (pickerScale.test.ts) and, past 8 fields, is searchable.
describe('FieldsPicker', () => {
  it('has no search box for a short list', () => {
    render(<FieldsPicker cards={cardsOf(8)} items={null} onChange={() => {}} />)
    expect(rows()).toHaveLength(8)
    expect(screen.queryByRole('searchbox', { name: 'homeView.fields.search' })).toBeNull()
  })

  it('searches a longer one and still reorders what it shows', async () => {
    const onChange = vi.fn()
    render(<FieldsPicker cards={cardsOf(12)} items={null} onChange={onChange} />)
    expect(document.querySelector('.rp-home-fields__list')).toBeTruthy()
    await userEvent.type(screen.getByRole('searchbox', { name: 'homeView.fields.search' }), 'Field 1')
    expect(rows()).toEqual(['Field 10', 'Field 11', 'Field 12'])
    // Field 10 is the first one shown: it cannot go up; Field 11 swaps with the field shown above it.
    expect(within(document.querySelectorAll('.rp-home-fields__row')[0] as HTMLElement).getByRole('button', { name: 'homeView.fields.up Field 10' })).toHaveProperty('disabled', true)
    await userEvent.click(within(document.querySelectorAll('.rp-home-fields__row')[1] as HTMLElement).getByRole('button', { name: 'homeView.fields.up Field 11' }))
    const next = onChange.mock.lastCall![0] as string[]
    expect(next.indexOf('f11')).toBe(9)
    expect(next.indexOf('f10')).toBe(10)
  })
})
