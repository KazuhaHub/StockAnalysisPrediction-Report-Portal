import { useEffect, useMemo, useRef, useState } from 'react'
import { App, Card, Checkbox, Input, Select, Space, Typography } from 'antd'
import { SearchOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'
import { api, qs } from '../../api/client'
import type { McpAdminTokenList, McpPolicyList, McpToken } from '../../api/mcp'
import LoadGate from '../../components/LoadGate'
import McpTokenTable from '../../components/McpTokenTable'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { mcpErrText } from '../../lib/mcp'
import { notifyError } from '../../lib/notify'
import { useLoadFailure } from '../../lib/useOnReconnect'

// Every account token in the portal (ADR 0050, "Administration"), filterable by account, unit, kind and last
// use, with revoke. Inside a unit's scope the unit is the scope rail's choice and the list is that unit and
// the units below it. A value is never shown: the table carries only a prefix.

const PAGE = 20
type Use = '' | 'never' | '7' | '30' | '90'

export default function McpPortalTokens({ ou }: { ou?: number }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { catchLoad, retryKey } = useLoadFailure()
  const [account, setAccount] = useState('')
  const [accountQ, setAccountQ] = useState('')
  const [unit, setUnit] = useState<number | undefined>(undefined)
  const [kind, setKind] = useState('')
  const [use, setUse] = useState<Use>('')
  const [activeOnly, setActiveOnly] = useState(false)
  const [page, setPage] = useState(1)
  const [version, setVersion] = useState(0)
  const [data, setData] = useState<McpAdminTokenList | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // Unit names for the filter, only where the scope does not already fix the unit. Additive: no list, no filter.
  const [units, setUnits] = useState<McpPolicyList | null>(null)
  useEffect(() => {
    if (ou !== undefined) return
    api.get<McpPolicyList>('/api/admin/mcp/policy').then(setUnits).catch(() => setUnits(null))
  }, [ou])

  // Typing waits for a pause before it asks the server.
  useEffect(() => {
    const timer = setTimeout(() => { setAccountQ(account.trim()); setPage(1) }, 300)
    return () => clearTimeout(timer)
  }, [account])

  const query = useMemo(() => {
    const before = use === '7' || use === '30' || use === '90' ? dayjs().subtract(Number(use), 'day').toISOString() : undefined
    return qs({
      account: accountQ || undefined,
      ou: ou ?? unit,
      kind: kind || undefined,
      never_used: use === 'never' ? 1 : undefined,
      last_used_before: before,
      active: activeOnly ? 1 : undefined,
      limit: PAGE,
      offset: (page - 1) * PAGE,
    })
    // The cut-off is "now" when the filter is chosen, not on every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [accountQ, ou, unit, kind, use, activeOnly, page])

  const latest = useRef(0)
  useEffect(() => {
    const mine = ++latest.current
    setError('')
    const opts: LoadOpts | undefined = version > 0 ? { quiet: true } : undefined
    api.get<McpAdminTokenList>(`/api/admin/mcp/tokens${query}`)
      .then((r) => { if (mine === latest.current) setData({ ...r, tokens: r.tokens ?? [] }) })
      .then(...settleOnAnswer(() => { if (mine === latest.current) setLoading(false) }, opts))
      .catch(catchLoad((text) => { if (mine === latest.current) setError(text) }, opts))
  }, [query, version, retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const revoke = async (token: McpToken) => {
    setBusy(true)
    try {
      await api.del(`/api/admin/users/${encodeURIComponent(token.username)}/mcp/tokens/${token.id}`)
      message.success(t('mcp.revoked'))
      setVersion((v) => v + 1)
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setBusy(false) }
  }

  const filtered = !!(accountQ || unit !== undefined || kind || use || activeOnly)
  const clear = () => { setAccount(''); setUnit(undefined); setKind(''); setUse(''); setActiveOnly(false); setPage(1) }
  const reset = <T,>(set: (v: T) => void) => (v: T) => { set(v); setPage(1) }

  return (
    <Card size="small" title={t('mcp.page.tokens')} extra={data ? <Typography.Text type="secondary">{t('mcp.page.total', { count: data.total })}</Typography.Text> : undefined}>
      <LoadGate loading={loading} error={error} onRetry={() => setVersion((v) => v + 1)} minHeight={160}>
        <Space orientation="vertical" size={12} style={{ width: '100%' }}>
          <Typography.Text type="secondary">{t('mcp.page.tokensHint')}</Typography.Text>
          <Space wrap>
            <Input
              allowClear
              prefix={<SearchOutlined />}
              aria-label={t('mcp.page.filterAccount')}
              placeholder={t('mcp.page.filterAccount')}
              value={account}
              onChange={(e) => setAccount(e.target.value)}
              style={{ width: 220, maxWidth: '100%' }}
            />
            {ou === undefined && units && (
              <Select
                allowClear
                showSearch={{ optionFilterProp: 'label' }}
                aria-label={t('mcp.col.ou')}
                placeholder={t('mcp.page.filterOU')}
                value={unit}
                onChange={reset(setUnit)}
                options={units.groups.map((g) => ({ value: g.id, label: g.name }))}
                style={{ minWidth: 180 }}
              />
            )}
            <Select
              allowClear
              aria-label={t('mcp.col.name')}
              placeholder={t('mcp.page.filterKind')}
              value={kind || undefined}
              onChange={(v) => { setKind(v ?? ''); setPage(1) }}
              options={[{ value: 'personal', label: t('mcp.kind.personal') }, { value: 'oauth', label: t('mcp.kind.oauth') }]}
              style={{ minWidth: 140 }}
            />
            <Select
              allowClear
              aria-label={t('mcp.col.lastUsed')}
              placeholder={t('mcp.page.filterUse')}
              value={use || undefined}
              onChange={(v) => { setUse((v ?? '') as Use); setPage(1) }}
              options={[
                { value: 'never', label: t('mcp.page.useNever') },
                { value: '7', label: t('mcp.page.use7') },
                { value: '30', label: t('mcp.page.use30') },
                { value: '90', label: t('mcp.page.use90') },
              ]}
              style={{ minWidth: 180 }}
            />
            <Checkbox checked={activeOnly} onChange={(e) => { setActiveOnly(e.target.checked); setPage(1) }}>{t('mcp.page.activeOnly')}</Checkbox>
          </Space>
          <McpTokenTable
            portal
            tokens={data?.tokens ?? []}
            busy={busy}
            onRevoke={revoke}
            filtered={filtered}
            onClearFilters={clear}
            pagination={{ current: page, pageSize: PAGE, total: data?.total ?? 0, hideOnSinglePage: true, showSizeChanger: false, onChange: setPage }}
          />
        </Space>
      </LoadGate>
    </Card>
  )
}
