import { useState, type ReactNode } from 'react'
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import HomeViewBar, { sortChanged } from './HomeViewBar'
import { prepareCards } from '../lib/cardFields'
import { DEFAULT_VIEW, type HomeView } from '../lib/homeView'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string, o?: Record<string, unknown>) => (o && 'count' in o ? `${k}:${o.count}` : k) }),
}))

const cards = prepareCards({
  items: [{ id: 'quote', builtin: 'quote', hide: {} }, { id: 'tp', label: 'Target', formula: 'target_price', format: 'price', hide: {} }],
  keys: { target_price: { type: 'price', source: 'ingest' } },
  maxVisible: 4,
  phoneMax: 2,
  today: '2026-12-18',
})

// Stands in for the view tabs: a tab list, then the bar's controls in the tab bar's extra content.
const tabsSlot = (extra: ReactNode) => (
  <div className="tabs-slot">
    <div role="tablist">
      <button type="button" role="tab">
        View
      </button>
    </div>
    <span data-rp-item="vactions">
      <button type="button">More</button>
    </span>
    {extra}
  </div>
)

function bar(view: HomeView, narrow: boolean, onChange = vi.fn(), kinds: string[] = [], versions: { value: string; label: string }[] = [], types = ['A', 'B'], withCards = cards) {
  render(
    <HomeViewBar
      view={view}
      onChange={onChange}
      tabs={tabsSlot}
      types={types}
      kinds={kinds}
      versions={versions}
      cards={withCards}
      keyword=""
      onClearKeyword={() => {}}
      onClearAll={() => {}}
      narrow={narrow}
      total={12}
      today="2026-12-18"
    />,
  )
  return onChange
}

// The bar on a page that applies its changes, as HomePage does.
function LiveBar({ initial, narrow = false }: { initial: HomeView; narrow?: boolean }) {
  const [view, setView] = useState(initial)
  return (
    <HomeViewBar
      view={view}
      onChange={(u) => setView(u)}
      tabs={tabsSlot}
      types={['A', 'B']}
      kinds={[]}
      versions={[]}
      cards={cards}
      keyword=""
      onClearKeyword={() => {}}
      onClearAll={() => {}}
      narrow={narrow}
      total={12}
      today="2026-12-18"
    />
  )
}

const rowKeys = () => [...document.querySelectorAll<HTMLElement>('.rp-home-viewbar [data-rp-item]')].map((e) => e.dataset.rpItem)
describe('HomeViewBar', () => {
  afterEach(cleanup)

  it('is the view tabs with only the filter button and the display mode beside them', () => {
    bar(DEFAULT_VIEW, false)
    expect(rowKeys()).toEqual(['vactions', 'filter', 'mode'])
    // The sort is in the filter panel, like the report type and the date.
    expect(screen.queryByRole('button', { name: /^home.sort:/ })).toBeNull()
    expect(screen.getByRole('tab', { name: 'View' })).toBeTruthy()
    // Report type and date live in the filter panel, not on the bar; the count is not on it either.
    expect(screen.queryByRole('button', { name: /home.type/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /homeView.date.label/ })).toBeNull()
    expect(screen.queryByPlaceholderText('homeView.date.label')).toBeNull()
    expect(screen.queryByText('homeView.count:12')).toBeNull()
  })

  it('keeps report type, date and every other filter in one panel behind a button that counts them', async () => {
    const view: HomeView = {
      ...DEFAULT_VIEW,
      filters: { ...DEFAULT_VIEW.filters, types: ['A'], date: { days: 30 }, fav: true, kind: 'K' },
      conds: [{ item: 'tp', op: 'gt', v: '10' }],
    }
    const onChange = bar(view, false, vi.fn(), ['K', 'L'], [{ value: 'a', label: 'Va' }, { value: 'b', label: 'Vb' }])
    expect(screen.queryByRole('switch', { name: 'homeView.favOnly' })).toBeNull()
    expect(screen.queryByRole('combobox', { name: 'home.category' })).toBeNull()
    const more = screen.getByRole('button', { name: 'homeView.filter (5)' })
    expect(more.getAttribute('aria-expanded')).toBe('false')
    expect(more.getAttribute('aria-controls')).toBeNull()
    // Every filter in use is a chip under the bar, whether the panel is open or not.
    expect(document.querySelectorAll('.rp-home-chip')).toHaveLength(5)
    await userEvent.click(more)
    expect(more.getAttribute('aria-expanded')).toBe('true')
    const panel = document.querySelector('.rp-home-panel') as HTMLElement
    expect(more.getAttribute('aria-controls')).toBe(panel.id)
    expect(within(panel).getByText('home.type')).toBeTruthy()
    expect(within(panel).getByRole('combobox', { name: 'home.type' })).toBeTruthy()
    expect(within(panel).getByPlaceholderText('homeView.date.label')).toBeTruthy()
    expect(within(panel).getByRole('combobox', { name: 'home.category' })).toBeTruthy()
    expect(within(panel).getByText('Vb')).toBeTruthy()
    expect(within(panel).getByRole('button', { name: 'homeView.cond.add' })).toBeTruthy()
    expect(within(panel).getByText('homeView.fields')).toBeTruthy()
    expect(within(panel).getByText('home.sort')).toBeTruthy()
    await userEvent.click(within(panel).getByRole('switch', { name: 'homeView.favOnly' }))
    expect(onChange.mock.lastCall![0](view)).toEqual({ ...view, filters: { ...view.filters, fav: false } })
  })

  it('shows no chip line while no filter is in use', () => {
    bar(DEFAULT_VIEW, false)
    expect(document.querySelector('.rp-home-chips')).toBeNull()
  })

  it('shows a sort other than newest first as a chip that counts on the filter button and resets', async () => {
    expect(sortChanged(DEFAULT_VIEW)).toBe(false)
    const view: HomeView = { ...DEFAULT_VIEW, sort: { key: 'name', dir: 'asc' } }
    expect(sortChanged(view)).toBe(true)
    expect(sortChanged({ ...DEFAULT_VIEW, sort: { key: 'date', dir: 'asc' } })).toBe(true)
    const onChange = bar(view, false)
    expect(screen.getByRole('button', { name: 'homeView.filter (1)' })).toBeTruthy()
    const chip = screen.getByText('home.sort: homeView.col.name ↑').closest('.rp-home-chip') as HTMLElement
    await userEvent.click(within(chip).getByLabelText(/homeView.chip.remove/))
    expect(onChange.mock.lastCall![0](view)).toEqual(DEFAULT_VIEW)
  })

  it('names the column a view really sorts by, even one the dropdown does not offer', async () => {
    const view: HomeView = { ...DEFAULT_VIEW, sort: { key: 'item:gone', dir: 'desc' } }
    const onChange = bar(view, false)
    expect(screen.getByText('home.sort: gone ↓')).toBeTruthy()
    // The panel's sort names it too, and changing the direction keeps it.
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filter (1)' }))
    const sort = screen.getByRole('button', { name: 'home.sort: gone, homeView.sort.desc' })
    await userEvent.click(sort)
    await userEvent.click(within(await screen.findByRole('menu')).getByText('homeView.sort.asc'))
    expect(onChange.mock.lastCall![0](view)).toEqual({ ...view, sort: { key: 'item:gone', dir: 'asc' } })
  })

  it('shows each section once in the phone drawer, the sort included', async () => {
    render(<LiveBar initial={DEFAULT_VIEW} narrow />)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort' }))
    const drawer = await screen.findByRole('dialog')
    for (const h of ['home.type', 'homeView.date.label', 'home.sort']) expect(within(drawer).getAllByText(h)).toHaveLength(1)
  })

  // A tall drawer must not run off the top of a short screen: the sheet stops short of the viewport,
  // its header and footer stay put, and the sections between them scroll.
  it('keeps the phone drawer inside the viewport with a scrolling body', async () => {
    render(<LiveBar initial={DEFAULT_VIEW} narrow />)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort' }))
    await screen.findByRole('dialog')
    const section = document.querySelector('.ant-drawer-section.rp-home-drawer') as HTMLElement
    expect(section.style.maxHeight).toBe('90dvh')
    const body = document.querySelector('.rp-home-drawer .ant-drawer-body') as HTMLElement
    expect(body.style.overflowY).toBe('auto')
    expect(body.style.overscrollBehavior).toBe('contain')
  })

  // The drawer's presets share one row on a 320 px screen, so they use the short labels.
  it('labels the phone date presets briefly', async () => {
    render(<LiveBar initial={DEFAULT_VIEW} narrow />)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort' }))
    const drawer = await screen.findByRole('dialog')
    for (const label of ['homeView.date.anyShort', 'homeView.date.days:7', 'homeView.date.days:30', 'homeView.date.days:90'])
      expect(within(drawer).getByText(label)).toBeTruthy()
  })

  it('sorts from one dropdown that holds the column and the direction', async () => {
    const onChange = bar(DEFAULT_VIEW, false)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filter' }))
    const sort = screen.getByRole('button', { name: 'home.sort: homeView.col.date, homeView.sort.desc' })
    expect(sort.textContent).toContain('↓')
    expect(screen.queryByRole('combobox', { name: 'home.sort' })).toBeNull()
    await userEvent.click(sort)
    const menu = await screen.findByRole('menu')
    for (const label of ['homeView.col.price', 'homeView.col.change', 'Target', 'homeView.sort.asc', 'homeView.sort.desc']) expect(within(menu).getByText(label)).toBeTruthy()
    await userEvent.click(within(menu).getByText('homeView.col.name'))
    expect(onChange.mock.lastCall![0](DEFAULT_VIEW)).toEqual({ ...DEFAULT_VIEW, sort: { key: 'name', dir: 'asc' } })
    // The first menu is still fading out; open it again past that.
    const user = userEvent.setup({ pointerEventsCheck: 0 })
    await user.click(sort)
    await user.click(within(screen.getAllByRole('menu').slice(-1)[0]).getByText('homeView.sort.asc'))
    expect(onChange.mock.lastCall![0](DEFAULT_VIEW)).toEqual({ ...DEFAULT_VIEW, sort: { key: 'date', dir: 'asc' } })
  })

  it('shows the display modes as centred icons, each named for assistive technology and the pointer', () => {
    bar(DEFAULT_VIEW, false)
    const modes = screen.getByRole('radiogroup', { name: 'homeView.mode.label' })
    // The icon is the whole visible label: antd's icon slot adds a gap after it that pushes it off centre.
    expect(modes.querySelector('.ant-segmented-item-icon')).toBeNull()
    // The same size as the filter button beside it.
    expect(modes.classList.contains('ant-segmented-sm')).toBe(false)
    expect(modes.classList.contains('ant-segmented-lg')).toBe(false)
    for (const m of ['cards', 'table', 'list']) {
      const label = `homeView.mode.${m}`
      expect(within(modes).getByTitle(label)).toBeTruthy()
      expect(within(modes).getByText(label).classList.contains('rp-sr-only')).toBe(true)
    }
  })

  it('puts the filters and the sort in a drawer on a phone, behind a button that counts them', async () => {
    const view: HomeView = { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, types: ['A'], fav: true } }
    const onChange = bar(view, true)
    expect(rowKeys()).toEqual(['vactions', 'filter', 'mode'])
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort (2)' }))
    const drawer = document.querySelector('.rp-home-drawer') as HTMLElement
    expect(within(drawer).getByRole('button', { name: 'homeView.showCount:12' })).toBeTruthy()
    await userEvent.click(within(drawer).getByRole('switch', { name: 'homeView.favOnly' }))
    expect(onChange.mock.lastCall![0](view)).toEqual({ ...view, filters: { ...view.filters, fav: false } })
  })
})

// Every picker is built for its largest count (ADR 0055; frontend guidelines): 50 report types, as
// many categories as the data holds, up to 8 card items (homecard.MaxItems) and 32 values of an enum
// field (reportfield.MaxEnumValues). Past 8 options a picker is searchable.
const many = (n: number, prefix: string) => Array.from({ length: n }, (_, i) => `${prefix} ${String(i + 1).padStart(2, '0')}`)

// On a phone the view tabs take a row of their own (the ⋯ menu at its end, from the tabs), and the
// filter and the display mode a second row: the tabs get the whole width instead of a third of it.
describe('HomeViewBar on a phone', () => {
  it('gives the tabs their own row and puts the filter and the display mode on the next', () => {
    bar(DEFAULT_VIEW, true)
    const slot = document.querySelector('.tabs-slot') as HTMLElement
    expect(slot.querySelector('[data-rp-item="filter"], [data-rp-item="mode"]')).toBeNull()
    const tools = document.querySelector('.rp-home-viewbar__tools') as HTMLElement
    expect(tools).toBeTruthy()
    expect(within(tools).getByRole('button', { name: 'homeView.filtersAndSort' })).toBeTruthy()
    expect(tools.querySelector('[data-rp-item="mode"]')).toBeTruthy()
    // Tabs first, then the tools row.
    expect(slot.compareDocumentPosition(tools) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('keeps the filter and the display mode when there are no view tabs', () => {
    render(
      <HomeViewBar view={DEFAULT_VIEW} onChange={() => {}} types={['A']} kinds={[]} versions={[]} cards={cards} keyword="" onClearKeyword={() => {}} onClearAll={() => {}} narrow total={1} today="2026-12-18" />,
    )
    const tools = document.querySelector('.rp-home-viewbar__tools') as HTMLElement
    expect(within(tools).getByRole('button', { name: 'homeView.filtersAndSort' })).toBeTruthy()
    expect(tools.querySelector('[data-rp-item="mode"]')).toBeTruthy()
  })

  it('keeps one row on a desktop', () => {
    bar(DEFAULT_VIEW, false)
    expect(document.querySelector('.rp-home-viewbar__tools')).toBeNull()
    expect((document.querySelector('.tabs-slot') as HTMLElement).querySelector('[data-rp-item="mode"]')).toBeTruthy()
  })
})

describe('HomeViewBar at its largest counts', () => {
  async function openPanel() {
    await userEvent.click(screen.getByRole('button', { name: /^homeView\.filter/ }))
    return document.querySelector('.rp-home-panel') as HTMLElement
  }
  // The options of the dropdown opened last (an earlier one may linger in the document while it closes).
  const optionTexts = () => {
    const pops = document.querySelectorAll('.ant-select-dropdown')
    const last = pops[pops.length - 1]
    return last ? [...last.querySelectorAll('.ant-select-item-option')].map((o) => o.textContent) : []
  }

  it('picks report types from one searchable multiple select, never a grid of checkboxes', async () => {
    const onChange = bar(DEFAULT_VIEW, false, vi.fn(), [], [], many(50, 'Type'))
    const panel = await openPanel()
    const typeSec = within(panel).getByText('home.type').closest('section') as HTMLElement
    expect(typeSec.querySelectorAll('input[type=checkbox]')).toHaveLength(0)
    const select = within(typeSec).getByRole('combobox', { name: 'home.type' })
    await userEvent.type(select, 'Type 47')
    await waitFor(() => expect(optionTexts()).toEqual(['Type 47']))
    await userEvent.click(document.querySelector('.ant-select-item-option') as HTMLElement)
    expect(onChange.mock.lastCall![0](DEFAULT_VIEW).filters.types).toEqual(['Type 47'])
  })

  it('searches the categories', async () => {
    bar(DEFAULT_VIEW, false, vi.fn(), many(30, 'Kind'))
    const panel = await openPanel()
    await userEvent.type(within(panel).getByRole('combobox', { name: 'home.category' }), 'Kind 29')
    await waitFor(() => expect(optionTexts()).toEqual(['Kind 29']))
  })

  it('searches the condition fields, and an enum past 8 values in a searchable multiple select', async () => {
    const values = many(32, 'Grade').map((v) => ({ v, tone: 'neutral' as const }))
    const big = prepareCards({
      items: [{ id: 'grade', label: 'Grade', formula: 'grade', format: 'text', color: 'enum', text: true, hide: {} }, { id: 'tp', label: 'Target', formula: 'target_price', format: 'price', hide: {} }],
      keys: { grade: { type: 'enum', source: 'ingest', enumValues: values }, target_price: { type: 'price', source: 'ingest' } },
      maxVisible: 4,
      phoneMax: 2,
      today: '2026-12-18',
    })
    const onChange = bar(DEFAULT_VIEW, false, vi.fn(), [], [], ['A'], big)
    const panel = await openPanel()
    const cond = panel.querySelector('.rp-home-cond') as HTMLElement
    expect(cond.querySelectorAll('.ant-tag-checkable')).toHaveLength(0)
    await userEvent.type(within(cond).getByRole('combobox', { name: 'homeView.cond.values' }), 'Grade 31')
    await waitFor(() => expect(optionTexts()).toEqual(['Grade 31']))
    const pops = document.querySelectorAll('.ant-select-dropdown')
    await userEvent.click(pops[pops.length - 1].querySelector('.ant-select-item-option') as HTMLElement)
    await userEvent.click(within(cond).getByRole('button', { name: 'homeView.cond.add' }))
    expect(onChange.mock.lastCall![0](DEFAULT_VIEW).conds).toEqual([{ item: 'grade', op: 'in', v: ['Grade 31'] }])
    await userEvent.type(within(cond).getByRole('combobox', { name: 'homeView.cond.field' }), 'Targ')
    await waitFor(() => expect(optionTexts()).toEqual(['Target']))
  })

  it('keeps a short enum as tags to tap', async () => {
    const few = prepareCards({
      items: [{ id: 'grade', label: 'Grade', formula: 'grade', format: 'text', color: 'enum', text: true, hide: {} }],
      keys: { grade: { type: 'enum', source: 'ingest', enumValues: many(4, 'G').map((v) => ({ v, tone: 'neutral' as const })) } },
      maxVisible: 4,
      phoneMax: 2,
      today: '2026-12-18',
    })
    bar(DEFAULT_VIEW, false, vi.fn(), [], [], ['A'], few)
    const panel = await openPanel()
    expect(panel.querySelectorAll('.rp-home-cond .ant-tag-checkable')).toHaveLength(4)
    expect(within(panel).queryByRole('combobox', { name: 'homeView.cond.values' })).toBeNull()
  })
})

