import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import OrgUnitTreeSelect, { buildOuTreeData } from './OrgUnitTreeSelect'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

const GROUPS = [
  { id: 1, name: 'Default', is_default: true },
  { id: 2, name: 'Research', parent_id: 0 },
  { id: 3, name: 'Macro', parent_id: 2 },
  { id: 4, name: 'Sales', parentId: 0, restricted: true },
  { id: 5, name: 'Orphan', parent_id: 99 },
]

describe('buildOuTreeData', () => {
  it('nests children under their parent and keeps orphans at the root', () => {
    const tree = buildOuTreeData(GROUPS, { includeDefault: false })
    expect(tree.map((n) => n.value)).toEqual([2, 4, 5])
    expect(tree[0].children?.map((n) => n.value)).toEqual([3])
  })
  it('with Default as the real root: nests the units below it, or lifts them to the top without it', () => {
    const real = [
      { id: 1, name: 'Default', parentId: 0, isDefault: true },
      { id: 2, name: 'Research', parentId: 1 },
      { id: 3, name: 'Macro', parentId: 2 },
      { id: 4, name: 'Sales', parentId: 1 },
    ]
    const withDefault = buildOuTreeData(real, { includeDefault: true })
    expect(withDefault.map((n) => n.value)).toEqual([1])
    expect(withDefault[0].children?.map((n) => n.value)).toEqual([2, 4])
    expect(withDefault[0].children?.[0].children?.map((n) => n.value)).toEqual([3])
    const without = buildOuTreeData(real, { includeDefault: false })
    expect(without.map((n) => n.value)).toEqual([2, 4])
    expect(without[0].children?.map((n) => n.value)).toEqual([3])
  })
  it('keeps the Default OU only when asked', () => {
    expect(buildOuTreeData(GROUPS, { includeDefault: true }).map((n) => n.value)).toContain(1)
  })
  it('accepts either spelling of the default flag', () => {
    const tree = buildOuTreeData([{ id: 1, name: 'D', isDefault: true }, { id: 2, name: 'R' }], { includeDefault: false })
    expect(tree.map((n) => n.value)).toEqual([2])
  })
  it('puts extra options at the top level, first', () => {
    const tree = buildOuTreeData(GROUPS, { includeDefault: false, extraOptions: [{ value: '', label: 'None' }] })
    expect(tree[0]).toMatchObject({ value: '', label: 'None' })
  })
  it('does not hang on a cycle', () => {
    expect(() => buildOuTreeData([{ id: 1, name: 'A', parent_id: 2 }, { id: 2, name: 'B', parent_id: 1 }], { includeDefault: true })).not.toThrow()
  })
})

describe('OrgUnitTreeSelect', () => {
  it('shows the selected unit by name', () => {
    render(<OrgUnitTreeSelect groups={GROUPS} value={3} onChange={() => {}} />)
    expect(screen.getByText('Macro')).toBeTruthy()
  })

  it('opens fully expanded and picks a nested unit', async () => {
    const onChange = vi.fn()
    render(<OrgUnitTreeSelect groups={GROUPS} onChange={onChange} placeholder="pick" />)
    await userEvent.click(screen.getByRole('combobox'))
    const macro = await screen.findByText('Macro')
    await userEvent.click(macro)
    expect(onChange).toHaveBeenCalledWith(3, expect.anything(), expect.anything())
  })

  it('searches by name', async () => {
    render(<OrgUnitTreeSelect groups={GROUPS} onChange={() => {}} />)
    const box = screen.getByRole('combobox')
    await userEvent.click(box)
    fireEvent.change(box, { target: { value: 'Mac' } })
    expect(await screen.findByText('Macro')).toBeTruthy()
    expect(screen.queryByText('Sales')).toBeNull()
  })

  it('marks a restricted unit', async () => {
    render(<OrgUnitTreeSelect groups={GROUPS} onChange={() => {}} />)
    await userEvent.click(screen.getByRole('combobox'))
    expect(await screen.findByText('recipient.restricted')).toBeTruthy()
  })

  it('tags the Default OU when it is offered and given a label', async () => {
    render(<OrgUnitTreeSelect groups={GROUPS} onChange={() => {}} includeDefault defaultLabel="builtin" />)
    await userEvent.click(screen.getByRole('combobox'))
    expect(await screen.findByText('builtin')).toBeTruthy()
  })

  it('selects a sentinel option', async () => {
    const onChange = vi.fn()
    render(<OrgUnitTreeSelect groups={GROUPS} onChange={onChange} extraOptions={[{ value: '', label: 'No unit' }]} />)
    await userEvent.click(screen.getByRole('combobox'))
    await userEvent.click(await screen.findByText('No unit'))
    expect(onChange).toHaveBeenCalledWith('', expect.anything(), expect.anything())
  })
})
