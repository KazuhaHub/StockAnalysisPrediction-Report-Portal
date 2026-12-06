import { Segmented, Select } from 'antd'
import { useTranslation } from 'react-i18next'
import { useNarrow } from '../../lib/useNarrow'
import { NO_ITEM_TOOLTIP } from '../../lib/segmented'
import { AUDIT_SOURCES, type AuditSource } from '../../lib/auditQuery'

/**
 * People (the default), System, All: who wrote the rows. A segmented choice that folds to a Select on a
 * phone. No counts: the list answers one total for the current choice, and a count per source would be
 * a query per load.
 */
export default function AuditSourceSwitch({ value, onChange }: { value: AuditSource; onChange: (next: AuditSource) => void }) {
  const { t } = useTranslation()
  const narrow = useNarrow()
  const options = AUDIT_SOURCES.map((key) => ({ value: key, label: t(`audit.source.${key}`), title: NO_ITEM_TOOLTIP }))
  if (narrow) {
    return <Select<AuditSource> aria-label={t('audit.source.label')} value={value} onChange={onChange} options={options} style={{ minWidth: 110 }} />
  }
  return <Segmented<AuditSource> aria-label={t('audit.source.label')} value={value} onChange={onChange} options={options} />
}
