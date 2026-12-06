import { useEffect } from 'react'
import { Input, Select } from 'antd'
import type { SelectProps } from 'antd'
import { SearchOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import type { AuditResp } from '../../api/types'
import type { AuditCondition } from '../../lib/auditQuery'

// The pieces of the audit filter bar that the full log and an account's trail share: the category
// select, the detail search, and the rules that keep the category and the picked event consistent.
// Each page owns its state (the log in the page, the account trail in the address) and renders these.

/** A category a newer server adds reads as its key until this build learns a word for it. */
const categoryLabel = (t: TFunction, key: string) => t(`audit.cat.${key}`, key)

const isEventCondition = (c: AuditCondition) => c.field === 'action' && c.op === 'is'

/** What a change to the filters sets, in one step; the page applies it (and goes back to page one). */
export interface AuditFilterPatch {
  category?: string | undefined
  conditions?: AuditCondition[]
}

/**
 * The choices the filter bar offers and the rules between its controls, shared by the log and an account's trail:
 * picking an event selects its category, changing the category drops an event outside it, and a category the
 * server does not offer is dropped once an answer says so. `apply` receives each resulting patch.
 */
export function useAuditFilterRules(
  data: AuditResp | null,
  category: string | undefined,
  conditions: AuditCondition[],
  apply: (patch: AuditFilterPatch) => void,
) {
  const { t } = useTranslation()
  const categories = data?.categories ?? []
  const categoryActions = categories.find((c) => c.key === category)?.actions
  const actionLabel = (a: string) => ({ value: a, label: t(`audit.a.${a}`, a), title: a })
  // An older server that sends no grouping still filters, with every event under one list.
  const actionOptions: SelectProps['options'] = categoryActions
    ? categoryActions.map(actionLabel)
    : categories.length
      ? categories.map((c) => ({ label: categoryLabel(t, c.key), title: c.key, options: c.actions.map(actionLabel) }))
      : (data?.actions ?? []).map(actionLabel)

  // A seeded or stale category (a link from an older build, or "other" once nothing undeclared is left) would
  // leave a silently empty list.
  useEffect(() => {
    if (category && data?.categories && !data.categories.some((c) => c.key === category)) apply({ category: undefined })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [category, data])

  const onConditions = (next: AuditCondition[]) => {
    const picked = next.find(isEventCondition)?.value
    const owner = picked ? categories.find((c) => c.actions.includes(picked))?.key : undefined
    apply({ conditions: next, ...(picked && !category && owner ? { category: owner } : {}) })
  }
  const onCategory = (next: string | undefined) => {
    const action = conditions.find(isEventCondition)?.value
    // An event outside the new category would match nothing; drop it rather than show an empty list.
    const drop = action && next && !categories.find((c) => c.key === next)?.actions.includes(action)
    apply({ category: next, ...(drop ? { conditions: conditions.filter((c) => !isEventCondition(c)) } : {}) })
  }
  return { categories, categoryActions, actionOptions, onConditions, onCategory }
}

export function AuditCategorySelect({ categories, value, onChange }: {
  categories: { key: string; actions: string[] }[]
  value: string | undefined
  onChange: (next: string | undefined) => void
}) {
  const { t } = useTranslation()
  return (
    <Select
      allowClear
      style={{ width: 150 }}
      aria-label={t('audit.category')}
      placeholder={t('audit.category')}
      value={value}
      onChange={onChange}
      options={categories.map((c) => ({ value: c.key, label: categoryLabel(t, c.key), title: categoryLabel(t, c.key) }))}
    />
  )
}

export function AuditSearchInput({ value, onChange }: { value: string; onChange: (next: string) => void }) {
  const { t } = useTranslation()
  return (
    <Input
      allowClear
      prefix={<SearchOutlined />}
      className="rp-audit-toolbar__search"
      placeholder={t('audit.search')}
      value={value}
      onChange={(e) => onChange(e.target.value)}
    />
  )
}
