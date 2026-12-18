import { useState, type ReactNode } from 'react'
import { Alert, Badge, Button, Checkbox, DatePicker, Drawer, Flex, Popover, Segmented, Select, Space, Switch, Tag, Tooltip } from 'antd'
import {
  AppstoreOutlined,
  BarsOutlined,
  DownOutlined,
  FilterOutlined,
  PlusOutlined,
  SettingOutlined,
  SortAscendingOutlined,
  SortDescendingOutlined,
  StarFilled,
  StarOutlined,
  TableOutlined,
} from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import dayjs, { type Dayjs } from 'dayjs'
import type { PreparedCards } from '../lib/cardFields'
import { DATE_PRESETS, activeFilterCount, type HomeDate, type HomeFilters, type HomeMode, type HomeView } from '../lib/homeView'
import { condIsLive, type HomeCond } from '../lib/homeConds'
import { CondEditor, FieldsPicker, condText } from './HomeViewControls'

const { RangePicker } = DatePicker

// The home view's controls (ADR 0055): the basic filters, the field conditions, the sort, the item
// picker and the display mode in one row, the active filters as removable chips under it, and the
// note that says what a live sort or condition covers. On a phone everything but the display mode
// moves into a bottom drawer behind one button that counts the filters.

export interface HomeViewBarProps {
  view: HomeView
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
  /** How many cards the view shows, for the phone drawer's "show N" button. */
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
  const { view, onChange, types, kinds, versions, cards, keyword, onClearKeyword, onClearAll, favCount, liveRange, narrow, total, today } = props
  const { t } = useTranslation()
  const [drawer, setDrawer] = useState(false)
  const f = view.filters
  const setFilters = (patch: Partial<HomeFilters>) => onChange((v) => ({ ...v, filters: { ...v.filters, ...patch } }))
  const count = activeFilterCount(view)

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
        // Icon-only on a phone, its name kept for assistive technology and the pointer (guidelines).
        label: narrow ? <span className="rp-sr-only">{m.label}</span> : m.label,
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
  const sortControls = (
    <Space.Compact className="rp-home-sort">
      <Select
        aria-label={t('home.sort')}
        value={sortValue}
        options={sortOptions.map((o) => ({ ...o, label: `${t('home.sort')}: ${o.label}` }))}
        onChange={(key) => onChange((v) => ({ ...v, sort: { key, dir: v.sort.key === key ? v.sort.dir : key === 'name' || key === 'symbol' ? 'asc' : 'desc' } }))}
        popupMatchSelectWidth={false}
        style={narrow ? { flex: 1, minWidth: 0 } : { width: 150 }}
      />
      <Tooltip title={t(view.sort.dir === 'asc' ? 'homeView.sort.asc' : 'homeView.sort.desc')}>
        <Button
          aria-label={t(view.sort.dir === 'asc' ? 'homeView.sort.asc' : 'homeView.sort.desc')}
          icon={view.sort.dir === 'asc' ? <SortAscendingOutlined /> : <SortDescendingOutlined />}
          onClick={() => onChange((v) => ({ ...v, sort: { key: sortValue, dir: v.sort.dir === 'asc' ? 'desc' : 'asc' } }))}
        />
      </Tooltip>
    </Space.Compact>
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
  const datePicker = (
    <RangePicker
      className={f.date ? 'rp-home-date rp-home-filter--on' : 'rp-home-date'}
      aria-label={t('homeView.date.label')}
      placeholder={[t('homeView.date.label'), t('homeView.date.end')]}
      value={rangeValue}
      presets={DATE_PRESETS.map((d) => ({ label: t('homeView.date.lastDays', { count: d }), value: presetRange(d, today) }))}
      onChange={(r) => setFilters({ date: dateFromRange(r?.[0]?.format('YYYY-MM-DD') ?? '', r?.[1]?.format('YYYY-MM-DD') ?? '', today) })}
      allowEmpty={[true, true]}
      inputReadOnly={narrow}
      style={narrow ? { width: '100%' } : { width: 188 }}
    />
  )
  // On a phone the presets are a Segmented control above the picker: the picker's side panel does not
  // fit a 375 px screen beside its calendar.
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
  const favToggle = (
    <Button
      className={f.fav ? 'rp-home-favonly rp-home-filter--on' : 'rp-home-favonly'}
      aria-pressed={f.fav}
      icon={f.fav ? <StarFilled /> : <StarOutlined />}
      onClick={() => setFilters({ fav: !f.fav })}
    >
      {favLabel}
    </Button>
  )
  const addCond = (c: HomeCond) => {
    onChange((v) => ({ ...v, conds: [...v.conds, c] }))
    setPop(null)
  }
  const [pop, setPop] = useState<'cond' | 'fields' | null>(null)
  const condEditor = <CondEditor key={cards.items.length} cards={cards} onAdd={addCond} />
  const fieldsPicker = <FieldsPicker cards={cards} items={view.items} onChange={(items) => onChange((v) => ({ ...v, items }))} />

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
          {modes}
          <span className="rp-home-viewbar__spacer" />
          <Badge count={count} size="small">
            <Button icon={<FilterOutlined />} onClick={() => setDrawer(true)} aria-label={count ? `${t('homeView.filtersAndSort')} (${count})` : t('homeView.filtersAndSort')}>
              {t('homeView.filter')}
            </Button>
          </Badge>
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
          <section className="rp-home-drawer__sec">
            <h4>{t('home.type')}</h4>
            <Flex wrap gap={8}>
              {types.map((x) => (
                <Tag.CheckableTag key={x} className="rp-home-check" checked={f.types.includes(x)} onChange={(on) => setFilters({ types: on ? [...f.types, x] : f.types.filter((y) => y !== x) })}>
                  {x}
                </Tag.CheckableTag>
              ))}
            </Flex>
          </section>
          <section className="rp-home-drawer__sec">
            <h4>{t('homeView.date.label')}</h4>
            <Flex vertical gap={8}>{datePresets}{datePicker}</Flex>
          </section>
          {versionSelect && <section className="rp-home-drawer__sec"><h4>{t('home.version')}</h4>{versionSelect}</section>}
          {kindSelect && <section className="rp-home-drawer__sec"><h4>{t('home.category')}</h4>{kindSelect}</section>}
          <section className="rp-home-drawer__sec rp-home-drawer__sec--inline">
            <h4>{favLabel}</h4>
            <Switch checked={f.fav} onChange={(fav) => setFilters({ fav })} aria-label={t('homeView.favOnly')} />
          </section>
          <section className="rp-home-drawer__sec"><h4>{t('homeView.cond.add')}</h4>{condEditor}</section>
          <section className="rp-home-drawer__sec"><h4>{t('home.sort')}</h4>{sortControls}</section>
          <section className="rp-home-drawer__sec"><h4>{t('homeView.fields')}</h4>{fieldsPicker}</section>
        </Drawer>
      </div>
    )
  }

  const popOpen = (k: 'cond' | 'fields') => ({ open: pop === k, onOpenChange: (o: boolean) => setPop(o ? k : null) })
  return (
    <div className="rp-home-viewbar">
      <div className="rp-home-viewbar__row">
        <Popover trigger="click" placement="bottomLeft" content={typeList} title={t('home.type')} destroyOnHidden>
          <Button className={f.types.length ? 'rp-home-filter--on' : undefined}>
            {f.types.length ? `${t('home.type')} (${f.types.length})` : t('home.type')} <DownOutlined className="rp-home-caret" />
          </Button>
        </Popover>
        {datePicker}
        {versionSelect}
        {kindSelect}
        {favToggle}
        <Popover trigger="click" placement="bottomLeft" content={condEditor} destroyOnHidden {...popOpen('cond')}>
          <Button icon={<PlusOutlined />}>{t('homeView.cond.add')}</Button>
        </Popover>
        {/* The sort, the items and the mode keep together at the end; when the row is too narrow they
            move to a line of their own as one group. */}
        <div className="rp-home-viewbar__end">
          {sortControls}
          <Popover trigger="click" placement="bottomRight" content={fieldsPicker} destroyOnHidden {...popOpen('fields')}>
            <Button icon={<SettingOutlined />} className={view.items ? 'rp-home-filter--on' : undefined}>{t('homeView.fields')}</Button>
          </Popover>
          {modes}
        </div>
      </div>
      {chipRow}
      {note}
    </div>
  )
}
