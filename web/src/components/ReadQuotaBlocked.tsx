import { Button, Result, Space, Typography } from 'antd'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { formatReportDateTime } from '../lib/datetime'
import type { ReadQuotaBlock } from '../lib/readQuota'

// What stands where a report body would be once the daily reading limit is reached (ADR 0056).
// Every view that shows a body uses this one; the rest of its page keeps working.
export default function ReadQuotaBlocked({ block }: { block: ReadQuotaBlock }) {
  const { t } = useTranslation()
  const time = formatReportDateTime(block.resets_at)
  // A request for several reports at once can be refused while the day's limit is not reached.
  const tooMany = block.used < block.limit
  return (
    <Result
      status="warning"
      title={t(tooMany ? 'readQuota.titleTooMany' : 'readQuota.title')}
      subTitle={
        <Space orientation="vertical" size={4}>
          <Typography.Text type="secondary">
            {tooMany
              ? t('readQuota.tooMany', { needed: block.needed ?? 0, remaining: block.limit - block.used, limit: block.limit })
              : t('readQuota.reached', { limit: block.limit })}
          </Typography.Text>
          {time && <Typography.Text type="secondary">{t('readQuota.resets', { time })}</Typography.Text>}
          <Typography.Text type="secondary">{t('readQuota.stillOpen')}</Typography.Text>
        </Space>
      }
      extra={block.export_allowed ? <ExportLink /> : undefined}
    />
  )
}

// Apart, so that a unit without export needs no router around this panel.
function ExportLink() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  return (
    <Button type="primary" onClick={() => navigate('/exports')}>
      {t('readQuota.export')}
    </Button>
  )
}
