import { useState } from 'react'
import { Badge, Button, DatePicker, Input, Select, Space, Typography } from 'antd'
import type { SelectProps } from 'antd'
import { CloseOutlined, FilterOutlined, PlusOutlined } from '@ant-design/icons'
import dayjs, { type Dayjs } from 'dayjs'
import { useTranslation } from 'react-i18next'
import PopoverOrSheet from './PopoverOrSheet'
import { formatDateRange, parseDateRange, type FilterCondition } from '../lib/filterConditions'

// The one filter panel of the management consoles: a single "Filters" button, one row per condition
// (attribute, operator, value) and Apply. A condition has a type: text, a choice from a list, or a date
// range. The audit log and the share links console are both built on it; a filter panel written for one
// would drift from the other. Edits stay in the panel until applied, so a half-typed value never sends a
// request.

export interface FilterPreset {
  label: string
  /** The two dates the preset stands for, read when the panel opens. */
  range: () => [Dayjs, Dayjs]
}

interface BaseField<F extends string> {
  key: F
  label: string
}
export interface TextFilterField<F extends string = string> extends BaseField<F> {
  kind: 'text'
  /** Offers "is not" beside "is". */
  negatable?: boolean
  /** A positive whole number: anything but digits is dropped as it is typed, so a value the server would refuse is never applied. */
  integer?: boolean
}
export interface ChoiceFilterField<F extends string = string> extends BaseField<F> {
  kind: 'choice'
  options: SelectProps['options']
  negatable?: boolean
  /** A long list, or labels that are sentences: searchable, with a popup wider than the cell. */
  searchable?: boolean
  popupClassName?: string
}
export interface DateRangeFilterField<F extends string = string> extends BaseField<F> {
  kind: 'date-range'
  presets?: FilterPreset[]
}
export type FilterField<F extends string = string> = TextFilterField<F> | ChoiceFilterField<F> | DateRangeFilterField<F>

const DAY = 'YYYY-MM-DD'
const isBlank = (c: FilterCondition) => !c.value.trim()

interface Props<F extends string> {
  fields: FilterField<F>[]
  conditions: FilterCondition<F>[]
  onChange: (next: FilterCondition<F>[]) => void
}

export default function FilterPanel<F extends string>({ fields, conditions, onChange }: Props<F>) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState<FilterCondition<F>[]>([])

  const spec = (key: F) => fields.find((f) => f.key === key) ?? fields[0]
  const unused = (rows: FilterCondition<F>[]) => fields.filter((f) => !rows.some((c) => c.field === f.key))
  const blank = (field: FilterField<F>): FilterCondition<F> => ({ field: field.key, op: 'is', value: '' })

  const show = (next: boolean) => {
    // Opening starts from what is applied; with nothing applied, from one empty row to fill in.
    if (next) setDraft(conditions.length ? conditions.map((c) => ({ ...c })) : [blank(fields[0])])
    setOpen(next)
  }
  const patch = (i: number, p: Partial<FilterCondition<F>>) =>
    setDraft((rows) => rows.map((c, j) => {
      if (j !== i) return c
      const next = { ...c, ...p }
      // Another attribute starts from nothing: a value of one type means nothing to another.
      if (p.field && p.field !== c.field) {
        next.value = ''
        if (!(spec(p.field) as { negatable?: boolean }).negatable) next.op = 'is'
      }
      return next
    }))
  // Applying what is already applied, or clearing nothing, would only ask the server again.
  const apply = () => {
    const next = draft.filter((c) => !isBlank(c)).map((c) => ({ ...c, value: c.value.trim() }))
    if (JSON.stringify(next) !== JSON.stringify(conditions)) onChange(next)
    setOpen(false)
  }
  const clearAll = () => {
    if (conditions.length) onChange([])
    setOpen(false)
  }

  const valueControl = (c: FilterCondition<F>, i: number) => {
    const field = spec(c.field)
    if (field.kind === 'choice') {
      return (
        <Select
          showSearch={field.searchable}
          optionFilterProp={field.searchable ? 'label' : undefined}
          aria-label={field.label}
          placeholder={field.label}
          value={c.value || undefined}
          onChange={(v) => patch(i, { value: v ?? '' })}
          options={field.options}
          classNames={field.popupClassName ? { popup: { root: field.popupClassName } } : undefined}
          // The labels are sentences; a popup no wider than this cell would truncate every one.
          popupMatchSelectWidth={!field.searchable}
          autoFocus={i === 0}
          style={{ width: '100%' }}
        />
      )
    }
    if (field.kind === 'date-range') {
      const [from, to] = parseDateRange(c.value)
      const presets = field.presets?.map((p) => ({ label: p.label, value: p.range() }))
      return (
        <DatePicker.RangePicker
          allowEmpty={[true, true]}
          aria-label={field.label}
          value={[from ? dayjs(from) : null, to ? dayjs(to) : null]}
          presets={presets}
          onChange={(v) => patch(i, { value: formatDateRange(v?.[0]?.format(DAY) ?? '', v?.[1]?.format(DAY) ?? '') })}
          classNames={{ popup: { root: 'rp-picker-popup' } }}
          style={{ width: '100%' }}
        />
      )
    }
    return (
      <Input
        aria-label={field.label}
        placeholder={field.label}
        value={c.value}
        inputMode={field.integer ? 'numeric' : undefined}
        onChange={(e) => patch(i, { value: field.integer ? e.target.value.replace(/\D/g, '').replace(/^0+/, '').slice(0, 15) : e.target.value })}
        onPressEnter={apply}
        autoFocus={i === 0}
      />
    )
  }

  const panel = (
    <div className="rp-audit-filter-panel">
      <div className="rp-audit-filter-panel__head">
        <Typography.Text strong>{t('audit.filters')}</Typography.Text>
        <Button type="link" size="small" onClick={clearAll} disabled={conditions.length === 0}>
          {t('audit.clearAll')}
        </Button>
      </div>
      {draft.map((c, i) => {
        const field = spec(c.field)
        const negatable = field.kind !== 'date-range' && !!field.negatable
        return (
          <div className={`rp-audit-filter-row${negatable ? '' : ' rp-audit-filter-row--bare'}`} key={i} role="group" aria-label={field.label}>
            <Select
              className="rp-audit-filter-row__field"
              aria-label={t('audit.f.field')}
              value={c.field}
              onChange={(next) => patch(i, { field: next })}
              // A field already used by another row is not offered twice: one condition per field.
              options={fields.filter((f) => f.key === c.field || !draft.some((d) => d.field === f.key)).map((f) => ({ value: f.key, label: f.label }))}
            />
            {negatable && (
              <Select
                className="rp-audit-filter-row__op"
                aria-label={t('audit.f.op')}
                value={c.op}
                onChange={(op) => patch(i, { op })}
                options={[
                  { value: 'is', label: t('audit.op.is') },
                  { value: 'is_not', label: t('audit.op.isNot') },
                ]}
              />
            )}
            <div className="rp-audit-filter-row__value">{valueControl(c, i)}</div>
            <Button
              className="rp-audit-filter-row__remove"
              type="text"
              size="small"
              icon={<CloseOutlined />}
              aria-label={t('audit.removeFilter', { name: field.label })}
              onClick={() => setDraft((rows) => rows.filter((_, j) => j !== i))}
            />
          </div>
        )
      })}
      <div className="rp-audit-filter-panel__foot">
        <Button
          type="link"
          size="small"
          icon={<PlusOutlined />}
          disabled={unused(draft).length === 0}
          onClick={() => setDraft((rows) => [...rows, blank(unused(rows)[0])])}
        >
          {t('audit.addFilter')}
        </Button>
        <Button type="primary" size="small" onClick={apply}>
          {t('audit.apply')}
        </Button>
      </div>
    </div>
  )

  return (
    <Space.Compact>
      <PopoverOrSheet open={open} onOpenChange={show} title={t('audit.filters')} content={panel}>
        <Button icon={<FilterOutlined />} aria-haspopup="dialog" aria-expanded={open}>
          {t('audit.filters')}
          {conditions.length > 0 && <Badge count={conditions.length} size="small" style={{ backgroundColor: 'var(--ant-color-primary)' }} />}
        </Button>
      </PopoverOrSheet>
      {conditions.length > 0 && <Button icon={<CloseOutlined />} aria-label={t('audit.clearAll')} onClick={clearAll} />}
    </Space.Compact>
  )
}
