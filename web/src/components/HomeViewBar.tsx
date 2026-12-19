import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Alert, Badge, Button, Checkbox, DatePicker, Drawer, Dropdown, Flex, Popover, Segmented, Select, Switch, Tag, type MenuProps } from 'antd'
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
import { DATE_PRESETS, activeFilterCount, type HomeDate, type HomeFilters, type HomeMode, type HomeView } from '../lib/homeView'
import { condIsLive, type HomeCond } from '../lib/homeConds'
import { CondEditor, FieldsPicker, condText } from './HomeViewControls'
import Expand from './Expand'

const { RangePicker } = DatePicker

// The home view's controls (ADR 0055): one toolbar row that never wraps. On the left the saved view
// (the `lead` slot), the report type, the date and the filter button; on the right the count, the sort
// and the display mode. When the row does not fit, the report type, then the date, then the sort move
// into the filter panel; the view, the filter button and the mode always stay. The panel holds
// everything else (category, edition, only favourites, the field conditions and the item picker) and
// is the same element in both places: it unfolds under the row on a wider screen and is part of the
// bottom drawer on a phone. The active filters stay on screen as removable chips under the row whether
// the panel is open or not, and a note says what a live sort or condition covers.

/** The toolbar row, in order. */
export const ROW_ITEMS = ['view', 'type', 'date', 'filter', 'count', 'sort', 'mode'] as const
type RowItem = (typeof ROW_ITEMS)[number]
/** What leaves the row first when it does not fit. */
export const FOLD_ORDER = ['type', 'date', 'sort'] as const
const ROW_GAP = 8
const UNFOLD_SLACK = 4

/**
 * How many controls of FOLD_ORDER must leave the row for the rest to fit in `avail` pixels.
 */
export function fitLevel(widths: Partial<Record<string, number>>, avail: number, gap: number): number {
  for (let n = 0; n < FOLD_ORDER.length; n++) {
    const gone = FOLD_ORDER.slice(0, n) as readonly string[]
    const shown = ROW_ITEMS.filter((k) => !gone.includes(k))
    const need = shown.reduce((sum, k) => sum + (widths[k] ?? 0), 0) + gap * (shown.length - 1)
    if (need <= avail) return n
  }
  return FOLD_ORDER.length
}

export interface HomeViewBarProps {
  view: HomeView
  /** The saved-view dropdown, the row's first control. */
  lead?: ReactNode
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
  /** How many cards the view shows: on the row, and on the phone drawer's "show N" button. */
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
  const { view, onChange, lead, types, kinds, versions, cards, keyword, onClearKeyword, onClearAll, favCount, liveRange, narrow, total, today } = props
  const { t } = useTranslation()
  const [drawer, setDrawer] = useState(false)
  const [more, setMore] = useState(false)
  const [dateOpen, setDateOpen] = useState(false)
  const panelId = useId()

  // Fit the row: measure each control and fold from FOLD_ORDER until the rest fits. The foldable
  // controls are measured in an invisible copy (the sizer), so a folded one is measured with its
  // current label without coming back to the row. Re-measured on every render, since labels change
  // with the view, and whenever the row's width changes.
  const rowRef = useRef<HTMLDivElement>(null)
  const widths = useRef<Partial<Record<string, number>>>({})
  const [level, setLevel] = useState(0)
  const tight = !narrow && level === FOLD_ORDER.length
  const fit = () => {
    const row = rowRef.current
    if (!row || narrow) return
    const sizer = row.querySelector<HTMLElement>(':scope > .rp-home-viewbar__sizer')
    row.querySelectorAll<HTMLElement>(':scope > [data-rp-item], :scope > .rp-home-viewbar__sizer > [data-rp-measure]').forEach((e) => {
      const k = (e.dataset.rpItem ?? e.dataset.rpMeasure) as string
      let w = e.offsetWidth
      // A tight row lets the view's button shrink, so its natural width is read from a copy laid out
      // in the sizer, where nothing shrinks; always, so it is never a stale number.
      if (k === 'view' && sizer) {
        const copy = e.cloneNode(true) as HTMLElement
        sizer.appendChild(copy)
        w = copy.offsetWidth
        copy.remove()
      }
      if (w) widths.current[k] = w
    })
    // A row not laid out yet (hidden, or a test without layout) has no width to fit.
    // Bringing a control back takes a few pixels to spare, so a measuring difference of a pixel or two
    // cannot fold and unfold it on every render.
    setLevel((l) => {
      if (!row.clientWidth) return 0
      const next = fitLevel(widths.current, row.clientWidth, ROW_GAP)
      return next < l ? Math.max(next, fitLevel(widths.current, row.clientWidth - UNFOLD_SLACK, ROW_GAP)) : next
    })
  }
  useLayoutEffect(fit)
  useEffect(() => {
    const row = rowRef.current
    if (narrow || !row || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => fit())
    ro.observe(row)
    return () => ro.disconnect()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [narrow])
  // On a phone nothing is on a row to fold from: the drawer holds every section, once.
  const folded = (k: RowItem) => !narrow && (FOLD_ORDER.slice(0, level) as readonly RowItem[]).includes(k)
  // The date popover belongs to the button on the row: once that folds, it is closed for good.
  const dateFolded = folded('date')
  useEffect(() => {
    if (dateFolded) setDateOpen(false)
  }, [dateFolded])
  const f = view.filters
  const setFilters = (patch: Partial<HomeFilters>) => onChange((v) => ({ ...v, filters: { ...v.filters, ...patch } }))
  const count = activeFilterCount(view)
  // What the panel holds that is in use: shown on its button, since the panel may be closed.
  const hiddenCount =
    (view.filters.kind ? 1 : 0) +
    (view.filters.version ? 1 : 0) +
    (view.filters.fav ? 1 : 0) +
    view.conds.length +
    (folded('type') && view.filters.types.length ? 1 : 0) +
    (folded('date') && view.filters.date ? 1 : 0)

  const modeOptions: { value: HomeMode; label: string; icon: ReactNode }[] = [
    { value: 'cards', label: t('homeView.mode.cards'), icon: <AppstoreOutlined /> },
    { value: 'table', label: t('homeView.mode.table'), icon: <TableOutlined /> },
    { value: 'list', label: t('homeView.mode.list'), icon: <BarsOutlined /> },
  ]
  const modes = (
    <Segmented<HomeMode>
      className="rp-home-modes"
      aria-label={t('homeView.mode.label')}
      value={view.mode}
      onChange={(mode) => onChange((v) => ({ ...v, mode }))}
      options={modeOptions.map((m) => ({
        value: m.value,
        icon: m.icon,
        // Icon-only, its name kept for assistive technology and the pointer (guidelines).
        label: <span className="rp-sr-only">{m.label}</span>,
        title: m.label,
      }))}
    />
  )

  const sortOptions = [
    { value: 'date', label: t('homeView.col.date') },
    { value: 'name', label: t('homeView.col.name') },
    { value: 'symbol', label: t('homeView.col.symbol') },
    ...(cards.quote ? [{ value: 'price', label: t('homeView.col.price') }, { value: 'change', label: t('homeView.col.change') }] : []),
    ...cards.items.map((p) => ({ value: `item:${p.item.id}`, label: p.item.label ?? p.item.id })),
  ]
  const sortValue = sortOptions.some((o) => o.value === view.sort.key) ? view.sort.key : 'date'
  const sortLabel = sortOptions.find((o) => o.value === sortValue)?.label ?? ''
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
        onChange((v) => ({ ...v, sort: { key: sortValue, dir } }))
        return
      }
      const k = key.slice(2)
      onChange((v) => ({ ...v, sort: { key: k, dir: v.sort.key === k ? v.sort.dir : k === 'name' || k === 'symbol' ? 'asc' : 'desc' } }))
    },
  }
  const sortButton = (
    <Button className="rp-home-sort" aria-label={`${t('home.sort')}: ${sortLabel}, ${dirLabel}`} block={narrow}>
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

  const typeList = (
    <Checkbox.Group
      className="rp-home-type-list"
      value={f.types}
      onChange={(v) => setFilters({ types: v as string[] })}
      options={types.map((x) => ({ value: x, label: x }))}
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
      options={[{ value: '0', label: t('homeView.date.any') }, ...DATE_PRESETS.map((d) => ({ value: String(d), label: t('homeView.date.lastDays', { count: d }) }))]}
    />
  )
  const kindSelect = kinds.length > 0 && (
    <Select
      aria-label={t('home.category')}
      allowClear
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
  const dateText = f.date ? dateLabel(f.date, t) : t('homeView.date.label')
  const dateBody = narrow ? <Flex vertical gap={8} className="rp-home-date-body">{datePresets}{datePicker}</Flex> : datePicker
  // The row's date button opens the picker, calendar and presets at once, inside its popover; picking
  // a range (which closes the calendar) closes the popover too.
  const datePop = (
    <div className="rp-home-date-pop">
      <RangePicker
        {...pickerProps}
        open={dateOpen}
        // The calendar closes on a complete range or a preset, and so does the popover around it.
        onOpenChange={(o) => {
          if (!o) setDateOpen(false)
        }}
        getPopupContainer={(n) => n.parentElement ?? document.body}
      />
    </div>
  )
  const morePanel = (
    <div className="rp-home-panel" id={panelId}>
      {folded('type') && <section className="rp-home-sec"><h4>{t('home.type')}</h4>{typeList}</section>}
      {folded('date') && <section className="rp-home-sec"><h4>{t('homeView.date.label')}</h4>{dateBody}</section>}
      {folded('sort') && <section className="rp-home-sec"><h4>{t('home.sort')}</h4>{sortControls}</section>}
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
    return (
      <div className="rp-home-viewbar">
        <div className="rp-home-viewbar__row">
          <span data-rp-item="view" className="rp-home-item rp-home-item--view">{lead}</span>
          <span data-rp-item="filter" className="rp-home-item rp-home-item--end">
            <Badge count={count} size="small">
              <Button icon={<FilterOutlined />} onClick={() => setDrawer(true)} aria-label={count ? `${t('homeView.filtersAndSort')} (${count})` : t('homeView.filtersAndSort')}>
                <span className="rp-home-filter-text">{t('homeView.filter')}</span>
              </Button>
            </Badge>
          </span>
          <span data-rp-item="mode" className="rp-home-item">{modes}</span>
        </div>
        {chipRow}
        {note}
        <Drawer
          placement="bottom"
          open={drawer}
          onClose={() => setDrawer(false)}
          title={t('homeView.filtersAndSort')}
          size="auto"
          className="rp-home-drawer"
          styles={{ body: { paddingTop: 4 } }}
          footer={
            <div className="rp-home-drawer__footer">
              <Button disabled={!count} onClick={onClearAll}>{t('homeView.clearAll')}</Button>
              <Button type="primary" onClick={() => setDrawer(false)}>
                {total === undefined ? t('common.done') : t('homeView.showCount', { count: total })}
              </Button>
            </div>
          }
        >
          <section className="rp-home-sec">
            <h4>{t('home.type')}</h4>
            <Flex wrap gap={8}>
              {types.map((x) => (
                <Tag.CheckableTag key={x} className="rp-home-check" checked={f.types.includes(x)} onChange={(on) => setFilters({ types: on ? [...f.types, x] : f.types.filter((y) => y !== x) })}>
                  {x}
                </Tag.CheckableTag>
              ))}
            </Flex>
          </section>
          <section className="rp-home-sec">
            <h4>{t('homeView.date.label')}</h4>
            {dateBody}
          </section>
          <section className="rp-home-sec"><h4>{t('home.sort')}</h4>{sortControls}</section>
          {morePanel}
        </Drawer>
      </div>
    )
  }

  const moreLabel = hiddenCount ? `${t('homeView.filter')} (${hiddenCount})` : t('homeView.filter')
  const typeButton = (
    <Button className={f.types.length ? 'rp-home-filter--on' : undefined}>
      {f.types.length ? `${t('home.type')} (${f.types.length})` : t('home.type')} <DownOutlined className="rp-home-caret" />
    </Button>
  )
  const dateButton = (
    <Button className={f.date ? 'rp-home-filter--on' : undefined} aria-label={f.date ? `${t('homeView.date.label')}: ${dateText}` : dateText}>
      {dateText} <DownOutlined className="rp-home-caret" />
    </Button>
  )
  return (
    <div className="rp-home-viewbar">
      <div className={tight ? 'rp-home-viewbar__row rp-home-viewbar__row--fit rp-home-viewbar__row--tight' : 'rp-home-viewbar__row rp-home-viewbar__row--fit'} ref={rowRef}>
        {/* The foldable controls as they would be drawn, for measuring only: never seen or reached. */}
        <div className="rp-home-viewbar__sizer" aria-hidden inert>
          <span data-rp-measure="type" className="rp-home-item">{typeButton}</span>
          <span data-rp-measure="date" className="rp-home-item">{dateButton}</span>
          <span data-rp-measure="sort" className="rp-home-item">{sortButton}</span>
        </div>
        <span data-rp-item="view" className="rp-home-item rp-home-item--view">{lead}</span>
        {!folded('type') && (
          <span data-rp-item="type" className="rp-home-item">
            <Popover trigger="click" placement="bottomLeft" content={typeList} title={t('home.type')} destroyOnHidden>
              {typeButton}
            </Popover>
          </span>
        )}
        {!folded('date') && (
          <span data-rp-item="date" className="rp-home-item">
            <Popover trigger="click" placement="bottomLeft" content={datePop} open={dateOpen} onOpenChange={setDateOpen} destroyOnHidden>
              {dateButton}
            </Popover>
          </span>
        )}
        <span data-rp-item="filter" className="rp-home-item">
          <Badge count={hiddenCount} size="small">
            <Button
              icon={<FilterOutlined />}
              className={hiddenCount ? 'rp-home-more rp-home-filter--on' : 'rp-home-more'}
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
        <span data-rp-item="count" className="rp-home-item rp-home-count">
          {total !== undefined && t('homeView.count', { count: total })}
        </span>
        {!folded('sort') && <span data-rp-item="sort" className="rp-home-item">{sortControls}</span>}
        <span data-rp-item="mode" className="rp-home-item">{modes}</span>
      </div>
      <Expand open={more}>{morePanel}</Expand>
      {chipRow}
      {note}
    </div>
  )
}
