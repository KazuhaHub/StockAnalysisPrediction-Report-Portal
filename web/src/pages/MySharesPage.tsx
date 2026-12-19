import { useEffect, useMemo, useState } from 'react'
import { Alert, Button, Card, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import CardTable, { type CardColumn } from '../components/CardTable'
import { useTableView } from '../components/TableView'
import LoadGate from '../components/LoadGate'
import ShareRowActions from '../components/ShareRowActions'
import ShareStateSwitch from '../components/ShareStateSwitch'
import ShareStateTag from '../components/ShareStateTag'
import { useShareEditor } from '../components/EditShareModal'
import { api } from '../api/client'
import { shareEnded, type ShareListState, type ShareRow } from '../api/shares'
import { useLoadFailure } from '../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../lib/loadFailure'
import { useSharePolicy } from '../lib/useSharePolicy'
import { formatReportDateTime } from '../lib/datetime'
import { relativeTime } from '../lib/shares'

// "My shares" (ADR 0049): the reader's own links, in the same table the administrator's console uses but
// smaller. No scope rail, no filter panel and no delete: an ended link goes away by retention.
export default function MySharesPage() {
  const { t, i18n } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure()
  const { policy, failed, retry } = useSharePolicy()
  const [rows, setRows] = useState<ShareRow[]>([])
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [state, setState] = useState<ShareListState>('live')

  const load = (opts?: LoadOpts) => {
    setLoading(true)
    setError('')
    return api.get<{ shares: ShareRow[] }>('/api/shares')
      .then((r) => { setRows(r.shares ?? []); setLoaded(true) })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const editor = useShareEditor({ admin: false, maxDays: policy?.max_days ?? null, onSaved: () => void load({ quiet: true }) })

  const shown = useMemo(() => rows.filter((r) => state === 'all' || (state === 'ended') === shareEnded(r)), [rows, state])
  const language = i18n?.language ?? 'en'
  const columns: CardColumn<ShareRow>[] = [
            { title: t('share.col.report'), key: 'report', width: 260, minWidth: 160, render: (_, r) => r.title ?? <Typography.Text type="secondary">{t('share.reportUnavailable')}</Typography.Text> },
            { title: t('share.col.state'), key: 'state', width: 150, minWidth: 110, render: (_, r) => <ShareStateTag state={r.state} locked={r.locked} /> },
            {
              title: t('share.col.expires'), key: 'expires', width: 160, minWidth: 110,
              render: (_, r) => r.expires_at
                ? <span title={formatReportDateTime(r.expires_at)}>{relativeTime(r.expires_at, language)}</span>
                : t('share.never'),
            },
            {
              title: t('share.col.opened'), key: 'opened', width: 190, minWidth: 130,
              render: (_, r) => r.views > 0 && r.last_opened_at
                ? <span title={formatReportDateTime(r.last_opened_at)}>{t('share.openedLine', { count: r.views, when: relativeTime(r.last_opened_at, language) })}</span>
                : t('share.never'),
            },
            {
              // Labelled on a phone card: Revoke and the menu are too wide for the card's corner slot.
              title: '', phoneLabel: t('table.actions'), key: 'actions', width: 150, minWidth: 150, align: 'right', fixed: 'right',
              render: (_, r) => <ShareRowActions row={r} admin={false} editDisabled={!editor.ready} onEdit={editor.edit} onChanged={() => void load({ quiet: true })} />,
            },
          ]
  const view = useTableView('my-shares', columns, ['report', 'actions'])
  return (
    <Card title={t('share.mine.title')} extra={<ShareStateSwitch value={state} onChange={setState} />}>
      <Typography.Paragraph type="secondary">{t('share.mine.intro')}</Typography.Paragraph>
      {failed && <Alert type="warning" showIcon title={t('share.limitUnknown')} action={<Button size="small" onClick={retry}>{t('common.retry')}</Button>} />}
      <LoadGate loading={loading && !loaded} error={loaded ? undefined : error} onRetry={load}>
        {loaded && error && <Alert type="error" title={error} />}
        <CardTable<ShareRow>
          rowKey="id"
          size="small"
          loading={loading}
          filtered={state !== 'all' && rows.length > 0}
          onClearFilters={() => setState('all')}
          locale={{ emptyText: t('share.mine.empty') }}
          dataSource={shown}
          pagination={{ pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }}
          columns={view.columns}
          components={view.components}
          className={view.className}
          tableLayout="fixed"
          scroll={{ x: view.scroll.x }}
        />
      </LoadGate>
      {editor.modal}
    </Card>
  )
}
