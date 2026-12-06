import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router'
import { Alert, Card, Space, Tag, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { AuditResp, AuditEntry } from '../../api/types'
import CardTable from '../../components/CardTable'
import { auditDetail, headline } from '../../lib/auditDetail'
import { auditTime } from '../../lib/auditTime'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { ACTION_COLOR, DetailParts, actorOf } from '../../lib/auditParts'

const PAGE = 20

/**
 * One account's audit trail on its own page: the rows it acted in and the rows done to it, newest first, from the
 * same endpoint and with the same rendering as the audit log. The full records, filters and export stay in the log,
 * one link away with the same scope.
 */
export default function AccountAuditPanel({ account }: { account: string }) {
  const { t } = useTranslation()
  const { failure, retryKey } = useLoadFailure()
  const [data, setData] = useState<AuditResp | null>(null)
  const [page, setPage] = useState(1)
  const [err, setErr] = useState('')
  const [loading, setLoading] = useState(true)

  const load = useCallback(() => {
    setLoading(true)
    const qs = new URLSearchParams({ account, limit: String(PAGE), offset: String((page - 1) * PAGE) })
    api.get<AuditResp>(`/api/admin/audit?${qs}`)
      .then((r) => { setData(r); setErr(''); setLoading(false) })
      .catch((e) => {
        const text = failure(e)
        if (text === null) return
        setErr(text)
        setLoading(false)
      })
  }, [account, page, failure])
  useEffect(load, [load, retryKey])

  const ouNames = data?.ou_names ?? {}
  const columns: ColumnsType<AuditEntry> = [
    {
      title: t('audit.at'), key: 'at', width: 170,
      render: (_, r) => <Typography.Text style={{ fontSize: 12 }}>{auditTime(r.at, data?.timezone ?? '').text}</Typography.Text>,
    },
    {
      title: t('audit.action'), key: 'action', width: 160,
      render: (_, r) => <Tag color={ACTION_COLOR[r.action]}>{t(`audit.a.${r.action}`, r.action)}</Tag>,
    },
    {
      title: t('audit.actor'), key: 'actor', width: 150,
      render: (_, r) => <Typography.Text>{actorOf(r, t)}</Typography.Text>,
    },
    {
      // Without it a row where the account only ACTED reads like something done to it: the object says
      // whose record changed.
      title: t('audit.target'), key: 'target', width: 150,
      render: (_, r) => <Typography.Text>{`${t(`audit.t.${r.target_type}`, r.target_type)} ${r.target_id}`.trim()}</Typography.Text>,
    },
    {
      title: t('audit.detail'), key: 'detail',
      render: (_, r) => <DetailParts t={t} parts={headline(auditDetail(r.action, r.detail, t, { ouNames }))} />,
    },
  ]

  return (
    <Card
      title={t('userDetail.auditTitle')}
      extra={<Link to={`/manage/audit?account=${encodeURIComponent(account)}`}>{t('userDetail.openAudit')}</Link>}
    >
      <Space orientation="vertical" size={12} style={{ width: '100%' }}>
        <Typography.Text type="secondary">{t('userDetail.auditHint')}</Typography.Text>
        {err && <Alert type="error" showIcon title={err} />}
        <CardTable<AuditEntry>
          rowKey="id"
          size="small"
          loading={loading}
          dataSource={data?.items ?? []}
          columns={columns}
          tableLayout="fixed"
          pagination={{ current: page, pageSize: PAGE, total: data?.total ?? 0, showSizeChanger: false, hideOnSinglePage: true, onChange: setPage }}
        />
      </Space>
    </Card>
  )
}
