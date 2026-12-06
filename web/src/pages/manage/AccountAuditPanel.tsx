import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { Alert, Card, Space, Tag, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { AuditResp, AuditEntry } from '../../api/types'
import CardTable from '../../components/CardTable'
import { auditDetail, headline } from '../../lib/auditDetail'
import { auditTime } from '../../lib/auditTime'
import { auditLogLink, auditQueryParams, type AuditCondition, type AuditRange, type AuditSource } from '../../lib/auditQuery'
import { readAuditUrl, writeAuditUrl, type AuditUrlState } from '../../lib/auditUrlState'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { ACTION_COLOR, DetailParts, actorOf } from '../../lib/auditParts'
import AuditFilterPanel from './AuditFilterPanel'
import AuditSourceSwitch from './AuditSourceSwitch'
import AuditTimeRange from './AuditTimeRange'
import { AuditCategorySelect, AuditSearchInput, useAuditChoices } from './auditFilterKit'

const PAGE = 20
/** The address keys of this trail's filters, namespaced so they never clash with the page's `tab`. */
export const ACCOUNT_AUDIT_PREFIX = 'a_'

/**
 * One account's audit trail on its own page: the rows it acted in and the rows done to it, newest first, from the
 * same endpoint, with the same filters and the same rendering as the audit log. The filters live in the address
 * (namespaced), so a reload or a shared link keeps them, and "Open in audit log" carries them to the full log.
 */
export default function AccountAuditPanel({ account }: { account: string }) {
  const { t } = useTranslation()
  const { failure, retryKey } = useLoadFailure()
  const [params, setParams] = useSearchParams()
  const state = useMemo(() => readAuditUrl(params, ACCOUNT_AUDIT_PREFIX), [params])
  const { category, conditions, range, q, source, page } = state
  const [data, setData] = useState<AuditResp | null>(null)
  const [err, setErr] = useState('')
  const [loading, setLoading] = useState(true)

  const change = (patch: Partial<AuditUrlState>, keepPage = false) =>
    setParams((prev) => writeAuditUrl(prev, ACCOUNT_AUDIT_PREFIX, { ...readAuditUrl(prev, ACCOUNT_AUDIT_PREFIX), page: keepPage ? (patch.page ?? 1) : 1, ...patch }), { replace: true })

  // A preset range ends at the moment the filters were last set, not at each request, so paging cannot skip or
  // repeat rows at its edge (the same rule as the full log).
  const filterKey = JSON.stringify([category, conditions, range, q, source, account])
  const [anchor, setAnchor] = useState(() => ({ key: filterKey, at: new Date() }))
  if (anchor.key !== filterKey) setAnchor({ key: filterKey, at: new Date() })

  const load = useCallback(() => {
    setLoading(true)
    const qs = auditQueryParams(conditions, range, anchor.at)
    qs.set('account', account)
    qs.set('limit', String(PAGE))
    qs.set('offset', String((page - 1) * PAGE))
    qs.set('source', source)
    if (category) qs.set('category', category)
    if (q.trim()) qs.set('q', q.trim())
    api.get<AuditResp>(`/api/admin/audit?${qs}`)
      .then((r) => { setData(r); setErr(''); setLoading(false) })
      .catch((e) => {
        const text = failure(e)
        if (text === null) return
        setErr(text)
        setLoading(false)
      })
  }, [account, category, conditions, range, anchor, q, source, page, failure])
  useEffect(load, [load, retryKey])

  const { categories, categoryOf, categoryActions, actionOptions } = useAuditChoices(data, category)
  const action = conditions.find((c) => c.field === 'action' && c.op === 'is')?.value

  // A stale category the server does not offer would leave a silently empty trail; drop it once the answer says so.
  useEffect(() => {
    if (category && data?.categories && !data.categories.some((c) => c.key === category)) change({ category: undefined })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [category, data])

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

  const onConditions = (next: AuditCondition[]) => {
    const picked = next.find((c) => c.field === 'action' && c.op === 'is')?.value
    change({ conditions: next, ...(picked && !category ? { category: categoryOf(picked) } : {}) })
  }
  const onCategory = (v: string | undefined) => {
    // An event outside the new category would match nothing; drop it rather than show an empty trail.
    const drop = action && v && !categories.find((c) => c.key === v)?.actions.includes(action)
    change({ category: v, ...(drop ? { conditions: conditions.filter((c) => !(c.field === 'action' && c.op === 'is')) } : {}) })
  }
  void categoryActions

  return (
    <Card
      title={t('userDetail.auditTitle')}
      extra={<Link to={auditLogLink(account, { category, conditions, range, q, source })}>{t('userDetail.openAudit')}</Link>}
    >
      <Space orientation="vertical" size={12} style={{ width: '100%' }}>
        <Typography.Text type="secondary">{t('userDetail.auditHint')}</Typography.Text>
        <div className="rp-audit-toolbar" style={{ marginBottom: 0 }}>
          <AuditSourceSwitch value={source} onChange={(next: AuditSource) => change({ source: next })} />
          <AuditCategorySelect categories={categories} value={category} onChange={onCategory} />
          <AuditFilterPanel conditions={conditions} onChange={onConditions} actionOptions={actionOptions} />
          <AuditTimeRange value={range} tz={data?.timezone ?? ''} onChange={(next: AuditRange) => change({ range: next })} />
          <AuditSearchInput value={q} onChange={(next) => change({ q: next })} />
        </div>
        {err && <Alert type="error" showIcon title={err} />}
        <Typography.Text type="secondary">{data ? t('audit.total', { n: data.total }) : null}</Typography.Text>
        <CardTable<AuditEntry>
          rowKey="id"
          size="small"
          loading={loading}
          dataSource={data?.items ?? []}
          columns={columns}
          tableLayout="fixed"
          pagination={{ current: page, pageSize: PAGE, total: data?.total ?? 0, showSizeChanger: false, hideOnSinglePage: true, onChange: (p) => change({ page: p }, true) }}
        />
      </Space>
    </Card>
  )
}
