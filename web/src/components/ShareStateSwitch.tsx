import { Segmented, Select } from 'antd'
import { useTranslation } from 'react-i18next'
import { useNarrow } from '../lib/useNarrow'
import { NO_ITEM_TOOLTIP } from '../lib/segmented'
import type { ShareListState } from '../api/shares'

/** Live (the default), Ended, All: a segmented choice that folds to a Select on a phone. */
export default function ShareStateSwitch({ value, onChange }: { value: ShareListState; onChange: (next: ShareListState) => void }) {
  const { t } = useTranslation()
  const narrow = useNarrow()
  const options = (['live', 'ended', 'all'] as const).map((key) => ({ value: key, label: t(`share.switch.${key}`), title: NO_ITEM_TOOLTIP }))
  if (narrow) {
    return <Select<ShareListState> aria-label={t('share.switch.label')} value={value} onChange={onChange} options={options} style={{ minWidth: 110 }} />
  }
  return <Segmented<ShareListState> aria-label={t('share.switch.label')} value={value} onChange={onChange} options={options} />
}
