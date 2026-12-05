import type { SelectProps } from 'antd'
import { useTranslation } from 'react-i18next'
import FilterPanel, { type FilterField } from '../../components/FilterPanel'
import { AUDIT_FIELDS, type AuditCondition, type AuditField } from '../../lib/auditQuery'

interface Props {
  conditions: AuditCondition[]
  onChange: (next: AuditCondition[]) => void
  actionOptions: SelectProps['options']
}

// The audit log's conditions on the shared filter panel: an event (a choice among the portal's actions),
// and an actor, an address, an object id and an object type as text. All but the object type can be
// negated; the audit API has no negated type.
export default function AuditFilterPanel({ conditions, onChange, actionOptions }: Props) {
  const { t } = useTranslation()
  const label: Record<AuditField, string> = {
    action: t('audit.action'),
    actor: t('audit.actor'),
    ip: t('audit.ipFilter'),
    target: t('audit.target'),
    target_type: t('audit.targetType'),
  }
  const fields: FilterField<AuditField>[] = AUDIT_FIELDS.map((key) =>
    key === 'action'
      ? { key, label: label[key], kind: 'choice', options: actionOptions, negatable: true, searchable: true, popupClassName: 'rp-audit-action-popup' }
      : { key, label: label[key], kind: 'text', negatable: key !== 'target_type' },
  )
  return <FilterPanel<AuditField> fields={fields} conditions={conditions} onChange={onChange} />
}
