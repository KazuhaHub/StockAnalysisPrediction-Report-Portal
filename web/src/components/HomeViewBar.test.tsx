import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import HomeViewBar from './HomeViewBar'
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
    <HomeViewBar view={view} onChange={onChange} types={['A', 'B']} kinds={kinds} versions={versions} cards={cards} keyword="" onClearKeyword={() => {}} onClearAll={() => {}} narrow={narrow} total={12} today="2026-12-18" />,
  )
  return onChange
}

describe('HomeViewBar', () => {
  afterEach(cleanup)

  it('offers every card item, the price and the change as a sort, and starts text columns ascending', async () => {
    const onChange = bar(DEFAULT_VIEW, false)
    await userEvent.click(screen.getByRole('combobox', { name: 'home.sort' }))
    for (const label of ['homeView.col.price', 'homeView.col.change', 'Target']) expect(screen.getByTitle(`home.sort: ${label}`)).toBeTruthy()
    await userEvent.click(screen.getByTitle('home.sort: homeView.col.name'))
    expect(onChange.mock.lastCall![0](DEFAULT_VIEW)).toEqual({ ...DEFAULT_VIEW, sort: { key: 'name', dir: 'asc' } })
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
    const more = screen.getByRole('button', { name: 'homeView.moreFilters (3)' })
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
    await userEvent.click(screen.getByRole('button', { name: 'homeView.filtersAndSort (2)' }))
    const drawer = document.querySelector('.rp-home-drawer') as HTMLElement
    expect(within(drawer).getByRole('button', { name: 'homeView.showCount:12' })).toBeTruthy()
    await userEvent.click(within(drawer).getByRole('switch', { name: 'homeView.favOnly' }))
    expect(onChange.mock.lastCall![0](view)).toEqual({ ...view, filters: { ...view.filters, fav: false } })
  })
})
