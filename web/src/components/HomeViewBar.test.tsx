import { useState } from 'react'
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import HomeViewBar, { ROW_ITEMS, fitLevel } from './HomeViewBar'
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

function bar(view: HomeView, narrow: boolean, onChange = vi.fn(), kinds: string[] = [], versions: { value: string; label: string }[] = []) {
  render(
    <HomeViewBar
      view={view}
      onChange={onChange}
      lead={<button type="button">View</button>}
      types={['A', 'B']}
      kinds={kinds}
      versions={versions}
      cards={cards}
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
      lead={<button type="button">View</button>}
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

// jsdom lays nothing out, so the widths the toolbar measures are given here: each control's natural
// width as the real page draws it at 1280 (zh-CN, the longest labels), and the row's width.
const WIDTHS: Record<string, number> = { view: 150, type: 100, date: 112, filter: 92, count: 70, sort: 136, mode: 104 }
const GAP = 8
let rowWidth = 1200
let typeExtra = 0
let viewExtra = 0
beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', {
    configurable: true,
    get(this: HTMLElement) {
      // A row control, or a foldable one's copy in the sizer (its width while folded). The type
      // button grows with each type ticked, as its label does.
      const k = this.dataset.rpItem ?? this.dataset.rpMeasure ?? ''
      return (WIDTHS[k] ?? 0) + (k === 'type' ? typeExtra : 0) + (k === 'view' ? viewExtra : 0)
    },
  })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
    configurable: true,
    get(this: HTMLElement) {
      return this.classList.contains('rp-home-viewbar__row') ? rowWidth : 0
    },
  })
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private cb: (entries: unknown[], observer: unknown) => void) {}
      observe() {
        this.cb([], this)
      }
      unobserve() {}
      disconnect() {}
    },
  )
})
afterAll(() => {
  delete (HTMLElement.prototype as { offsetWidth?: number }).offsetWidth
  delete (HTMLElement.prototype as { clientWidth?: number }).clientWidth
  vi.unstubAllGlobals()
})
const rowKeys = () => [...document.querySelectorAll<HTMLElement>('.rp-home-viewbar__row > [data-rp-item]')].map((e) => e.dataset.rpItem)

describe('HomeViewBar', () => {
  afterEach(cleanup)

  afterEach(() => {
    rowWidth = 1200
    typeExtra = 0
    viewExtra = 0
  })

  it('is one toolbar row: view, type, date, filter on the left; count, sort and mode on the right', () => {
    bar(DEFAULT_VIEW, false)
    expect(rowKeys()).toEqual([...ROW_ITEMS])
    expect(screen.getByRole('button', { name: 'View' })).toBeTruthy()
    // The date is a button until it is opened, never a wide start-to-end input on the row.
    expect(screen.queryByPlaceholderText('homeView.date.label')).toBeNull()
    expect(screen.getByRole('button', { name: 'homeView.date.label' })).toBeTruthy()
    expect(screen.getByText('homeView.count:12')).toBeTruthy()
  })

  it('never needs a second line at 768 px and up: controls fold into the filter panel instead', async () => {
    for (const w of [1280, 1024, 900, 768]) {
      rowWidth = w - 80
      bar(DEFAULT_VIEW, false)
      const shown = rowKeys()
      // Every control counts, the count included: it is never cut.
      const used = shown.reduce((sum, k) => sum + WIDTHS[k!], 0) + GAP * (shown.length - 1)
      expect(used, `at ${w}`).toBeLessThanOrEqual(rowWidth)
      for (const k of ['view', 'filter', 'mode']) expect(shown, `at ${w}`).toContain(k)
      cleanup()
    }
    rowWidth = 450
    bar(DEFAULT_VIEW, false)
    expect(rowKeys()).toEqual(['view', 'filter', 'count', 'mode'])
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filter' }))
    const panel = document.querySelector('.rp-home-panel') as HTMLElement
    for (const h of ['home.type', 'homeView.date.label', 'home.sort']) expect(within(panel).getByText(h)).toBeTruthy()
  })

  it('measures a folded control as it is now, without bringing it back to the row', async () => {
    // Only the type is folded; ticking a type in the panel widens its label.
    const all = Object.values(WIDTHS).reduce((x, y) => x + y, 0) + GAP * 6
    rowWidth = all - 1
    const view: HomeView = { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, types: ['A'] } }
    render(<LiveBar initial={view} />)
    expect(rowKeys()).not.toContain('type')
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filter (1)' }))
    // The row has room for the type's old label but not for the wider one ticking B gives it: it
    // stays folded, and the checkbox just ticked keeps the focus (its section is not remounted).
    rowWidth = all + 20
    typeExtra = 40
    const b = screen.getByRole('checkbox', { name: 'B' })
    await userEvent.click(b)
    expect((b as HTMLInputElement).checked).toBe(true)
    expect(rowKeys()).not.toContain('type')
    expect(document.activeElement).toBe(b)
    // Unticked, the label is short again and there is room: it comes back to the row.
    typeExtra = 0
    await userEvent.click(b)
    expect(rowKeys()).toContain('type')
  })

  it('gives the view name the width once nothing is left to fold, rather than overflowing', () => {
    rowWidth = 300
    bar(DEFAULT_VIEW, false)
    expect(rowKeys()).toEqual(['view', 'filter', 'count', 'mode'])
    expect(document.querySelector('.rp-home-viewbar__row--tight')).toBeTruthy()
    rowWidth = 1200
    cleanup()
    bar(DEFAULT_VIEW, false)
    expect(document.querySelector('.rp-home-viewbar__row--tight')).toBeNull()
  })

  it('lets a folded sort come back once the view gets shorter again, even from a tight row', async () => {
    // Everything but the sort fits; a modified view (its inline revert and save) pushes it out.
    const all = Object.values(WIDTHS).reduce((x, y) => x + y, 0) + GAP * 6
    // A little room to spare: a control comes back only with a few pixels in hand.
    rowWidth = all - WIDTHS.type - WIDTHS.date - 2 * GAP + 10
    viewExtra = 150
    render(<LiveBar initial={DEFAULT_VIEW} />)
    expect(rowKeys()).not.toContain('sort')
    expect(document.querySelector('.rp-home-viewbar__row--tight')).toBeTruthy()
    // Saved: the inline buttons go. Any re-render now finds room for the sort.
    viewExtra = 0
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filter' }))
    expect(rowKeys()).toContain('sort')
    expect(document.querySelector('.rp-home-viewbar__row--tight')).toBeNull()
  })

  it('shows each section once in the phone drawer after the row had folded controls', async () => {
    rowWidth = 450
    const { rerender } = render(<LiveBar initial={DEFAULT_VIEW} />)
    expect(rowKeys()).toEqual(['view', 'filter', 'count', 'mode'])
    rerender(<LiveBar initial={DEFAULT_VIEW} narrow />)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort' }))
    const drawer = await screen.findByRole('dialog')
    for (const h of ['home.type', 'homeView.date.label', 'home.sort']) expect(within(drawer).getAllByText(h)).toHaveLength(1)
  })

  it('folds the type first, then the date, then the sort', () => {
    // The count keeps its whole text ("共 1234 只" is never cut to "234 只"): it takes its width too.
    const all = Object.values(WIDTHS).reduce((a, b) => a + b, 0) + GAP * 6
    expect(fitLevel(WIDTHS, all, GAP)).toBe(0)
    expect(fitLevel(WIDTHS, all - 1, GAP)).toBe(1)
    expect(fitLevel(WIDTHS, all - WIDTHS.type - GAP - 1, GAP)).toBe(2)
    expect(fitLevel(WIDTHS, all - WIDTHS.type - WIDTHS.date - 2 * GAP - 1, GAP)).toBe(3)
    expect(fitLevel(WIDTHS, 10, GAP)).toBe(3)
  })

  it('shows a picked date on its button and opens the range picker with its presets', async () => {
    const view: HomeView = { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, date: { days: 30 } } }
    bar(view, false)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.date.label: homeView.date.lastDays:30' }))
    expect(await screen.findByPlaceholderText('homeView.date.label')).toBeTruthy()
    // The calendar opens with the popover, its own presets beside it; no second preset control.
    expect((await screen.findAllByText('homeView.date.lastDays:7')).length).toBe(1)
    expect(screen.queryByText('homeView.date.any')).toBeNull()
  })

  it('closes the date popover once a preset is picked', async () => {
    const onChange = bar(DEFAULT_VIEW, false)
    await userEvent.click(screen.getByRole('button', { name: 'homeView.date.label' }))
    await userEvent.click(await screen.findByText('homeView.date.lastDays:7'))
    expect(onChange.mock.lastCall![0](DEFAULT_VIEW).filters.date).toEqual({ days: 7 })
    await waitFor(() => expect(document.querySelector('.ant-popover:not(.ant-popover-hidden) .rp-home-date-pop')).toBeNull())
  })

  it('sorts from one dropdown that holds the column and the direction', async () => {
    const onChange = bar(DEFAULT_VIEW, false)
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

  it('shows the display modes as icons, each named for assistive technology and the pointer', () => {
    bar(DEFAULT_VIEW, false)
    const modes = screen.getByRole('radiogroup', { name: 'homeView.mode.label' })
    for (const m of ['cards', 'table', 'list']) {
      const label = `homeView.mode.${m}`
      expect(within(modes).getByTitle(label)).toBeTruthy()
      expect(within(modes).getByText(label).classList.contains('rp-sr-only')).toBe(true)
    }
  })

  it('keeps the primary row short and puts the other filters in one panel behind a button that counts them', async () => {
    const view: HomeView = { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, fav: true, kind: 'K' }, conds: [{ item: 'tp', op: 'gt', v: '10' }] }
    const onChange = bar(view, false, vi.fn(), ['K', 'L'], [{ value: 'a', label: 'Va' }, { value: 'b', label: 'Vb' }])
    // The primary row: type, date, sort and mode. The rest waits behind the button.
    expect(screen.getByRole('button', { name: /home.type/ })).toBeTruthy()
    expect(screen.queryByRole('switch', { name: 'homeView.favOnly' })).toBeNull()
    expect(screen.queryByRole('combobox', { name: 'home.category' })).toBeNull()
    expect(screen.queryByText('Vb')).toBeNull()
    expect(screen.queryByText('homeView.cond.title')).toBeNull()
    expect(screen.queryByText('homeView.fields')).toBeNull()
    // The hidden filters in use are counted on the button and still shown as chips.
    const more = screen.getByRole('button', { name: 'homeView.filter (3)' })
    expect(more.getAttribute('aria-expanded')).toBe('false')
    expect(more.getAttribute('aria-controls')).toBeNull()
    expect(document.querySelectorAll('.rp-home-chip')).toHaveLength(3)
    await userEvent.click(more)
    expect(more.getAttribute('aria-expanded')).toBe('true')
    const panel = document.querySelector('.rp-home-panel') as HTMLElement
    expect(more.getAttribute('aria-controls')).toBe(panel.id)
    expect(within(panel).getByRole('combobox', { name: 'home.category' })).toBeTruthy()
    expect(within(panel).getByText('Vb')).toBeTruthy()
    expect(within(panel).getByRole('button', { name: 'homeView.cond.add' })).toBeTruthy()
    expect(within(panel).getByText('homeView.fields')).toBeTruthy()
    await userEvent.click(within(panel).getByRole('switch', { name: 'homeView.favOnly' }))
    expect(onChange.mock.lastCall![0](view)).toEqual({ ...view, filters: { ...view.filters, fav: false } })
  })

  it('folds the filters and the sort into a drawer on a phone, behind a button that counts them', async () => {
    const view: HomeView = { ...DEFAULT_VIEW, filters: { ...DEFAULT_VIEW.filters, types: ['A'], fav: true } }
    const onChange = bar(view, true)
    expect(screen.queryByRole('button', { name: /home.type/ })).toBeNull()
    expect(rowKeys()).toEqual(['view', 'filter', 'mode'])
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort (2)' }))
    const drawer = document.querySelector('.rp-home-drawer') as HTMLElement
    expect(within(drawer).getByRole('button', { name: 'homeView.showCount:12' })).toBeTruthy()
    await userEvent.click(within(drawer).getByRole('switch', { name: 'homeView.favOnly' }))
    expect(onChange.mock.lastCall![0](view)).toEqual({ ...view, filters: { ...view.filters, fav: false } })
  })
})
