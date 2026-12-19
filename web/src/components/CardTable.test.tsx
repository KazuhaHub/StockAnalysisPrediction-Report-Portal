import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import { Grid } from 'antd'

import CardTable from './CardTable'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k }) }))

type Row = { id: number; name: string; size: number }
const rows: Row[] = [{ id: 1, name: 'alpha', size: 3 }]
const columns = [
  { title: 'Name', dataIndex: 'name', key: 'name' },
  { title: () => 'Size', dataIndex: 'size', key: 'size', phoneLabel: 'Size' },
]
const width = (phone: boolean) =>
  vi.spyOn(Grid, 'useBreakpoint').mockReturnValue({ sm: !phone, md: !phone, lg: !phone } as ReturnType<typeof Grid.useBreakpoint>)

describe('CardTable', () => {
  afterEach(() => vi.restoreAllMocks())

  it('is an ordinary table on a wide screen', () => {
    width(false)
    const { container } = render(<CardTable<Row> rowKey="id" columns={columns} dataSource={rows} scroll={{ x: 900 }} />)
    expect(container.querySelector('.ant-table-thead')).not.toBeNull()
    expect(container.querySelector('.rp-card-table--cards')).toBeNull()
  })

  // A table whose point is comparing columns (the home table, ADR 0055) asks to stay one on a phone.
  it('stays a table on a phone when asked to, keeping its pinned columns', () => {
    width(true)
    const pinned = [{ ...columns[0], fixed: 'left' as const }, columns[1]]
    const { container } = render(<CardTable<Row> rowKey="id" columns={pinned} dataSource={rows} scroll={{ x: 900 }} phoneLayout="table" />)
    expect(container.querySelector('.ant-table-thead')).not.toBeNull()
    expect(container.querySelector('.rp-card-table--cards')).toBeNull()
    expect(container.querySelector('.ant-table-cell-fix-left, .ant-table-cell-fix-start')).not.toBeNull()
  })

  // On a phone a controlled expanded row unfolds inside its own card: one box, one motion.
  it('renders an expanded row inside its card on a phone', () => {
    width(true)
    const two: Row[] = [...rows, { id: 2, name: 'beta', size: 4 }]
    const { container } = render(
      <CardTable<Row>
        rowKey="id"
        columns={columns}
        dataSource={two}
        expandable={{ expandedRowKeys: [1], expandedRowRender: (r) => <div className="detail">detail {r.name}</div> }}
      />,
    )
    const cards = container.querySelectorAll('.ant-table-tbody tr.ant-table-row')
    expect(cards[0].querySelector('td.rp-card-detail .detail')?.textContent).toBe('detail alpha')
    expect(cards[1].querySelector('td.rp-card-detail .detail')).toBeNull()
    // antd's own expanded row carries nothing and is marked to stay hidden.
    for (const tr of container.querySelectorAll('tr.ant-table-expanded-row')) {
      expect(tr.classList.contains('rp-card-detail-host')).toBe(true)
      expect(tr.querySelector('.detail')).toBeNull()
    }
  })

  // The card's whole title strip toggles it, not only the small chevron in its corner.
  it('toggles an expandable card from its title strip on a phone', () => {
    width(true)
    const onExpand = vi.fn()
    const two: Row[] = [...rows, { id: 2, name: 'beta', size: 4 }]
    const { container } = render(
      <CardTable<Row>
        rowKey="id"
        columns={columns}
        dataSource={two}
        expandable={{ expandedRowKeys: [1], onExpand, expandedRowRender: () => <div>d</div> }}
      />,
    )
    const titles = container.querySelectorAll<HTMLElement>('td[data-primary]')
    expect(titles[0].classList.contains('rp-card-toggle')).toBe(true)
    fireEvent.click(titles[0])
    expect(onExpand).toHaveBeenLastCalledWith(false, two[0])
    fireEvent.click(titles[1])
    expect(onExpand).toHaveBeenLastCalledWith(true, two[1])
  })

  // A row folding shut is still mounted (in expandedRowKeys); a tap on its title must reopen it.
  it('toggles from what the reader has open, not what is still folding shut', () => {
    width(true)
    const onExpand = vi.fn()
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={rows} openRowKeys={[]}
        expandable={{ expandedRowKeys: [1], onExpand, expandedRowRender: () => <div>d</div> }} />,
    )
    fireEvent.click(container.querySelector<HTMLElement>('td[data-primary]')!)
    expect(onExpand).toHaveBeenLastCalledWith(true, rows[0])
  })

  it('adds no title toggle when antd already toggles on a row click', () => {
    width(true)
    const onExpand = vi.fn()
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={rows}
        expandable={{ expandedRowKeys: [], onExpand, expandRowByClick: true, expandedRowRender: () => <div>d</div> }} />,
    )
    expect(container.querySelector('td.rp-card-toggle')).toBeNull()
  })

  it('keeps a column\'s own cell class and click, and ignores a click on a link in the title', () => {
    width(true)
    const onExpand = vi.fn()
    const own = vi.fn()
    const cols = [{ ...columns[0], render: (v: string) => <a href="#x">{v}</a>, onCell: () => ({ className: 'mine', onClick: own }) }, columns[1]]
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={cols} dataSource={rows}
        expandable={{ expandedRowKeys: [], onExpand, expandedRowRender: () => <div>d</div> }} />,
    )
    const title = container.querySelector<HTMLElement>('td[data-primary]')!
    expect(title.classList.contains('mine')).toBe(true)
    expect(title.classList.contains('rp-card-toggle')).toBe(true)
    fireEvent.click(title.querySelector('a')!)
    expect(own).toHaveBeenCalledTimes(1)
    expect(onExpand).not.toHaveBeenCalled()
    fireEvent.click(title)
    expect(onExpand).toHaveBeenCalledTimes(1)
  })

  it('leaves the title strip alone for a row that cannot expand', () => {
    width(true)
    const onExpand = vi.fn()
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={rows}
        expandable={{ expandedRowKeys: [], onExpand, rowExpandable: () => false, expandedRowRender: () => <div>d</div> }} />,
    )
    const title = container.querySelector<HTMLElement>('td[data-primary]')!
    expect(title.classList.contains('rp-card-toggle')).toBe(false)
    fireEvent.click(title)
    expect(onExpand).not.toHaveBeenCalled()
  })

  // On a wide screen the whole row toggles, except clicks on its own links and buttons.
  it('toggles an expandable row from anywhere on it on a wide screen', () => {
    width(false)
    const onExpand = vi.fn()
    const onRowClick = vi.fn()
    const cols = [columns[0], { ...columns[1], render: (v: number) => <a href="#x">{v}</a> }]
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={cols} dataSource={rows} openRowKeys={[]} onRow={() => ({ onClick: onRowClick })}
        expandable={{ expandedRowKeys: [1], onExpand, expandedRowRender: () => <div>d</div> }} />,
    )
    const tr = container.querySelector<HTMLElement>('tr.ant-table-row')!
    expect(tr.classList.contains('rp-row-toggle')).toBe(true)
    fireEvent.click(tr.querySelector('td')!)
    expect(onExpand).toHaveBeenLastCalledWith(true, rows[0])
    expect(onRowClick).toHaveBeenCalledTimes(1)
    fireEvent.click(tr.querySelector('a')!)
    expect(onExpand).toHaveBeenCalledTimes(1)
  })

  // The selection cell selects, and a click that ends a text selection (copying an id) leaves the row as it is.
  it('does not toggle from the selection cell or after selecting text', () => {
    width(false)
    const onExpand = vi.fn()
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={rows} openRowKeys={[]} rowSelection={{ selectedRowKeys: [], onChange: () => {} }}
        expandable={{ expandedRowKeys: [], onExpand, expandedRowRender: () => <div>d</div> }} />,
    )
    const tr = container.querySelector<HTMLElement>('tr.ant-table-row')!
    fireEvent.click(tr.querySelector('td.ant-table-selection-column')!)
    expect(onExpand).not.toHaveBeenCalled()
    const cell = tr.querySelector<HTMLElement>('td[data-primary]') ?? tr.querySelectorAll<HTMLElement>('td')[2]
    const range = document.createRange()
    range.selectNodeContents(cell)
    window.getSelection()!.removeAllRanges()
    window.getSelection()!.addRange(range)
    fireEvent.click(cell)
    expect(onExpand).not.toHaveBeenCalled()
    window.getSelection()!.removeAllRanges()
    fireEvent.click(cell)
    expect(onExpand).toHaveBeenCalledWith(true, rows[0])
  })

  // An open row and its detail read as one block: the row is marked so the line under it can go.
  it('marks an open row on a wide screen', () => {
    width(false)
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={[...rows, { id: 2, name: 'beta', size: 4 }]} openRowKeys={[2]}
        expandable={{ expandedRowKeys: [1, 2], onExpand: vi.fn(), expandedRowRender: () => <div>d</div> }} />,
    )
    const trs = container.querySelectorAll<HTMLElement>('tr.ant-table-row')
    expect(trs[0].classList.contains('rp-row-open')).toBe(false)
    expect(trs[1].classList.contains('rp-row-open')).toBe(true)
  })

  // A drawer or modal around the table carries tabindex; that must not read as a control in the row.
  it('still toggles inside a focusable container such as a drawer', () => {
    for (const phone of [true, false]) {
      width(phone)
      const onExpand = vi.fn()
      const { container, unmount } = render(
        <div tabIndex={-1}>
          <CardTable<Row> rowKey="id" columns={columns} dataSource={rows} openRowKeys={[]}
            expandable={{ expandedRowKeys: [], onExpand, expandedRowRender: () => <div>d</div> }} />
        </div>,
      )
      fireEvent.click(container.querySelector<HTMLElement>('tr.ant-table-row td[data-primary]')!)
      expect(onExpand, phone ? 'phone' : 'wide').toHaveBeenLastCalledWith(true, rows[0])
      unmount()
      vi.restoreAllMocks()
    }
  })

  it('keeps antd\'s expanded row on a wide screen', () => {
    width(false)
    const { container } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={rows} expandable={{ expandedRowKeys: [1], expandedRowRender: () => <div className="detail">d</div> }} />,
    )
    expect(container.querySelector('tr.ant-table-expanded-row .detail')).not.toBeNull()
    expect(container.querySelector('td.rp-card-detail')).toBeNull()
  })

  // On a phone each row is a card of label and value, so nothing needs a sideways scroll.
  it('turns rows into labelled cards on a phone, without a horizontal scroll', () => {
    width(true)
    const { container } = render(<CardTable<Row> rowKey="id" className="mine" columns={columns} dataSource={rows} scroll={{ x: 900 }} />)
    const wrapper = container.querySelector('.ant-table-wrapper') as HTMLElement
    expect(wrapper.classList.contains('rp-card-table--cards')).toBe(true)
    expect(wrapper.classList.contains('mine')).toBe(true)
    const cells = [...container.querySelectorAll('.ant-table-tbody tr.ant-table-row td')]
    expect(cells.map((c) => c.getAttribute('data-label'))).toEqual(['Name', 'Size'])
    expect(container.querySelector('.ant-table-content')?.getAttribute('style') ?? '').not.toContain('overflow-x: auto')
  })

  // A card does not scroll sideways, so a pinned column has nothing to stay put against; antd's pin
  // shadow would otherwise reach past the card's edge and push the page sideways.
  it('unpins columns on a phone and keeps them pinned on a wide screen', () => {
    const pinned = [{ ...columns[0], fixed: 'left' as const }, { ...columns[1], fixed: 'right' as const }]
    width(true)
    const phone = render(<CardTable<Row> rowKey="id" columns={pinned} dataSource={rows} scroll={{ x: 900 }} />)
    expect(phone.container.querySelector('.ant-table-cell-fix-start, .ant-table-cell-fix-end, .ant-table-cell-fix-left, .ant-table-cell-fix-right')).toBeNull()
    phone.unmount()
    width(false)
    const wide = render(<CardTable<Row> rowKey="id" columns={pinned} dataSource={rows} scroll={{ x: 900 }} />)
    expect(wide.container.querySelector('.ant-table-tbody .ant-table-cell-fix-start, .ant-table-tbody .ant-table-cell-fix-left')).not.toBeNull()
  })

  it('keeps a column’s own cell props', () => {
    width(true)
    const own = [{ title: 'Name', dataIndex: 'name', key: 'name', onCell: () => ({ title: 'own' }) }]
    const { container } = render(<CardTable<Row> rowKey="id" columns={own} dataSource={rows} />)
    const cell = container.querySelector('.ant-table-tbody tr.ant-table-row td') as HTMLElement
    expect(cell.getAttribute('title')).toBe('own')
    expect(cell.getAttribute('data-label')).toBe('Name')
  })

  // The first column names the row (Shopify's primary column): on a card it is the title, full width
  // and unlabelled, not one more labelled field.
  it('makes the first column the card title', () => {
    width(true)
    const { container } = render(<CardTable<Row> rowKey="id" columns={columns} dataSource={rows} />)
    const cells = [...container.querySelectorAll('.ant-table-tbody tr.ant-table-row td')]
    expect(cells[0].hasAttribute('data-primary')).toBe(true)
    expect(cells[1].hasAttribute('data-primary')).toBe(false)
  })

  // Nothing matching the filters is not the same as nothing there: say it is the filters and offer
  // to clear them, instead of the plain empty state. [Carbon search / empty states]
  it('says when filters, not the data, leave the table empty, and clears them', async () => {
    width(false)
    const onClear = vi.fn()
    const { getByText, getByRole } = render(<CardTable<Row> rowKey="id" columns={columns} dataSource={[]} filtered onClearFilters={onClear} />)
    expect(getByText('table.noMatches')).toBeTruthy()
    getByRole('button', { name: 'table.clearFilters' }).click()
    expect(onClear).toHaveBeenCalled()
  })

  it('keeps the page’s own empty text when nothing is filtered', () => {
    width(false)
    const { getByText, queryByText } = render(
      <CardTable<Row> rowKey="id" columns={columns} dataSource={[]} locale={{ emptyText: 'No tokens yet' }} filtered={false} />,
    )
    expect(getByText('No tokens yet')).toBeTruthy()
    expect(queryByText('table.noMatches')).toBeNull()
  })
})
