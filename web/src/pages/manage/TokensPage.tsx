import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router'
import { Alert, App, Button, Input, Space, Tag, Tooltip, Typography } from 'antd'
import { DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Confirm from '../../components/Confirm'
import { api } from '../../api/client'
import { mcpErrText } from '../../lib/mcp'
import { gridEntries, gridFromScopes, scopeRank, scopeTagText, type ScopeLevel } from '../../lib/scopes'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import type { TokenRow } from '../../api/types'
import LoadGate from '../../components/LoadGate'
import TokenSecret, { MONO } from '../../components/TokenSecret'
import { grantOf } from './tokenDraft'
import CardTable from '../../components/CardTable'
import { useTableView } from '../../components/TableView'
import type { ColumnsType } from 'antd/es/table'
import { notifyError } from '../../lib/notify'

// Bearer tokens for the machine API (/api/v1 and the legacy ingest/query routes).
// A token holds a grant of resource:level scopes (ADR 0054). Creating and editing one are pages of their own
// (TokenEditorPage); regenerating a key stays here, since it is an action on a row. A secret is shown once; the table keeps only its prefix.
export default function TokensPage() {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure()
  const { message, modal } = App.useApp()
  const [tokens, setTokens] = useState<TokenRow[]>([])
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [search, setSearch] = useState('')
  const [selected, setSelected] = useState<number[]>([])
  const navigate = useNavigate()

  const load = (opts?: LoadOpts) => {
    setLoading(true); setLoadErr('')
    return api
      .get<{ tokens: TokenRow[] }>('/api/admin/tokens')
      .then((r) => { setTokens(r.tokens || []); setLoaded(true) })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }

  useEffect(() => {
    load()
  }, [retryKey])

  // The regenerated secret is shown exactly once, so this dialog is the only chance to get it out intact (TokenSecret).
  const showSecret = (title: string, token: string) => {
    modal.success({
      title,
      // Sized so all 48 monospace chars clear the copy button and the confirm icon's indent (~40px
      // of slack measured against SF Mono, the widest of the stack). Should a font ever overrun it
      // anyway, the field scrolls and Copy still yields the whole secret: it degrades, not breaks.
      width: 640,
      content: <div style={{ marginTop: 8 }}><TokenSecret token={token} /></div>,
    })
  }

  const grantTags = (r: TokenRow) => {
    if (r.scope.startsWith('notify:')) return [{ key: 'notify', text: `${t('scope.notify')}: ${r.scope.slice(7)}`, level: 'read' as ScopeLevel }]
    const grid = gridFromScopes(grantOf(r))
    return gridEntries(grid).map(([name, level]) => ({ key: name, text: scopeTagText(t, name, level), level }))
  }
  const grantText = (r: TokenRow) => grantTags(r).map((x) => x.text).join(' ')

  const regenerate = async (id: number) => {
    try {
      const result = await api.post<{ token: string }>(`/api/admin/tokens/${id}/rotate`)
      showSecret(t('tokens.regenerated'), result.token)
      load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) }
  }

  const remove = async (id: number) => {
    await api.del(`/api/admin/tokens/${id}`)
    load({ quiet: true })
  }

  const removeSelected = async () => {
    await Promise.all(selected.map((id) => api.del(`/api/admin/tokens/${id}`)))
    setSelected([])
    message.success(t('common.done'))
    load({ quiet: true })
  }

  const cols: ColumnsType<TokenRow> = [
        { title: t('settings.tokenName'), key: 'name', dataIndex: 'name', width: 200, minWidth: 140, ellipsis: true, render: (n: string) => n || '—' },
        {
          title: t('settings.tokenValue'),
          key: 'prefix',
          dataIndex: 'prefix',
          width: 130, minWidth: 110,
          render: (prefix: string) => (
            <Typography.Text type="secondary" style={{ fontFamily: MONO }}>
              {prefix}…
            </Typography.Text>
          ),
        },
        {
          title: t('settings.tokenScope'),
          key: 'scope',
          dataIndex: 'scope',
          width: 360, minWidth: 200,
          render: (_: string, r: TokenRow) => {
            const tags = grantTags(r)
            if (tags.length === 0) return <Typography.Text type="secondary">{t('scopes.noGrant')}</Typography.Text>
            return (
              <Space size={[4, 4]} wrap>
                {tags.map((x) => <Tag key={x.key} color={scopeRank(x.level) > 1 ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>{x.text}</Tag>)}
                {r.legacy_write_only && (
                  <Tooltip title={t('scopes.legacyWriteOnlyHint')}>
                    <Tag color="gold" style={{ marginInlineEnd: 0 }}>{t('scopes.legacyWriteOnly')}</Tag>
                  </Tooltip>
                )}
              </Space>
            )
          },
        },
        { title: t('settings.tokenExpires'), key: 'expires', dataIndex: 'expires', width: 170, minWidth: 120, ellipsis: true, render: (e: string) => e || t('settings.tokenNeverExpires') },
        { title: t('settings.tokenLastUsed'), key: 'lastUsed', dataIndex: 'lastUsed', width: 170, minWidth: 120, ellipsis: true, render: (e: string) => e || '—' },
        {
          title: '',
          key: 'actions',
          fixed: 'right',
          width: 120, minWidth: 116,
          align: 'right',
          render: (_, r) => (
            <Space size={4}>
              <Tooltip title={t('common.edit')}>
                <Button size="small" icon={<EditOutlined />} aria-label={t('common.edit')} onClick={() => navigate(`/manage/tokens/${r.id}/edit`)} />
              </Tooltip>
              <Confirm title={t('tokens.regenerateConfirm')} description={t('tokens.regenerateDescription')} onConfirm={() => regenerate(r.id)} okText={t('tokens.regenerateAction')}>
                <Tooltip title={t('tokens.regenerate')}>
                  <Button size="small" icon={<ReloadOutlined />} aria-label={t('tokens.regenerate')} />
                </Tooltip>
              </Confirm>
              <Confirm title={t('common.deleteConfirm')} onConfirm={() => remove(r.id)} okText={t('tokens.deleteAction')} irreversible>
                <Tooltip title={t('common.delete')}>
                  <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
                </Tooltip>
              </Confirm>
            </Space>
          ),
        },
  ]
  const tableView = useTableView('tokens', cols, ['name', 'actions'])

  return (
    <LoadGate loading={loading && !loaded} error={loaded ? undefined : loadErr} onRetry={load}>
    <Space orientation="vertical" size={16} style={{ width: '100%' }}>
      {loaded && loadErr && <Alert type="error" title={loadErr} />}
      <Space wrap>
        <Input.Search allowClear aria-label={t('manage.listSearch')} placeholder={t('manage.listSearch')} value={search} onChange={(e) => setSearch(e.target.value)} style={{ width: 280, maxWidth: '100%' }} />
        <Button type="primary" icon={<PlusOutlined />} onClick={() => navigate('/manage/tokens/new')}>
          {t('common.add')}
        </Button>
        {selected.length > 0 && (
          <Confirm title={t('common.deleteConfirm')} onConfirm={removeSelected} okText={t('tokens.deleteSelectedAction')} irreversible>
            <Button danger icon={<DeleteOutlined />}>
              {t('common.deleteSelected')} ({selected.length})
            </Button>
          </Confirm>
        )}
      </Space>

      <CardTable<TokenRow>
        rowKey="id"
        size="small"
        loading={loading}
        filtered={!!search.trim()}
        onClearFilters={() => setSearch('')}
        dataSource={tokens.filter((token) => `${token.name} ${token.scope} ${grantText(token)} ${token.prefix}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))}
        pagination={{ pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }}
        scroll={{ x: tableView.scroll.x + 32 }}
        rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as number[]) }}
        columns={tableView.columns}
        components={tableView.components}
        className={tableView.className}
        tableLayout="fixed"
      />

    </Space>
    </LoadGate>
  )
}
