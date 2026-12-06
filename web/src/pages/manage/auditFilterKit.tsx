import { Input, Select } from 'antd'
import type { SelectProps } from 'antd'
import { SearchOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import type { AuditResp } from '../../api/types'

// The pieces of the audit filter bar that the full log and an account's trail share: the category
// select, the detail search, and the event choices the filter panel offers. Each page owns its state
// (the log in the page, the account trail in the address) and renders these.

/** Grouped like the Workspace audit log: an area of the portal, then its events. An older server that sends no grouping still filters. */
export function useAuditChoices(data: AuditResp | null, category: string | undefined) {
  const { t } = useTranslation()
  const categories = data?.categories ?? []
  // A category a newer server adds reads as its key until this build learns a word for it.
  const categoryLabel = (key: string) => t(`audit.cat.${key}`, key)
  const categoryOf = (a: string) => categories.find((c) => c.actions.includes(a))?.key
  const categoryActions = categories.find((c) => c.key === category)?.actions
  const actionLabel = (a: string) => ({ value: a, label: t(`audit.a.${a}`, a), title: a })
  const actionOptions: SelectProps['options'] = categoryActions
    ? categoryActions.map(actionLabel)
    : categories.length
      ? categories.map((c) => ({ label: categoryLabel(c.key), title: c.key, options: c.actions.map(actionLabel) }))
      : (data?.actions ?? []).map(actionLabel)
  return { categories, categoryLabel, categoryOf, categoryActions, actionOptions }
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
      options={categories.map((c) => ({ value: c.key, label: t(`audit.cat.${c.key}`, c.key), title: t(`audit.cat.${c.key}`, c.key) }))}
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
