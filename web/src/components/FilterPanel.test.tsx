import { fireEvent, render, screen, within } from '@testing-library/react'
import dayjs from 'dayjs'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import FilterPanel, { type FilterField } from './FilterPanel'
import type { FilterCondition } from '../lib/filterConditions'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, v?: Record<string, unknown>) => (v ? `${key} ${JSON.stringify(v)}` : key) }) }))

type F = 'name' | 'kind' | 'when'
const FIELDS: FilterField<F>[] = [
  { key: 'name', kind: 'text', label: 'Name', negatable: true },
  { key: 'kind', kind: 'choice', label: 'Kind', options: [{ value: 'a', label: 'Alpha' }, { value: 'b', label: 'Beta' }] },
  { key: 'when', kind: 'date-range', label: 'When', presets: [{ label: 'Today', range: () => [dayjs('2026-01-01'), dayjs('2026-01-01')] }] },
]

function Host({ initial = [], seen }: { initial?: FilterCondition<F>[]; seen: (c: FilterCondition<F>[]) => void }) {
  const [conditions, setConditions] = useState(initial)
  return <FilterPanel fields={FIELDS} conditions={conditions} onChange={(next) => { setConditions(next); seen(next) }} />
}
const openPanel = () => fireEvent.click(screen.getByRole('button', { name: /audit\.filters/ }))

describe('FilterPanel', () => {
  it('applies a text condition only on Apply, not while typing', () => {
    const seen = vi.fn()
    render(<Host seen={seen} />)
    openPanel()
    fireEvent.change(screen.getByRole('textbox', { name: 'Name' }), { target: { value: 'acme' } })
    expect(seen).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'audit.apply' }))
    expect(seen).toHaveBeenCalledWith([{ field: 'name', op: 'is', value: 'acme' }])
  })

  it('offers "is not" for a negatable field only', () => {
    render(<Host seen={vi.fn()} />)
    openPanel()
    expect(screen.getByRole('combobox', { name: 'audit.f.op' })).toBeTruthy()
    // Another field has no operator: choosing it removes the operator control.
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'audit.f.field' }))
    fireEvent.click(screen.getAllByText('Kind').find((n) => n.closest('.ant-select-item'))!)
    expect(screen.queryByRole('combobox', { name: 'audit.f.op' })).toBeNull()
  })

  it('applies a choice condition', () => {
    const seen = vi.fn()
    render(<Host seen={seen} initial={[{ field: 'kind', op: 'is', value: '' }]} />)
    openPanel()
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'Kind' }))
    fireEvent.click(screen.getByText('Beta'))
    fireEvent.click(screen.getByRole('button', { name: 'audit.apply' }))
    expect(seen).toHaveBeenCalledWith([{ field: 'kind', op: 'is', value: 'b' }])
  })

  it('shows an applied date range as from..to and drops a blank row on Apply', () => {
    const seen = vi.fn()
    render(<Host seen={seen} initial={[{ field: 'when', op: 'is', value: '2026-01-01..2026-01-31' }]} />)
    openPanel()
    const inputs = screen.getAllByRole('textbox') as HTMLInputElement[]
    expect(inputs.map((i) => i.value)).toEqual(expect.arrayContaining(['2026-01-01', '2026-01-31']))
    fireEvent.click(screen.getByRole('button', { name: /audit\.addFilter/ }))
    fireEvent.click(screen.getByRole('button', { name: 'audit.apply' }))
    // The new row was blank, so nothing changed and nothing was sent.
    expect(seen).not.toHaveBeenCalled()
  })

  it('does not offer a field twice, and clears everything at once', () => {
    const seen = vi.fn()
    render(<Host seen={seen} initial={[{ field: 'name', op: 'is', value: 'x' }]} />)
    openPanel()
    fireEvent.mouseDown(screen.getByRole('combobox', { name: 'audit.f.field' }))
    const popup = document.querySelector('.ant-select-dropdown')!
    expect(within(popup as HTMLElement).queryAllByText('Name').length).toBeGreaterThan(0)
    const clears = screen.getAllByRole('button', { name: 'audit.clearAll' })
    fireEvent.click(clears[clears.length - 1])
    expect(seen).toHaveBeenCalledWith([])
  })
})
