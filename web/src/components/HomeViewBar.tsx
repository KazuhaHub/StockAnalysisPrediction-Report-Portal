import { useState, type ReactNode } from 'react'
import { Alert, Badge, Button, Checkbox, DatePicker, Drawer, Popover, Radio, Segmented, Select, Space, Switch, Tag, Tooltip } from 'antd'
import {
  AppstoreOutlined,
  BarsOutlined,
  DownOutlined,
  FilterOutlined,
  SortAscendingOutlined,
  SortDescendingOutlined,
  StarFilled,
  StarOutlined,
  TableOutlined,
} from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import dayjs from 'dayjs'
import type { PreparedCards } from '../lib/cardFields'
import { DATE_PRESETS, activeFilterCount, type HomeDate, type HomeFilters, type HomeMode, type HomeView } from '../lib/homeView'

const { RangePicker } = DatePicker

// The home view's controls (ADR 0055): the display mode, the basic filters with their removable
// chips, the sort, and the note that says what a live sort covers. On a phone the filters and the
// sort move into a bottom drawer behind one button that counts them.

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
  /** Set while a live sort is on: how many cards its live range holds. */
  liveRange?: { count: number; days: number; max: number } | null
  narrow: boolean
  /** How many cards the view shows, for the phone drawer's "show N" button. */
  total?: number
}

export function dateLabel(d: HomeDate, t: TFunction): string {
  if (!d) return ''
  if ('days' in d) return t('homeView.date.lastDays', { count: d.days })
  return `${d.from || '…'} ~ ${d.to || '…'}`
}

export default function HomeViewBar(props: HomeViewBarProps) {
  const { view, onChange, types, kinds, versions, cards, keyword, onClearKeyword, onClearAll, favCount, liveRange, narrow, total } = props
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
        style={{ minWidth: narrow ? 0 : 168, flex: narrow ? 1 : undefined }}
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
  const presetValue = f.date && 'days' in f.date ? String(f.date.days) : f.date ? 'custom' : ''
  const dateBody = (
    <div className="rp-home-date-body">
      <Radio.Group
        value={presetValue}
        onChange={(e) => {
          const v = e.target.value as string
          if (v === '') setFilters({ date: null })
          else if (v !== 'custom') setFilters({ date: { days: Number(v) } })
        }}
        options={[
          { value: '', label: t('homeView.date.any') },
          ...DATE_PRESETS.map((d) => ({ value: String(d), label: t('homeView.date.lastDays', { count: d }) })),
        ]}
        optionType="button"
        buttonStyle="solid"
        size="small"
      />
      <RangePicker
        size="small"
        aria-label={t('homeView.date.custom')}
        value={f.date && !('days' in f.date) ? [f.date.from ? dayjs(f.date.from) : null, f.date.to ? dayjs(f.date.to) : null] : null}
        onChange={(r) => {
          const from = r?.[0]?.format('YYYY-MM-DD') ?? ''
          const to = r?.[1]?.format('YYYY-MM-DD') ?? ''
          setFilters({ date: from || to ? { from, to } : null })
        }}
        allowEmpty={[true, true]}
        style={{ width: '100%' }}
      />
    </div>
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
      style={{ minWidth: 120 }}
    />
  )
  const versionSelect = versions.length > 0 && (
    <Select
      aria-label={t('home.version')}
      allowClear
      value={f.version || undefined}
      placeholder={t('homeView.allVersions')}
      options={versions}
      onChange={(v) => setFilters({ version: v ?? '' })}
      popupMatchSelectWidth={false}
      style={{ minWidth: 120 }}
    />
  )
  const favLabel = favCount === undefined ? t('homeView.favOnly') : `${t('homeView.favOnly')} (${favCount})`
  const favToggle = (
    <Button
      className="rp-home-favonly"
      aria-pressed={f.fav}
      type={f.fav ? 'primary' : 'default'}
      ghost={f.fav}
      icon={f.fav ? <StarFilled /> : <StarOutlined />}
      onClick={() => setFilters({ fav: !f.fav })}
    >
      {favLabel}
    </Button>
  )

  const chips: { key: string; text: string; clear: () => void }[] = []
  if (keyword) chips.push({ key: 'q', text: t('homeView.chip.keyword', { q: keyword }), clear: onClearKeyword })
  if (f.types.length) chips.push({ key: 'types', text: `${t('home.type')}: ${f.types.join(t('common.listSeparator'))}`, clear: () => setFilters({ types: [] }) })
  if (f.date) chips.push({ key: 'date', text: `${t('homeView.date.label')}: ${dateLabel(f.date, t)}`, clear: () => setFilters({ date: null }) })
  if (f.kind) chips.push({ key: 'kind', text: `${t('home.category')}: ${f.kind}`, clear: () => setFilters({ kind: '' }) })
  if (f.version) chips.push({ key: 'version', text: `${t('home.version')}: ${versions.find((v) => v.value === f.version)?.label ?? f.version}`, clear: () => setFilters({ version: '' }) })
  if (f.fav) chips.push({ key: 'fav', text: t('homeView.favOnly'), clear: () => setFilters({ fav: false }) })
  const clearAll = onClearAll

  const chipRow = chips.length > 0 && (
    <div className="rp-home-chips" aria-label={t('homeView.activeFilters')}>
      {chips.map((c) => (
        <Tag key={c.key} className="rp-home-chip" closable onClose={(e) => { e.preventDefault(); c.clear() }} closeIcon={<span aria-label={t('homeView.chip.remove', { name: c.text })}>×</span>}>
          <span className="rp-home-chip__text" title={c.text}>{c.text}</span>
        </Tag>
      ))}
      <Button type="link" size="small" onClick={clearAll}>{t('homeView.clearAll')}</Button>
    </div>
  )
  const note = liveRange && (
    <Alert
      type="info"
      showIcon
      className="rp-home-live-note"
      title={t('homeView.liveNote', { count: liveRange.count, days: liveRange.days, max: liveRange.max })}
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
              <Button disabled={!count} onClick={clearAll}>{t('homeView.clearAll')}</Button>
              <Button type="primary" onClick={() => setDrawer(false)}>
                {total === undefined ? t('common.done') : t('homeView.showCount', { count: total })}
              </Button>
            </div>
          }
        >
          <section className="rp-home-drawer__sec"><h4>{t('home.type')}</h4>{typeList}</section>
          <section className="rp-home-drawer__sec"><h4>{t('homeView.date.label')}</h4>{dateBody}</section>
          {kindSelect && <section className="rp-home-drawer__sec"><h4>{t('home.category')}</h4>{kindSelect}</section>}
          {versionSelect && <section className="rp-home-drawer__sec"><h4>{t('home.version')}</h4>{versionSelect}</section>}
          <section className="rp-home-drawer__sec rp-home-drawer__sec--inline">
            <h4>{favLabel}</h4>
            <Switch checked={f.fav} onChange={(fav) => setFilters({ fav })} aria-label={t('homeView.favOnly')} />
          </section>
          <section className="rp-home-drawer__sec"><h4>{t('home.sort')}</h4>{sortControls}</section>
        </Drawer>
      </div>
    )
  }

  return (
    <div className="rp-home-viewbar">
      <div className="rp-home-viewbar__row">
        <Popover trigger="click" placement="bottomLeft" content={typeList} title={t('home.type')} destroyOnHidden>
          <Button className={f.types.length ? 'rp-home-filter--on' : undefined}>
            {f.types.length ? `${t('home.type')} (${f.types.length})` : t('home.type')} <DownOutlined className="rp-home-caret" />
          </Button>
        </Popover>
        <Popover trigger="click" placement="bottomLeft" content={dateBody} title={t('homeView.date.label')} destroyOnHidden>
          <Button className={f.date ? 'rp-home-filter--on' : undefined}>
            {f.date ? `${t('homeView.date.label')}: ${dateLabel(f.date, t)}` : t('homeView.date.label')} <DownOutlined className="rp-home-caret" />
          </Button>
        </Popover>
        {kindSelect}
        {versionSelect}
        {favToggle}
        <span className="rp-home-viewbar__spacer" />
        {sortControls}
        {modes}
      </div>
      {chipRow}
      {note}
    </div>
  )
}
