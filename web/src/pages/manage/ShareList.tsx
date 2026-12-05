import { useEffect, useMemo, useRef, useState } from 'react'
import { Alert, App, Button, Input, Tooltip, Typography } from 'antd'
import { SearchOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import CardTable from '../../components/CardTable'
import Confirm from '../../components/Confirm'
import FilterPanel, { type FilterField } from '../../components/FilterPanel'
import LoadGate from '../../components/LoadGate'
import ShareRowActions from '../../components/ShareRowActions'
import ShareStateSwitch from '../../components/ShareStateSwitch'
import ShareStateTag from '../../components/ShareStateTag'
import { useShareEditor } from '../../components/EditShareModal'
import { useTableView } from '../../components/TableView'
import { api } from '../../api/client'
import { shareEnded, type ShareAdminList, type ShareAdminRow, type ShareBulkResult } from '../../api/shares'
import { fromConditions, isFiltered, listQuery, patchConsole, readConsole, SHARE_PAGE_SIZE, toConditions, type ShareFilterField } from '../../lib/shareConsole'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { useSharePolicy } from '../../lib/useSharePolicy'
import { shareErrText } from '../../lib/shareErrors'
import { notifyError } from '../../lib/notify'
import { formatReportDateTime } from '../../lib/datetime'
import { relativeTime } from '../../lib/shares'
import ShareDetailDrawer from './ShareDetailDrawer'

// The share links list (ADR 0049, "Admin console"): the links in force first, five headline columns, and
// everything else (search, state, filters, sort, page, the open drawer) in the address. The same list is
// shown for the whole portal and for one unit chosen in the scope rail.

const ago = (n: number) => () => [dayjs().subtract(n, 'day'), dayjs()] as [dayjs.Dayjs, dayjs.Dayjs]
const ahead = (n: number) => () => [dayjs(), dayjs().add(n, 'day')] as [dayjs.Dayjs, dayjs.Dayjs]

export default function ShareList({ ou, refresh = 0 }: {
  ou?: number
  /** Changes when something beside the list changed what it shows (a unit's policy was saved): read it again. */
  refresh?: number
}) {
  const { t, i18n } = useTranslation()
  const { message } = App.useApp()
  const { catchLoad, retryKey } = useLoadFailure()
  const [params, setParams] = useSearchParams()
  const query = useMemo(() => readConsole(params), [params])
  const key = listQuery(query, ou)
  const { policy, failed: policyFailed, retry: retryPolicy } = useSharePolicy()
  const language = i18n?.language ?? 'en'

  const [data, setData] = useState<ShareAdminList | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<number[]>([])
  const [search, setSearch] = useState(query.q)
  const [version, setVersion] = useState(0)
  const reload = () => setVersion((v) => v + 1)

  // A change is made on the address as it is when the change happens, not as it was when the code that
  // makes it was created: the search waits a moment, and the state or a filter may change meanwhile.
  const latestParams = useRef(params)
  latestParams.current = params
  const go = (patch: Parameters<typeof patchConsole>[1]) => setParams(patchConsole(latestParams.current, patch))

  // The request for the address. A newer one supersedes an older answer, so a slow list never overwrites
  // the one the person is now looking at.
  const latest = useRef(0)
  useEffect(() => {
    const mine = ++latest.current
    setError('')
    const opts: LoadOpts | undefined = version > 0 || refresh > 0 ? { quiet: true } : undefined
    api.get<ShareAdminList>(`/api/admin/shares?${key}`)
      .then((r) => { if (mine === latest.current) setData(r) })
      .then(...settleOnAnswer(() => { if (mine === latest.current) setLoading(false) }, opts))
      .catch(catchLoad((text) => { if (mine === latest.current) setError(text) }, opts))
  }, [key, version, refresh, retryKey]) // eslint-disable-line react-hooks/exhaustive-deps
  // A selection belongs to the answer it was made in.
  useEffect(() => { setSelected([]) }, [key])

  // Typing waits for a pause before it asks the server, and takes the address's value when it changes
  // from outside (Back, a link).
  useEffect(() => { setSearch(query.q) }, [query.q])
  useEffect(() => {
    if (search.trim() === query.q) return
    const timer = setTimeout(() => go({ q: search }), 300)
    return () => clearTimeout(timer)
  }, [search]) // eslint-disable-line react-hooks/exhaustive-deps

  const editor = useShareEditor({ admin: true, maxDays: policy?.max_days ?? null, onSaved: reload })
  const rows = data?.shares ?? []
  const picked = rows.filter((r) => selected.includes(r.id))
  const anyLive = picked.some((r) => !shareEnded(r))
  const allEnded = picked.length > 0 && picked.every(shareEnded)

  const bulk = async (action: 'revoke' | 'delete') => {
    try {
      const ids = action === 'revoke' ? picked.filter((r) => !shareEnded(r)).map((r) => r.id) : picked.map((r) => r.id)
      const r = await api.post<ShareBulkResult>('/api/admin/shares/bulk', { action, ids })
      message.success(t(action === 'revoke' ? 'share.bulk.revoked' : 'share.bulk.deleted', { count: r.changed }) + (r.skipped ? ` ${t('share.bulk.skipped', { count: r.skipped })}` : ''))
      setSelected([])
      reload()
    } catch (e) {
      notifyError(shareErrText(e, t))
    }
  }

  const sorted = (name: string) => (query.sort === name ? 'ascend' as const : query.sort === `-${name}` ? 'descend' as const : null)
  const cols = [
    {
      title: t('share.col.report'), key: 'report', width: 280, minWidth: 160,
      render: (_: unknown, r: ShareAdminRow) => (
        <div>
          <Button type="link" size="small" style={{ padding: 0, height: 'auto', whiteSpace: 'normal', textAlign: 'start' }} onClick={() => go({ share: r.id })}>
            {r.title ?? t('share.reportUnavailable')}
          </Button>
          <div><Typography.Text type="secondary">{[r.symbol, r.version_label].filter(Boolean).join(' · ') || `#${r.report_id}`}</Typography.Text></div>
        </div>
      ),
    },
    {
      title: t('share.col.sharer'), key: 'sharer', width: 170, minWidth: 110,
      render: (_: unknown, r: ShareAdminRow) => (
        <div>
          <div>{r.sharer}</div>
          {/* The login is what the Sharer's username filter matches; the display name may differ from it. */}
          <Typography.Text type="secondary" title={`${t('share.f.sharerLogin')}: ${r.created_by}`}>
            {[r.created_by !== r.sharer ? r.created_by : '', r.ou?.name].filter(Boolean).join(' · ')}
          </Typography.Text>
        </div>
      ),
    },
    {
      title: t('share.col.created'), key: 'created', width: 150, minWidth: 100, sorter: true, sortOrder: sorted('created'),
      render: (_: unknown, r: ShareAdminRow) => <span title={formatReportDateTime(r.created_at)}>{relativeTime(r.created_at, language)}</span>,
    },
    { title: t('share.col.state'), key: 'state', width: 150, minWidth: 110, render: (_: unknown, r: ShareAdminRow) => <ShareStateTag state={r.state} locked={r.locked} reason={r.reason} /> },
    {
      title: t('share.col.expires'), key: 'expires', width: 150, minWidth: 100, sorter: true, sortOrder: sorted('expires'),
      render: (_: unknown, r: ShareAdminRow) => r.expires_at
        ? <span title={formatReportDateTime(r.expires_at)}>{relativeTime(r.expires_at, language)}</span>
        : t('share.never'),
    },
    {
      title: t('share.col.opened'), key: 'opened', width: 190, minWidth: 110, sorter: true, sortOrder: sorted('opened'),
      render: (_: unknown, r: ShareAdminRow) => r.views > 0 && r.last_opened_at
        ? <span title={formatReportDateTime(r.last_opened_at)}>{t('share.openedLine', { count: r.views, when: relativeTime(r.last_opened_at, language) })}</span>
        : t('share.never'),
    },
    {
      title: t('share.col.passcode'), key: 'passcode', width: 120, minWidth: 90,
      render: (_: unknown, r: ShareAdminRow) => t(r.has_passcode ? 'share.passcode.yes' : 'share.passcode.no'),
    },
    {
      title: '', key: 'actions', width: 150, align: 'right' as const, fixed: 'right' as const,
      render: (_: unknown, r: ShareAdminRow) => <ShareRowActions row={r} admin canDelete editDisabled={!editor.ready} onEdit={editor.edit} onChanged={reload} />,
    },
  ]
  // Created and Passcode are in the column menu; the five headline columns are what the list leads with.
  const tableView = useTableView<ShareAdminRow>('shares', cols, ['report', 'state', 'actions'], {}, ['created', 'passcode'])

  const fields: FilterField<ShareFilterField>[] = [
    { key: 'sharer', kind: 'text', label: t('share.f.sharerLogin') },
    { key: 'report', kind: 'text', integer: true, label: t('share.f.report') },
    { key: 'passcode', kind: 'choice', label: t('share.f.passcode'), options: [{ value: 'yes', label: t('share.passcode.yes') }, { value: 'no', label: t('share.passcode.no') }] },
    { key: 'opened', kind: 'choice', label: t('share.f.opened'), options: [{ value: 'yes', label: t('share.f.openedYes') }, { value: 'never', label: t('share.f.openedNever') }] },
    { key: 'no_expiry', kind: 'choice', label: t('share.f.noExpiry'), options: [{ value: '1', label: t('share.f.noExpiryYes') }] },
    { key: 'created', kind: 'date-range', label: t('share.col.created'), presets: [{ label: t('share.f.last7'), range: ago(7) }, { label: t('share.f.last30'), range: ago(30) }] },
    { key: 'expires', kind: 'date-range', label: t('share.col.expires'), presets: [{ label: t('share.f.next7'), range: ahead(7) }, { label: t('share.f.next30'), range: ahead(30) }] },
    { key: 'last_opened', kind: 'date-range', label: t('share.f.lastOpened'), presets: [{ label: t('share.f.last7'), range: ago(7) }, { label: t('share.f.last30'), range: ago(30) }] },
  ]
  const filtered = isFiltered(query)
  const clear = () => { setSearch(''); go({ q: '', state: 'live', filters: {} }) }

  return (
    <div>
      <div className="rp-share-toolbar">
        <Input
          allowClear
          prefix={<SearchOutlined />}
          className="rp-share-toolbar__search"
          aria-label={t('manage.listSearch')}
          placeholder={t('share.search')}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <ShareStateSwitch value={query.state} onChange={(state) => go({ state })} />
        <FilterPanel fields={fields} conditions={toConditions(query.filters)} onChange={(next) => go({ filters: fromConditions(next) })} />
      </div>
      {picked.length > 0 && (
        <div className="rp-share-selection" role="status">
          <Typography.Text>{t('share.bulk.selected', { count: picked.length })}</Typography.Text>
          <Confirm
            title={t('share.bulk.revokeTitle', { count: picked.filter((r) => !shareEnded(r)).length })}
            description={t('share.revokeBody')}
            okText={t('share.revokeAction')}
            irreversible
            onConfirm={() => bulk('revoke')}
          >
            <Button danger disabled={!anyLive}>{t('share.revoke')}</Button>
          </Confirm>
          <Tooltip title={allEnded ? undefined : t('share.bulk.deleteLive')}>
            <span>
              <Confirm
                title={t('share.bulk.deleteTitle', { count: picked.length })}
                description={t('share.deleteBody')}
                okText={t('share.deleteAction')}
                irreversible
                disabled={!allEnded}
                onConfirm={() => bulk('delete')}
              >
                <Button danger disabled={!allEnded}>{t('share.delete')}</Button>
              </Confirm>
            </span>
          </Tooltip>
          <Button type="link" onClick={() => setSelected([])}>{t('share.bulk.clear')}</Button>
        </div>
      )}
      {policyFailed && <Alert type="warning" showIcon title={t('share.limitUnknown')} action={<Button size="small" onClick={retryPolicy}>{t('common.retry')}</Button>} />}
      <LoadGate loading={loading && !data} error={data ? undefined : error} onRetry={reload}>
        <CardTable<ShareAdminRow>
          rowKey="id"
          size="small"
          loading={loading && !data ? false : undefined}
          filtered={filtered}
          onClearFilters={clear}
          locale={{ emptyText: filtered ? undefined : t(ou ? 'share.console.emptyUnit' : 'share.console.empty') }}
          rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as number[]) }}
          dataSource={rows}
          onRow={(r) => ({
            style: { cursor: 'pointer' },
            onClick: (e) => {
              // Only a click on the row itself: a control inside it, or a menu or confirmation that React
              // bubbles up from a portal, is that control's own.
              const target = e.target as HTMLElement
              if (!e.currentTarget.contains(target) || target.closest('button, a, input, label, .ant-checkbox-wrapper, [role="menuitem"]')) return
              if (window.getSelection()?.toString()) return
              go({ share: r.id })
            },
          })}
          columns={tableView.columns}
          components={tableView.components}
          className={tableView.className}
          tableLayout="fixed"
          scroll={{ x: tableView.scroll.x + 32 }}
          onChange={(pagination, _filters, sorter) => {
            const s = Array.isArray(sorter) ? sorter[0] : sorter
            const sort = s?.order ? `${s.order === 'descend' ? '-' : ''}${String(s.columnKey)}` : ''
            if (sort !== query.sort) go({ sort })
            else if (pagination.current && pagination.current !== query.page) go({ page: pagination.current })
          }}
          pagination={{ current: query.page, pageSize: SHARE_PAGE_SIZE, total: data?.total ?? 0, showSizeChanger: false, hideOnSinglePage: true }}
        />
      </LoadGate>
      {error && data && <Typography.Text type="danger">{error}</Typography.Text>}
      {editor.modal}
      <ShareDetailDrawer id={query.share} refresh={version + refresh} editDisabled={!editor.ready} onClose={() => go({ share: 0 })} onChanged={reload} onEdit={editor.edit} />
    </div>
  )
}
