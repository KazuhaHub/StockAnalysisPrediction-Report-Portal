import { useCallback, useEffect, useState } from 'react'
import { Alert, App, Button, Card, Descriptions, Space, Typography } from 'antd'
import { ReloadOutlined } from '@ant-design/icons'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import type { McpPolicyList, McpToken, McpTokenList } from '../api/mcp'
import { mcpErrText } from '../lib/mcp'
import type { LoadOpts } from '../lib/loadFailure'
import { useLoadFailure } from '../lib/useOnReconnect'
import { notifyError } from '../lib/notify'
import Confirm from './Confirm'
import LoadGate from './LoadGate'
import McpTokenTable from './McpTokenTable'

/**
 * "MCP and API access" on an administrator's account page (ADR 0050, "Administration"): the level the account
 * acts at and the unit it comes from, and every token it holds, with revoke one and revoke all. An
 * administrator never creates a token for somebody else and never sees a value.
 */
export default function McpAccountAccessPanel({ account }: { account: string }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const base = `/api/admin/users/${encodeURIComponent(account)}/mcp/tokens`
  const { failure, retryKey } = useLoadFailure()
  const [data, setData] = useState<McpTokenList | null>(null)
  // Where the level comes from needs the unit tree, which is additive: without it the level still shows.
  const [policies, setPolicies] = useState<McpPolicyList | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async (opts?: LoadOpts) => {
    try {
      const [list, tree] = await Promise.all([
        api.get<McpTokenList>(base),
        api.get<McpPolicyList>('/api/admin/mcp/policy').catch(() => null),
      ])
      setData({ ...list, tokens: list.tokens ?? [] })
      setPolicies(tree)
      setError('')
      setLoading(false)
    } catch (e) {
      // A lost connection is not an answer: the panel keeps waiting and loads again when it returns.
      const text = failure(e, opts)
      if (text !== null) { setError(text); setLoading(false) }
    }
  }, [base, failure])
  useEffect(() => { void load() }, [load, retryKey])

  const revoke = async (token: McpToken) => {
    setBusy(true)
    try {
      await api.del(`${base}/${token.id}`)
      message.success(t('mcp.revoked'))
      await load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setBusy(false) }
  }
  const revokeAll = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ revoked: number }>(`${base}/revoke`, {})
      message.success(t('mcp.user.revokedAll', { count: r.revoked }))
      await load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setBusy(false) }
  }

  const unit = data && policies ? policies.groups.find((g) => g.id === data.policy.ou) : undefined
  // The unit that sets each surface's level, named beside the level: MCP and the API are decided apart.
  const sourceOf = (id: number | undefined) => (id === undefined ? '' : id === 0 ? t('ou.systemDefault') : (policies?.groups.find((g) => g.id === id)?.name ?? ''))
  const levelCell = (level: string, id: number | undefined) => (
    <Space wrap size={8}>
      <strong>{t(`mcp.level.${level}`)}</strong>
      {sourceOf(id) && (id
        ? <Link to={`/manage/mcp?scope=ou&ou=${id}`}>{t('mcp.user.source', { ou: sourceOf(id) })}</Link>
        : <Typography.Text type="secondary">{t('mcp.user.source', { ou: sourceOf(id) })}</Typography.Text>)}
    </Space>
  )
  const live = (data?.tokens ?? []).some((token) => token.status !== 'revoked')

  return (
    <Card
      title={t('mcp.user.title')}
      extra={<Button aria-label={t('mcp.refresh')} icon={<ReloadOutlined />} disabled={busy} onClick={() => void load()} />}
    >
      <LoadGate loading={loading} error={error} onRetry={() => { setLoading(true); void load() }} minHeight={160} title={t('mcp.loadFailed')}>
        {data && (
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('mcp.user.hint')}</Typography.Paragraph>
          {!data.enabled && <Alert type="info" showIcon title={t('mcp.user.portalOff')} action={<Link to="/manage/mcp">{t('nav.mcp')}</Link>} />}
          {data.api_enabled !== true && <Alert type="info" showIcon title={t('mcp.user.apiPortalOff')} action={<Link to="/manage/mcp">{t('nav.mcp')}</Link>} />}
          <Descriptions size="small" column={1} items={[
            { key: 'mcp', label: t('mcp.user.mcpLevel'), children: levelCell(data.policy.access, unit?.access.source_ou) },
            { key: 'api', label: t('mcp.user.apiLevel'), children: levelCell(data.policy.api_access ?? 'off', unit?.api_access?.source_ou) },
            { key: 'days', label: t('mcp.policy.maxDays'), children: t('mcp.policy.days', { count: data.policy.max_days }) },
            { key: 'methods', label: t('mcp.policy.authMethods'), children: t(`mcp.authMethods.${data.policy.auth_methods ?? 'both'}`) },
          ]} />
          <div>
            <Confirm title={t('mcp.user.revokeAllConfirm')} okText={t('mcp.user.revokeAllAction')} onConfirm={revokeAll} disabled={busy || !live}>
              <Button danger disabled={busy || !live}>{t('mcp.user.revokeAll')}</Button>
            </Confirm>
          </div>
          <McpTokenTable tokens={data.tokens} busy={busy} onRevoke={revoke} />
        </Space>
        )}
      </LoadGate>
    </Card>
  )
}
