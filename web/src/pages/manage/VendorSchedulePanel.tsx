import { Alert, Card, InputNumber, Space, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import type { ColumnsType } from 'antd/es/table'
import CardTable from '../../components/CardTable'
import { useTableView } from '../../components/TableView'

export type VendorRatePolicy = { requestsPerMinute: number; backgroundPerMinute: number }
export type VendorScheduleStatus = {
  completed?: number; forbidden?: number; throttled?: number; serverErrors?: number; networkErrors?: number; p95Millis?: number
  requests: number; failures: number; deferred: number; requestsLastMinute: number
  queued: number; inFlight: number; oldestWaitMillis: number; waitMillis: number; durationMillis: number
  coolingUntil: string; probing: boolean
}

export default function VendorSchedulePanel({ policies, schedule, sources, sourceLabel, onChange }: {
  policies: Record<string, VendorRatePolicy>
  schedule?: Record<string, VendorScheduleStatus>
  sources: string[]
  sourceLabel: (source: string) => string
  onChange: (policies: Record<string, VendorRatePolicy>) => void
}) {
  const { t } = useTranslation()
  const change = (source: string, field: keyof VendorRatePolicy, value: number | null) => {
    if (value === null || !Number.isInteger(value)) return
    onChange({ ...policies, [source]: { ...policies[source], [field]: value } })
  }
  const columns: ColumnsType<string> = [
    { title: t('quoteAdmin.sources'), key: 'source', width: 140, minWidth: 100, render: (_: unknown, source: string) => sourceLabel(source) },
    { title: t('quoteAdmin.traffic.total'), key: 'total', width: 120, minWidth: 90, render: (_: unknown, source: string) => policies[source] ? <InputNumber
      min={2} max={60} precision={0} value={policies[source].requestsPerMinute}
      aria-label={`${sourceLabel(source)} ${t('quoteAdmin.traffic.total')}`}
      onChange={(value) => change(source, 'requestsPerMinute', value)} /> : '—' },
    { title: t('quoteAdmin.traffic.background'), key: 'background', width: 120, minWidth: 90, render: (_: unknown, source: string) => policies[source] ? <InputNumber
      min={1} max={Math.floor(policies[source].requestsPerMinute / 2)} precision={0} value={policies[source].backgroundPerMinute}
      aria-label={`${sourceLabel(source)} ${t('quoteAdmin.traffic.background')}`}
      onChange={(value) => change(source, 'backgroundPerMinute', value)} /> : '—' },
    ...(['requestsLastMinute', 'requests', 'failures', 'deferred', 'queued', 'inFlight', 'oldestWaitMillis'] as const).map((field) => ({
      title: t(`quoteAdmin.traffic.${field}`), key: field, width: 120, minWidth: 80, render: (_: unknown, source: string) => schedule?.[source]?.[field] ?? '—',
    })),
    { title: t('quoteAdmin.traffic.failureDetail'), key: 'failureDetail', width: 260, minWidth: 160, render: (_: unknown, source: string) => {
      const status = schedule?.[source]
      return status?.forbidden === undefined ? '—' : t('quoteAdmin.traffic.failureCounts', { forbidden: status.forbidden, throttled: status.throttled, server: status.serverErrors, network: status.networkErrors })
    } },
    { title: t('quoteAdmin.display.p95'), key: 'p95', width: 100, minWidth: 80, render: (_: unknown, source: string) => {
      const status = schedule?.[source]
      return status?.completed && status.p95Millis !== undefined ? `${status.p95Millis} ms` : '—'
    } },
    { title: t('quoteAdmin.traffic.cooldown'), key: 'cooldown', width: 180, minWidth: 120, render: (_: unknown, source: string) => {
      const status = schedule?.[source]
      if (!status) return '—'
      if (status.probing) return t('quoteAdmin.traffic.probing')
      return status.coolingUntil ? <Typography.Text code>{status.coolingUntil}</Typography.Text> : t('quoteAdmin.traffic.ready')
    } },
  ]
  const view = useTableView('vendor-schedule', columns, ['source'])
  return <Card title={t('quoteAdmin.traffic.title')}>
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      <Alert type="info" showIcon title={t('quoteAdmin.traffic.hint')} />
      <CardTable<string> rowKey={(source) => source} dataSource={sources} columns={view.columns} components={view.components} className={view.className} tableLayout="fixed" scroll={{ x: view.scroll.x }} pagination={false} size="small" />
      <Typography.Text type="secondary">{t('quoteAdmin.traffic.scope')}</Typography.Text>
    </Space>
  </Card>
}
