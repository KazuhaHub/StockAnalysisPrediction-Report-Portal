import OrgUnitTreeSelect from '../../components/OrgUnitTreeSelect'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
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
//
// The filters and the page are in the address (q, unit, kind, use, active, page), as the share links list keeps
// its own, so a view can be sent or bookmarked and survives a reload. The scope rail owns `scope` and `ou`;
// the unit filter is therefore `unit`.

const PAGE = 20
const USES = ['never', '7', '30', '90'] as const
type Use = (typeof USES)[number]
const KINDS = ['personal', 'oauth']

interface View { q: string; unit: number | undefined; kind: string; use: Use | ''; active: boolean; page: number }

function readView(params: URLSearchParams): View {
  const unit = Number(params.get('unit'))
  const use = params.get('use') as Use
  const page = Number(params.get('page'))
  return {
    q: params.get('q') ?? '',
    unit: Number.isInteger(unit) && unit > 0 ? unit : undefined,
    kind: KINDS.includes(params.get('kind') ?? '') ? (params.get('kind') as string) : '',
    use: USES.includes(use) ? use : '',
    active: params.get('active') === '1',
    page: Number.isInteger(page) && page > 1 ? page : 1,
  }
}

/** The address after a change. Anything that changes what the list shows goes back to page one. */
function patchView(current: URLSearchParams, patch: Partial<View>): URLSearchParams {
  const next = new URLSearchParams(current)
  const set = (key: string, value: string) => { if (value) next.set(key, value); else next.delete(key) }
  let resets = false
  if (patch.q !== undefined) { set('q', patch.q.trim()); resets = true }
  if ('unit' in patch) { set('unit', patch.unit ? String(patch.unit) : ''); resets = true }
  if (patch.kind !== undefined) { set('kind', patch.kind); resets = true }
  if (patch.use !== undefined) { set('use', patch.use); resets = true }
  if (patch.active !== undefined) { set('active', patch.active ? '1' : ''); resets = true }
  if (patch.page !== undefined) set('page', patch.page > 1 ? String(patch.page) : '')
  else if (resets) next.delete('page')
  return next
}

export default function McpPortalTokens({ ou }: { ou?: number }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { catchLoad, retryKey } = useLoadFailure()
  const [params, setParams] = useSearchParams()
  const view = useMemo(() => readView(params), [params])
  const [version, setVersion] = useState(0)
  const [data, setData] = useState<McpAdminTokenList | null>(null)
  const [loading, setLoading] = useState(true)
  const [fetching, setFetching] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // Unit names for the filter, only where the scope does not already fix the unit. Additive: no list, no filter.
  const [units, setUnits] = useState<McpPolicyList | null>(null)
  useEffect(() => {
    if (ou !== undefined) return
    api.get<McpPolicyList>('/api/admin/mcp/policy').then(setUnits).catch(() => setUnits(null))
  }, [ou])

  // A change is made on the address as it is when the change happens, not as it was when the code that makes
  // it was created: the search waits a moment, and another filter may change meanwhile.
  const latestParams = useRef(params)
  latestParams.current = params
  const go = (patch: Partial<View>) => setParams(patchView(latestParams.current, patch))

  // Typing waits for a pause before it asks the server, and takes the address's value when it changes from
  // outside (Back, a link).
  const [search, setSearch] = useState(view.q)
  useEffect(() => { setSearch(view.q) }, [view.q])
  useEffect(() => {
    if (search.trim() === view.q) return
    const timer = setTimeout(() => go({ q: search }), 300)
    return () => clearTimeout(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [search])

  const query = useMemo(() => {
    const before = view.use === '7' || view.use === '30' || view.use === '90' ? dayjs().subtract(Number(view.use), 'day').toISOString() : undefined
    return qs({
      account: view.q || undefined,
      ou: ou ?? view.unit,
      kind: view.kind || undefined,
      never_used: view.use === 'never' ? 1 : undefined,
      last_used_before: before,
      active: view.active ? 1 : undefined,
      limit: PAGE,
      offset: (view.page - 1) * PAGE,
    })
    // The cut-off is "now" when the filter is chosen, not on every render.
  }, [view, ou])

  // A newer request supersedes an older answer, so a slow list never overwrites the one now being looked at.
  const latest = useRef(0)
  useEffect(() => {
    const mine = ++latest.current
    setError('')
    setFetching(true)
    const opts: LoadOpts | undefined = version > 0 ? { quiet: true } : undefined
    const settled = () => { if (mine === latest.current) { setLoading(false); setFetching(false) } }
    api.get<McpAdminTokenList>(`/api/admin/mcp/tokens${query}`)
      .then((r) => { if (mine === latest.current) setData({ ...r, tokens: r.tokens ?? [] }) })
      .then(...settleOnAnswer(settled, opts))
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

  const filtered = !!(view.q || view.unit !== undefined || view.kind || view.use || view.active)
  const clear = () => {
    const next = new URLSearchParams(params)
    for (const key of ['q', 'unit', 'kind', 'use', 'active', 'page']) next.delete(key)
    setSearch('')
    setParams(next)
  }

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
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              style={{ width: 220, maxWidth: '100%' }}
            />
            {ou === undefined && units && (
              <div style={{ minWidth: 180 }}>
                <OrgUnitTreeSelect
                  groups={units.groups}
                  includeDefault
                  defaultLabel={t('users.defaultGroupTag')}
                  allowClear
                  aria-label={t('mcp.col.ou')}
                  placeholder={t('mcp.page.filterOU')}
                  value={view.unit}
                  onChange={(v) => go({ unit: v === undefined ? undefined : Number(v) })}
                />
              </div>
            )}
            <Select
              allowClear
              aria-label={t('mcp.col.kind')}
              placeholder={t('mcp.page.filterKind')}
              value={view.kind || undefined}
              onChange={(v?: string) => go({ kind: v ?? '' })}
              options={KINDS.map((k) => ({ value: k, label: t(`mcp.kind.${k}`) }))}
              style={{ minWidth: 140 }}
            />
            <Select
              allowClear
              aria-label={t('mcp.col.lastUsed')}
              placeholder={t('mcp.page.filterUse')}
              value={view.use || undefined}
              onChange={(v?: Use) => go({ use: v ?? '' })}
              options={[
                { value: 'never', label: t('mcp.page.useNever') },
                { value: '7', label: t('mcp.page.use7') },
                { value: '30', label: t('mcp.page.use30') },
                { value: '90', label: t('mcp.page.use90') },
              ]}
              style={{ minWidth: 180 }}
            />
            <Checkbox checked={view.active} onChange={(e) => go({ active: e.target.checked })}>{t('mcp.page.activeOnly')}</Checkbox>
          </Space>
          <McpTokenTable
            portal
            tokens={data?.tokens ?? []}
            loading={fetching}
            busy={busy}
            onRevoke={revoke}
            filtered={filtered}
            onClearFilters={clear}
            pagination={{ current: view.page, pageSize: PAGE, total: data?.total ?? 0, hideOnSinglePage: true, showSizeChanger: false, onChange: (page) => go({ page }) }}
          />
        </Space>
      </LoadGate>
    </Card>
  )
}
