import { useId, useState, type CSSProperties, type ReactNode } from 'react'
import { Alert, Badge, Button, ConfigProvider, DatePicker, Drawer, Dropdown, Flex, Segmented, Select, Switch, Tag, type MenuProps } from 'antd'
import {
  AppstoreOutlined,
  BarsOutlined,
  DownOutlined,
  CheckOutlined,
  FilterOutlined,
  TableOutlined,
} from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import dayjs, { type Dayjs } from 'dayjs'
import type { PreparedCards } from '../lib/cardFields'
import { DATE_PRESETS, DEFAULT_SORT, activeFilterCount, type HomeDate, type HomeFilters, type HomeMode, type HomeView } from '../lib/homeView'
import { condIsLive, type HomeCond } from '../lib/homeConds'
import { CondEditor, FieldsPicker, condText } from './HomeViewControls'
import Expand from './Expand'

const { RangePicker } = DatePicker

// The home view's controls (ADR 0055): one bar, the saved views' tabs on the left (the `tabs` slot)
// and, in the tab bar's extra content on the right, the filter button and the display mode (on a
// phone those two take a row of their own under the tabs, which keep the full width). Every
// filter and the sort are in one panel behind the filter button; it unfolds under the bar on a wider
// screen and is part of the bottom drawer on a phone. The filters in use, and a sort other than the
// default (newest report first), show as removable chips on their own line under the bar and count
// on the filter button; a note says what a live sort or condition covers.

/** Whether the view sorts some other way than the default, newest report first. */
export const sortChanged = (v: HomeView) => v.sort.key !== DEFAULT_SORT.key || v.sort.dir !== DEFAULT_SORT.dir

export interface HomeViewBarProps {
  view: HomeView
  /** The saved views' tabs, given the bar's controls for their tab bar's extra content. */
  tabs?: (extra: ReactNode) => ReactNode
  /** Called with an update rather than a view, so two changes in quick succession both land. */
  onChange: (update: (view: HomeView) => HomeView) => void
  types: string[]
  kinds: string[]
  versions: { value: string; label: string }[]
  cards: PreparedCards
  /** The search keyword, shown as a chip; it is part of the address, not of the view. */
  keyword: string
  onClearKeyword: () => void
  /** Clears the filters and the keyword in one step (one history entry). */
  onClearAll: () => void
  /** How many favourites the reader has, shown on the "only favourites" toggle once known. */
  favCount?: number
  /** Set while a live sort or condition is on: how many cards its live range holds. */
  liveRange?: { count: number; days: number; max: number } | null
  /** The panel date, which the date presets count back from. */
  today: string
  narrow: boolean
  /** How many cards the view shows, on the phone drawer's "show N" button. */
  total?: number
}

export function dateLabel(d: HomeDate, t: TFunction): string {
  if (!d) return ''
  if ('days' in d) return t('homeView.date.lastDays', { count: d.days })
  return `${d.from || '…'} ~ ${d.to || '…'}`
}

/** The dates a preset covers, today included. */
export function presetRange(days: number, today: string): [Dayjs, Dayjs] {
  const end = today ? dayjs(today) : dayjs()
  return [end.subtract(days - 1, 'day'), end]
}

/** A picked range, kept as a preset when it is one, so a saved "last 7 days" moves with the calendar. */
export function dateFromRange(from: string, to: string, today: string): HomeDate {
  if (!from && !to) return null
  for (const d of DATE_PRESETS) {
    const [a, b] = presetRange(d, today)
    if (from === a.format('YYYY-MM-DD') && to === b.format('YYYY-MM-DD')) return { days: d }
  }
  return { from, to }
}

export default function HomeViewBar(props: HomeViewBarProps) {
  const { view, onChange, tabs, types, kinds, versions, cards, keyword, onClearKeyword, onClearAll, favCount, liveRange, narrow, total, today } = props
  const { t } = useTranslation()
  const [drawer, setDrawer] = useState(false)
  const [more, setMore] = useState(false)
  const panelId = useId()

  const f = view.filters
  const setFilters = (patch: Partial<HomeFilters>) => onChange((v) => ({ ...v, filters: { ...v.filters, ...patch } }))
  // What is set behind the filter button, a changed sort included: its badge, since the panel may be closed.
  const count = activeFilterCount(view) + (sortChanged(view) ? 1 : 0)
  const modeOptions: { value: HomeMode; label: string; icon: ReactNode }[] = [
    { value: 'cards', label: t('homeView.mode.cards'), icon: <AppstoreOutlined /> },
    { value: 'table', label: t('homeView.mode.table'), icon: <TableOutlined /> },
    { value: 'list', label: t('homeView.mode.list'), icon: <BarsOutlined /> },
  ]
  // Icon-only, at the filter button's size. The icon is the whole visible label (antd's icon slot adds a
  // gap after it, which pushes the icon off the thumb's centre); the name is kept for assistive
  // technology and the pointer (guidelines). The track takes a fill that shows on the page background,
  // as a CSS variable so it follows a theme switch at once.
  const modes = (
    <ConfigProvider theme={{ components: { Segmented: { trackBg: 'var(--ant-color-fill-secondary)' } } }}>
      <Segmented<HomeMode>
        className="rp-home-modes"
        aria-label={t('homeView.mode.label')}
        value={view.mode}
        onChange={(mode) => onChange((v) => ({ ...v, mode }))}
        options={modeOptions.map((m) => ({
          value: m.value,
          label: (
            <>
              {m.icon}
              <span className="rp-sr-only">{m.label}</span>
            </>
          ),
          title: m.label,
        }))}
      />
    </ConfigProvider>
  )

  const sortOptions = [
    { value: 'date', label: t('homeView.col.date') },
    { value: 'name', label: t('homeView.col.name') },
    { value: 'symbol', label: t('homeView.col.symbol') },
    ...(cards.quote ? [{ value: 'price', label: t('homeView.col.price') }, { value: 'change', label: t('homeView.col.change') }] : []),
    ...cards.items.map((p) => ({ value: `item:${p.item.id}`, label: p.item.label ?? p.item.id })),
  ]
  // The column the view really sorts by, even one this page offers no option for (an item since
  // removed, prices not answered yet): named by its key, and kept when only the direction changes.
  const sortValue = view.sort.key
  const sortLabel = sortOptions.find((o) => o.value === sortValue)?.label ?? sortValue.replace(/^item:/, '')
  const dirLabel = t(view.sort.dir === 'asc' ? 'homeView.sort.asc' : 'homeView.sort.desc')
  const check = (on: boolean) => <CheckOutlined className={on ? 'rp-home-vpick__check' : 'rp-home-vpick__check rp-home-vpick__check--off'} />
  const sortMenu: MenuProps = {
    // One selected item (the column), so the menu closes on a pick and the column is announced as
    // selected; the direction is marked with a check.
    selectable: true,
    selectedKeys: [`k:${sortValue}`],
    items: [
      { type: 'group', key: 'g:key', label: t('home.sort'), children: sortOptions.map((o) => ({ key: `k:${o.value}`, label: o.label })) },
      { type: 'divider' },
      { key: 'dir:asc', icon: check(view.sort.dir === 'asc'), label: t('homeView.sort.asc') },
      { key: 'dir:desc', icon: check(view.sort.dir === 'desc'), label: t('homeView.sort.desc') },
    ],
    onClick: ({ key }) => {
      if (key.startsWith('dir:')) {
        const dir = key.slice(4) as 'asc' | 'desc'
        onChange((v) => ({ ...v, sort: { key: v.sort.key, dir } }))
        return
      }
      const k = key.slice(2)
      onChange((v) => ({ ...v, sort: { key: k, dir: v.sort.key === k ? v.sort.dir : k === 'name' || k === 'symbol' ? 'asc' : 'desc' } }))
    },
  }
  const sortButton = (
    <Button className="rp-home-sort" aria-label={`${t('home.sort')}: ${sortLabel}, ${dirLabel}`} block>
      <span className="rp-home-sort__label">{sortLabel}</span>
      <span aria-hidden>{view.sort.dir === 'asc' ? '↑' : '↓'}</span>
      <DownOutlined className="rp-home-caret" />
    </Button>
  )
  const sortControls = (
    <Dropdown menu={sortMenu} trigger={['click']} placement="bottomRight">
      {sortButton}
    </Dropdown>
  )

  // One searchable multiple select at any count (up to 50 types): it stays one row high however many
  // types exist, and the chips under the bar already spell out every type chosen.
  const typeList = (
    <Select<string[]>
      mode="multiple"
      className="rp-home-type-select"
      aria-label={t('home.type')}
      allowClear
      showSearch={{ optionFilterProp: 'label' }}
      maxTagCount="responsive"
      value={f.types}
      placeholder={t('homeView.allTypes')}
      options={types.map((x) => ({ value: x, label: x }))}
      onChange={(v) => setFilters({ types: v })}
      style={{ width: '100%' }}
    />
  )
  const rangeValue: [Dayjs | null, Dayjs | null] | null = !f.date
    ? null
    : 'days' in f.date
      ? presetRange(f.date.days, today)
      : [f.date.from ? dayjs(f.date.from) : null, f.date.to ? dayjs(f.date.to) : null]
  const pickerProps = {
    className: f.date ? 'rp-home-date rp-home-filter--on' : 'rp-home-date',
    'aria-label': t('homeView.date.label'),
    placeholder: [t('homeView.date.label'), t('homeView.date.end')] as [string, string],
    value: rangeValue,
    presets: DATE_PRESETS.map((d) => ({ label: t('homeView.date.lastDays', { count: d }), value: presetRange(d, today) })),
    onChange: (r: [Dayjs | null, Dayjs | null] | null) =>
      setFilters({ date: dateFromRange(r?.[0]?.format('YYYY-MM-DD') ?? '', r?.[1]?.format('YYYY-MM-DD') ?? '', today) }),
    allowEmpty: [true, true] as [boolean, boolean],
    style: { width: '100%' },
  }
  // In the filter panel and the phone drawer the calendar opens on the page as usual.
  const datePicker = <RangePicker {...pickerProps} presets={narrow ? undefined : pickerProps.presets} inputReadOnly={narrow} />
  // On a phone the presets are a Segmented control above the picker: the picker's side panel does not
  // fit a 375 px screen beside its calendar. Elsewhere the picker's own presets are the presets.
  const presetValue = f.date && 'days' in f.date ? String(f.date.days) : f.date ? '' : '0'
  const datePresets = (
    <Segmented
      block
      value={presetValue}
      onChange={(v) => setFilters({ date: v === '0' ? null : { days: Number(v) } })}
      // Short labels: the four share one row on a 320 px screen (guidelines).
      options={[
        { value: '0', label: t('homeView.date.anyShort'), title: t('homeView.date.any') },
        ...DATE_PRESETS.map((d) => ({ value: String(d), label: t('homeView.date.days', { count: d }), title: t('homeView.date.lastDays', { count: d }) })),
      ]}
    />
  )
  const kindSelect = kinds.length > 0 && (
    <Select
      aria-label={t('home.category')}
      allowClear
      showSearch={{ optionFilterProp: 'label' }}
      value={f.kind || undefined}
      placeholder={t('homeView.allKinds')}
      options={kinds.map((k) => ({ value: k, label: k }))}
      onChange={(v) => setFilters({ kind: v ?? '' })}
      popupMatchSelectWidth={false}
      style={{ minWidth: 104 }}
    />
  )
  const versionSelect = versions.length > 0 && versions.length <= 3 ? (
    <Segmented
      className="rp-home-version"
      aria-label={t('home.version')}
      block={narrow}
      value={f.version}
      onChange={(v) => setFilters({ version: v })}
      options={[{ value: '', label: t('homeView.allVersions') }, ...versions]}
    />
  ) : versions.length > 0 && (
    <Select
      aria-label={t('home.version')}
      allowClear
      showSearch={{ optionFilterProp: 'label' }}
      value={f.version || undefined}
      placeholder={t('homeView.allVersions')}
      options={versions}
      onChange={(v) => setFilters({ version: v ?? '' })}
      popupMatchSelectWidth={false}
      style={{ minWidth: 104 }}
    />
  )
  const favLabel = favCount === undefined ? t('homeView.favOnly') : `${t('homeView.favOnly')} (${favCount})`
  const addCond = (c: HomeCond) => onChange((v) => ({ ...v, conds: [...v.conds, c] }))
  const condEditor = <CondEditor key={cards.items.length} cards={cards} onAdd={addCond} />
  const fieldsPicker = <FieldsPicker cards={cards} items={view.items} onChange={(items) => onChange((v) => ({ ...v, items }))} />
  // The panel: one element for the unfolding panel and the phone drawer.
  const dateBody = narrow ? <Flex vertical gap={8} className="rp-home-date-body">{datePresets}{datePicker}</Flex> : datePicker
  const morePanel = (
    <div className="rp-home-panel" id={panelId} style={{ '--rp-home-panel-rows': 4 + (kindSelect ? 1 : 0) + (versionSelect ? 1 : 0) } as CSSProperties}>
      <section className="rp-home-sec"><h4>{t('home.type')}</h4>{typeList}</section>
      <section className="rp-home-sec"><h4>{t('homeView.date.label')}</h4>{dateBody}</section>
      <section className="rp-home-sec"><h4>{t('home.sort')}</h4>{sortControls}</section>
      {kindSelect && <section className="rp-home-sec"><h4>{t('home.category')}</h4>{kindSelect}</section>}
      {versionSelect && <section className="rp-home-sec"><h4>{t('home.version')}</h4>{versionSelect}</section>}
      <section className="rp-home-sec rp-home-sec--inline">
        <h4>{favLabel}</h4>
        <Switch checked={f.fav} onChange={(fav) => setFilters({ fav })} aria-label={favLabel} />
      </section>
      <section className="rp-home-sec rp-home-sec--cond"><h4>{t('homeView.cond.title')}</h4>{condEditor}</section>
      <section className="rp-home-sec rp-home-sec--fields"><h4>{t('homeView.fields')}</h4>{fieldsPicker}</section>
    </div>
  )

  const chips: { key: string; text: string; live?: boolean; clear: () => void }[] = []
  if (sortChanged(view))
    chips.push({
      key: 'sort',
      text: `${t('home.sort')}: ${sortLabel} ${view.sort.dir === 'asc' ? '↑' : '↓'}`,
      clear: () => onChange((v) => ({ ...v, sort: DEFAULT_SORT })),
    })
  if (keyword) chips.push({ key: 'q', text: t('homeView.chip.keyword', { q: keyword }), clear: onClearKeyword })
  if (f.types.length) chips.push({ key: 'types', text: `${t('home.type')}: ${f.types.join(t('common.listSeparator'))}`, clear: () => setFilters({ types: [] }) })
  if (f.date) chips.push({ key: 'date', text: `${t('homeView.date.label')}: ${dateLabel(f.date, t)}`, clear: () => setFilters({ date: null }) })
  if (f.kind) chips.push({ key: 'kind', text: `${t('home.category')}: ${f.kind}`, clear: () => setFilters({ kind: '' }) })
  if (f.version) chips.push({ key: 'version', text: `${t('home.version')}: ${versions.find((v) => v.value === f.version)?.label ?? f.version}`, clear: () => setFilters({ version: '' }) })
  if (f.fav) chips.push({ key: 'fav', text: t('homeView.favOnly'), clear: () => setFilters({ fav: false }) })
  view.conds.forEach((c, i) =>
    chips.push({
      key: `c${i}:${JSON.stringify(c)}`,
      text: condText(c, cards, t),
      live: condIsLive(c, cards),
      clear: () => onChange((v) => ({ ...v, conds: v.conds.filter((_, j) => j !== i) })),
    }),
  )

  const chipRow = chips.length > 0 && (
    <Flex wrap gap={8} align="center" className="rp-home-chips" aria-label={t('homeView.activeFilters')}>
      {chips.map((c) => (
        <Tag
          key={c.key}
          className="rp-home-chip"
          color="blue"
          closable
          onClose={(e) => {
            e.preventDefault()
            c.clear()
          }}
          closeIcon={<span aria-label={t('homeView.chip.remove', { name: c.text })}>×</span>}
        >
          <span className="rp-home-chip__text" title={c.text}>{c.text}</span>
          {c.live && <span className="rp-home-chip__live">{t('homeView.cond.liveBadge')}</span>}
        </Tag>
      ))}
      <Button type="link" size="small" onClick={onClearAll}>{t('homeView.clearAll')}</Button>
    </Flex>
  )
  const liveConds = view.conds.some((c) => condIsLive(c, cards))
  const note = liveRange && (
    <Alert
      type="info"
      showIcon
      className="rp-home-live-note"
      title={`${t(liveConds ? 'homeView.liveNote.cond' : 'homeView.liveNote.sort', { count: liveRange.count, days: liveRange.days, max: liveRange.max })} ${t('homeView.liveNote.stored')}`}
    />
  )

  if (narrow) {
    // A phone has no width to share: the tabs (and their ⋯ menu) take a row of their own, and the
    // filter and the display mode the row under them.
    const phoneTools = (
      <div className="rp-home-viewbar__extra rp-home-viewbar__tools">
        <span data-rp-item="filter" className="rp-home-item">
          <Badge count={count} size="small">
            <Button icon={<FilterOutlined />} onClick={() => setDrawer(true)} aria-label={count ? `${t('homeView.filtersAndSort')} (${count})` : t('homeView.filtersAndSort')}>
              <span className="rp-home-filter-text">{t('homeView.filter')}</span>
            </Button>
          </Badge>
        </span>
        <span data-rp-item="mode" className="rp-home-item">{modes}</span>
      </div>
    )
    return (
      <div className="rp-home-viewbar">
        {tabs && <div className="rp-home-viewbar__row">{tabs(null)}</div>}
        {phoneTools}
        {chipRow}
        {note}
        <Drawer
          placement="bottom"
          open={drawer}
          onClose={() => setDrawer(false)}
          title={t('homeView.filtersAndSort')}
          size="auto"
          className="rp-home-drawer"
          // As tall as its content, never taller than the screen: the header and footer stay in view
          // and the sections between them scroll, without scrolling the page behind.
          styles={{
            section: { maxHeight: '90dvh' },
            body: { paddingTop: 4, overflowY: 'auto', overscrollBehavior: 'contain' },
          }}
          footer={
            <div className="rp-home-drawer__footer">
              <Button disabled={!count} onClick={onClearAll}>{t('homeView.clearAll')}</Button>
              <Button type="primary" onClick={() => setDrawer(false)}>
                {total === undefined ? t('common.done') : t('homeView.showCount', { count: total })}
              </Button>
            </div>
          }
        >
          {morePanel}
        </Drawer>
      </div>
    )
  }

  const moreLabel = count ? `${t('homeView.filter')} (${count})` : t('homeView.filter')
  const extra = (
    <div className="rp-home-viewbar__extra">
      <span data-rp-item="filter" className="rp-home-item">
        <Badge count={count} size="small">
          <Button
            icon={<FilterOutlined />}
            className={count ? 'rp-home-more rp-home-filter--on' : 'rp-home-more'}
            aria-expanded={more}
            // The panel is unmounted while closed: name it only while it is there.
            aria-controls={more ? panelId : undefined}
            aria-label={moreLabel}
            onClick={() => setMore((o) => !o)}
          >
            {t('homeView.filter')} <DownOutlined className={more ? 'rp-home-caret rp-home-caret--up' : 'rp-home-caret'} />
          </Button>
        </Badge>
      </span>
      <span data-rp-item="mode" className="rp-home-item">{modes}</span>
    </div>
  )
  return (
    <div className="rp-home-viewbar">
      <div className="rp-home-viewbar__row">{tabs ? tabs(extra) : extra}</div>
      <Expand open={more}>{morePanel}</Expand>
      {chipRow}
      {note}
    </div>
  )
}
