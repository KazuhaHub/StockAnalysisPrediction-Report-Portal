import { useState } from 'react'
import { Button, Checkbox, Flex, Input, InputNumber, Select, Space, Tag, Typography } from 'antd'
import { ArrowDownOutlined, ArrowUpOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import type { PreparedCards } from '../lib/cardFields'
import { LIST_OPS, NUMBER_OPS, OP_SIGN, condKind, condNumber, type CondOp, type HomeCond } from '../lib/homeConds'
import { SEARCH_PAST } from '../lib/homeView'

// The step-2 controls of the home view bar (ADR 0055): the field-condition editor and the item
// picker. Both work on the card items the site configured; neither changes that configuration.

/** The name of a condition's field: an item's label, or the price item's two columns. */
export function condFieldLabel(item: string, cards: PreparedCards, t: TFunction): string {
  if (item === 'price') return t('homeView.col.price')
  if (item === 'change') return t('homeView.col.change')
  const p = cards.items.find((x) => x.item.id === item)
  return p?.item.label ?? item
}

/** A condition as a chip reads it: "评级 属于 买入、增持", "现价期望收益率 > 10%". */
export function condText(c: HomeCond, cards: PreparedCards, t: TFunction): string {
  const label = condFieldLabel(c.item, cards, t)
  if (Array.isArray(c.v)) {
    const op = c.v.length === 1 ? (c.op === 'in' ? '=' : '≠') : t(c.op === 'in' ? 'homeView.cond.in' : 'homeView.cond.nin')
    return `${label} ${op} ${c.v.join(t('common.listSeparator'))}`
  }
  const k = condKind(c.item, cards)
  return `${label} ${OP_SIGN[c.op]} ${c.v}${k?.kind === 'number' && k.percent ? '%' : ''}`
}

/** The fields a condition may name: the live-derived ones first (they cover the live range only). */
function condFields(cards: PreparedCards, t: TFunction) {
  const all = [...(cards.quote ? ['price', 'change'] : []), ...cards.items.map((p) => p.item.id)]
  const usable = all.map((id) => ({ id, k: condKind(id, cards) })).filter((x) => x.k !== null)
  const option = (x: (typeof usable)[number]) => ({ value: x.id, label: condFieldLabel(x.id, cards, t) })
  const live = usable.filter((x) => x.k?.live).map(option)
  const stored = usable.filter((x) => !x.k?.live).map(option)
  return [
    ...(live.length ? [{ label: t('homeView.cond.groupLive'), options: live }] : []),
    ...(stored.length ? [{ label: t('homeView.cond.groupStored'), options: stored }] : []),
  ]
}

export function CondEditor({ cards, onAdd }: { cards: PreparedCards; onAdd: (c: HomeCond) => void }) {
  const { t } = useTranslation()
  const groups = condFields(cards, t)
  const first = groups[0]?.options[0]?.value ?? ''
  const [field, setField] = useState(first)
  const kind = condKind(field, cards)
  const [op, setOp] = useState<CondOp>(kind?.kind === 'enum' ? 'in' : 'gt')
  const [num, setNum] = useState<number | null>(null)
  const [values, setValues] = useState<string[]>([])
  const [error, setError] = useState('')
  if (!kind) return <Typography.Text type="secondary">{t('table.noMatches')}</Typography.Text>

  const pickField = (f: string) => {
    setField(f)
    setOp(condKind(f, cards)?.kind === 'enum' ? 'in' : 'gt')
    setNum(null)
    setValues([])
    setError('')
  }
  const add = () => {
    if (kind.kind === 'enum') {
      if (!values.length) return setError(t('homeView.cond.pickValue'))
      onAdd({ item: field, op, v: values })
    } else {
      const v = num === null ? null : condNumber(num)
      if (v === null) return setError(t('homeView.cond.enterNumber'))
      onAdd({ item: field, op, v })
    }
    setNum(null)
    setValues([])
    setError('')
  }
  const ops = kind.kind === 'enum' ? LIST_OPS : NUMBER_OPS
  return (
    <div className="rp-home-cond">
      <Space.Compact block>
        <Select
          aria-label={t('homeView.cond.field')}
          showSearch={{ optionFilterProp: 'label' }}
          value={field}
          options={groups}
          onChange={pickField}
          style={{ flex: 1, minWidth: 0 }}
          popupMatchSelectWidth={false}
        />
        <Select
          aria-label={t('homeView.cond.op')}
          value={op}
          onChange={setOp}
          style={{ width: 96 }}
          options={ops.map((o) => ({ value: o, label: o === 'in' || o === 'nin' ? t(`homeView.cond.${o}`) : OP_SIGN[o] }))}
        />
      </Space.Compact>
      {kind.kind === 'enum' && kind.values.length > SEARCH_PAST ? (
        // Up to 32 values (reportfield.MaxEnumValues): a searchable select keeps it one row high.
        <Select<string[]>
          mode="multiple"
          aria-label={t('homeView.cond.values')}
          placeholder={t('homeView.cond.values')}
          showSearch={{ optionFilterProp: 'label' }}
          maxTagCount="responsive"
          allowClear
          value={values}
          onChange={setValues}
          options={kind.values.map((x) => ({ value: x, label: x }))}
          style={{ width: '100%' }}
        />
      ) : kind.kind === 'enum' ? (
        <Flex wrap gap={6} className="rp-home-cond__values">
          {kind.values.map((x) => (
            <Tag.CheckableTag
              key={x}
              checked={values.includes(x)}
              onChange={(on) => setValues((vs) => (on ? [...vs, x] : vs.filter((y) => y !== x)))}
            >
              {x}
            </Tag.CheckableTag>
          ))}
        </Flex>
      ) : (
        <InputNumber
          aria-label={t('homeView.cond.number')}
          value={num}
          onChange={(v) => setNum(typeof v === 'number' ? v : null)}
          onPressEnter={add}
          placeholder={kind.percent ? t('homeView.cond.percent') : t('homeView.cond.number')}
          suffix={kind.percent ? '%' : undefined}
          style={{ width: '100%' }}
        />
      )}
      {kind.live && <Typography.Text type="secondary" className="rp-home-cond__hint">{t('homeView.cond.liveHint')}</Typography.Text>}
      {error && <Typography.Text type="danger" className="rp-home-cond__hint">{error}</Typography.Text>}
      <Button type="primary" size="small" onClick={add}>{t('homeView.cond.add')}</Button>
    </div>
  )
}

/** Which card items show, and in what order: the table's columns, the list's first two. */
export function FieldsPicker({ cards, items, onChange }: { cards: PreparedCards; items: string[] | null; onChange: (items: string[] | null) => void }) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const all = cards.items.map((p) => p.item.id)
  const on = items ? items.filter((id) => all.includes(id)) : all
  const off = all.filter((id) => !on.includes(id))
  const label = (id: string) => cards.items.find((p) => p.item.id === id)?.item.label ?? id
  const q = query.trim().toLowerCase()
  const shown = [...on, ...off].filter((id) => !q || label(id).toLowerCase().includes(q))
  // A move swaps with the next shown field, so it visibly moves while the list is filtered.
  const shownOn = shown.filter((id) => on.includes(id))
  const move = (id: string, d: -1 | 1) => {
    const k = shownOn.indexOf(id)
    const other = shownOn[k + d]
    if (other === undefined) return
    const next = [...on]
    const i = next.indexOf(id)
    const j = next.indexOf(other)
    ;[next[i], next[j]] = [next[j], next[i]]
    onChange(next)
  }
  return (
    <div className="rp-home-fields">
      <Typography.Text type="secondary" className="rp-home-fields__title">{t('homeView.fields.title')}</Typography.Text>
      {/* The site allows 8 card items today (homecard.MaxItems); past 8 the list is searchable, and it
          scrolls in a box of its own either way. */}
      {all.length > SEARCH_PAST && (
        <Input
          type="search"
          size="small"
          allowClear
          className="rp-home-fields__search"
          aria-label={t('homeView.fields.search')}
          placeholder={t('homeView.fields.search')}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
      )}
      <div className="rp-home-fields__list">
        {shown.map((id) => {
        const i = on.indexOf(id)
        return (
          <div key={id} className="rp-home-fields__row">
            <Checkbox checked={i >= 0} onChange={(e) => onChange(e.target.checked ? [...on, id] : on.filter((x) => x !== id))}>
              {label(id)}
            </Checkbox>
            {i >= 0 && (
              <span className="rp-home-fields__move">
                <Button type="text" size="small" icon={<ArrowUpOutlined />} disabled={shownOn.indexOf(id) === 0} aria-label={`${t('homeView.fields.up')} ${label(id)}`} onClick={() => move(id, -1)} />
                <Button type="text" size="small" icon={<ArrowDownOutlined />} disabled={shownOn.indexOf(id) === shownOn.length - 1} aria-label={`${t('homeView.fields.down')} ${label(id)}`} onClick={() => move(id, 1)} />
              </span>
            )}
          </div>
        )
      })}
      </div>
      {items && (
        <Button type="link" size="small" className="rp-home-fields__reset" onClick={() => onChange(null)}>
          {t('homeView.fields.reset')}
        </Button>
      )}
    </div>
  )
}
