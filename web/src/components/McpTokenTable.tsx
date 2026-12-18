import { Link } from 'react-router'
import { Button, Space, Tag, Typography } from 'antd'
import type { TablePaginationConfig } from 'antd'
import type { ColumnType } from 'antd/es/table'
import { useTranslation } from 'react-i18next'
import CardTable from './CardTable'
import Confirm from './Confirm'
import StatusTag from './StatusTag'
import { useTableView } from './TableView'
import { auditTime } from '../lib/auditTime'
import { mcpStatusTone } from '../lib/mcp'
import { tokenSurfaces, type McpToken } from '../api/mcp'
import { gridEntries, gridFromScopes, scopeRank, scopeTagText } from '../lib/scopes'

/**
 * Account tokens as a table (cards on a phone): the one list behind the account page, an account's admin
 * page and the portal-wide console. The portal-wide list adds who holds each token and in which unit.
 * A token's value is never in the data, only its prefix. The address a token was last used from is a column
 * the column menu offers but the list does not lead with.
 */
export default function McpTokenTable({
  tokens,
  loading,
  portal,
  busy,
  onRevoke,
  pagination,
  filtered,
  onClearFilters,
  apps,
}: {
  tokens: McpToken[]
  loading?: boolean
  /** Add the account and unit columns. */
  portal?: boolean
  /** A revoke is in flight: every revoke button waits. */
  busy?: boolean
  onRevoke: (token: McpToken) => void | Promise<unknown>
  pagination?: false | TablePaginationConfig
  filtered?: boolean
  onClearFilters?: () => void
  /** The list is the account's connected apps: it keeps its own saved column view. */
  apps?: boolean
}) {
  const { t } = useTranslation()
  const stamp = (value: string) => (value ? auditTime(value, '').text : '')
  const columns: ColumnType<McpToken>[] = [
    {
      key: 'name',
      title: t('mcp.col.name'),
      dataIndex: 'name',
      minWidth: 180,
      render: (_: string, token) => (
        <div>
          <Typography.Text strong>{token.name}</Typography.Text>
          <div>
            {/* An app's token is replaced every hour, so its prefix would be a different one each time: not shown. */}
            {token.kind !== 'oauth' && <Typography.Text type="secondary" className="rp-mono">{token.prefix}… </Typography.Text>}
            <Typography.Text type="secondary">{t(`mcp.kind.${token.kind}`)}</Typography.Text>
          </div>
        </div>
      ),
    },
    ...(portal ? [
      {
        key: 'account',
        title: t('mcp.col.account'),
        dataIndex: 'username',
        render: (name: string) => <Link to={`/manage/users/${encodeURIComponent(name)}`}>{name}</Link>,
      },
      { key: 'ou', title: t('mcp.col.ou'), dataIndex: 'ou_name', render: (name?: string) => name || '—' },
    ] : []),
    {
      // Where the token works: an account token is made for MCP, the API or both, and an app's is always MCP.
      key: 'surfaces',
      title: t('mcp.col.surfaces'),
      dataIndex: 'surfaces',
      render: (_: unknown, token) => (
        <Space size={[4, 4]} wrap>
          {tokenSurfaces(token).map((surface) => <Tag key={surface} className="rp-surface-tag" style={{ marginInlineEnd: 0 }}>{t(`mcp.surface.${surface}`)}</Tag>)}
        </Space>
      ),
    },
    {
      key: 'level',
      title: t('mcp.col.level'),
      dataIndex: 'level',
      render: (_: string, token) => (
        <div>
          <span>{t(`mcp.level.${token.level}`)}</span>
          <div>
            {token.scopes
              ? <Space size={[4, 4]} wrap>{gridEntries(gridFromScopes(token.scopes)).map(([name, level]) => (
                <Tag key={name} color={scopeRank(level) > 1 ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>{scopeTagText(t, name, level)}</Tag>
              ))}</Space>
              : <Typography.Text type="secondary">{t('scopes.accountDefault')}</Typography.Text>}
          </div>
          {token.status === 'active' && token.effective_level && token.effective_level !== token.level && (
            <div><Typography.Text type="secondary">{t('mcp.effectiveAt', { level: t(`mcp.level.${token.effective_level}`) })}</Typography.Text></div>
          )}
        </div>
      ),
    },
    { key: 'created', title: t('mcp.col.created'), dataIndex: 'created_at', render: (v: string) => stamp(v) },
    {
      key: 'lastUsed',
      title: t('mcp.col.lastUsed'),
      dataIndex: 'last_used_at',
      render: (v: string) => v ? stamp(v) : <Typography.Text type="secondary">{t('mcp.neverUsed')}</Typography.Text>,
    },
    {
      key: 'address',
      title: t('mcp.col.address'),
      dataIndex: 'last_used_ip',
      render: (ip: string) => ip ? <Typography.Text className="rp-mono">{ip}</Typography.Text> : '—',
    },
    {
      key: 'expires',
      title: t('mcp.col.expires'),
      dataIndex: 'expires_at',
      // A permanent token reads "Never"; one cut short by a lowered unit limit shows the date it really ends.
      render: (v: string, token) => (token.never_expires && (!token.effective_expires_at || token.effective_expires_at === v)
        ? t('mcp.never')
        : stamp(token.effective_expires_at || v)),
    },
    {
      key: 'status',
      title: t('mcp.col.status'),
      dataIndex: 'status',
      render: (_: string, token) => <StatusTag tone={mcpStatusTone(token.status)}>{t(`mcp.status.${token.status}`)}</StatusTag>,
    },
    {
      key: 'actions',
      title: '',
      fixed: 'right',
      align: 'right',
      render: (_: unknown, token) => token.status === 'revoked' ? null : (
        <Confirm
          title={t(token.kind === 'oauth' ? 'mcp.apps.revokeConfirm' : 'mcp.revokeConfirm', { name: token.name })}
          okText={t(token.kind === 'oauth' ? 'mcp.apps.revokeAction' : 'mcp.revokeAction')}
          onConfirm={() => onRevoke(token)}
          disabled={busy}
        >
          <Button size="small" danger disabled={busy} aria-label={`${t(token.kind === 'oauth' ? 'mcp.apps.revoke' : 'mcp.revoke')} ${token.name}`}>
            {t(token.kind === 'oauth' ? 'mcp.apps.revoke' : 'mcp.revoke')}
          </Button>
        </Confirm>
      ),
    },
  ]
  // One saved view per list: the portal-wide list has two more columns than an account's own.
  const view = useTableView<McpToken>(portal ? 'mcp-tokens-portal' : apps ? 'mcp-apps' : 'mcp-tokens', columns, ['name', 'actions'], {}, ['address'])
  return (
    <CardTable<McpToken>
      rowKey="id"
      size="small"
      loading={loading}
      dataSource={tokens}
      filtered={filtered}
      onClearFilters={onClearFilters}
      pagination={pagination ?? { pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }}
      columns={view.columns}
      components={view.components}
      className={view.className}
      scroll={{ x: view.scroll.x + 32 }}
      locale={filtered ? undefined : { emptyText: t('mcp.empty') }}
    />
  )
}
