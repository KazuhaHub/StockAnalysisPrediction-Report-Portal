import { useEffect, useRef, useState, type Key, type ReactNode } from 'react'
import { Alert, App, Button, Descriptions, Drawer, Grid, Space, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { ArrowLeftOutlined, ArrowRightOutlined, CloseCircleOutlined, SyncOutlined } from '@ant-design/icons'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import Confirm from './Confirm'
import { api, errText } from '../api/client'
import { useAuth } from '../auth'
import type { BatchItem, BatchJobDetail, BatchTarget } from '../api/types'
import {
  clampText,
  executionTags,
  INPUT_TOTAL_MAX,
  InputsPreview,
  isTerminal,
  queueStatusTag,
  statusTag,
  TOOLTIP_STYLES,
} from '../lib/batchUi'
import { formatElapsed } from '../lib/taskUi'
import { loadFailure } from '../lib/loadFailure'
import { startVisiblePoll } from '../lib/visiblePoll'
import LoadGate from './LoadGate'
import CardTable from './CardTable'
import { useTableView } from './TableView'
import Expand from './Expand'
import RowExpandChevron from './RowExpandChevron'
import { RunInputs, RunRowDetails, RunTechnicalSection } from './RunRecord'
import { useFoldingRows } from './useFoldingRows'
import { notifyError } from '../lib/notify'

// itemActive reports whether a run (row) can still be cancelled: it hasn't reached a
// terminal state (succeeded / partial / failed / cancelled).
const itemActive = (s: string) => s === 'queued' || s === 'running'

const symbolOf = (it: BatchItem) => {
  try {
    const o = JSON.parse(it.inputs) as Record<string, string>
    return o.symbol || o.code || ''
  } catch {
    return ''
  }
}

// A single run is a short key/value record; only a batch's row table needs room. A phone uses the full
// screen either way. The single-run width fits the technical section's ids (a UUID beside its label and
// copy button) on one line.
export const JOB_DRAWER_WIDTH = { run: 560, batch: 680 } as const

export interface JobDetailDrawerProps {
  jobId: number | null
  onClose: () => void
  /** When given, the footer offers "Open in queue" and calls this on click (the host navigates). */
  onOpenInQueue?: () => void
  /** Raises the drawer above another one it opens over. */
  zIndex?: number
  /** The job's row count when the opener knows it, so a batch opens wide rather than widening on load. */
  rows?: number
}

// A run's detail: one run reads as a single record (inputs, times, outcome, actions); a batch job lists its
// rows, which can be cancelled one by one (per-row close) or several at once (checkbox multi-select), by the
// job's owner or an admin. Shared by the queue page (?job=) and the in-place detail over any page.
export default function JobDetailDrawer({ jobId, onClose, onOpenInQueue, zIndex, rows }: JobDetailDrawerProps) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { admin, user } = useAuth()
  const fullWidth = !Grid.useBreakpoint().md // phone: a fixed-width drawer would overflow the screen
  const [detail, setDetail] = useState<BatchJobDetail | null>(null)
  const [selected, setSelected] = useState<Key[]>([])
  // A row's details unfold and fold (Expand): the table row stays mounted while the motion plays, and
  // is mounted closed first so opening animates too (the same pattern as the installation operations).
  const { wanted, rendered, open: openRows, toggle: foldRow, reset: resetRows } = useFoldingRows<number>()
  const toggleRow = (expanded: boolean, it: BatchItem) => foldRow(expanded, it.id)
  const [targets, setTargets] = useState<BatchTarget[]>([])
  // The server answers 404 for a job that does not exist or is not the reader's; a deep link can name either.
  // The same answer for a job that is not there and one the caller may not open (403): either way polling
  // can never succeed, so it stops.
  const [notFound, setNotFound] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const stopPoll = useRef<(() => void) | null>(null)
  // The job this drawer is showing now; an answer for any other job (a request that was in flight when the
  // drawer moved on) is dropped before it can touch state or stop the new job's poll.
  const current = useRef<number | null>(null)
  const open = jobId != null
  const load = () =>
    jobId == null
      ? Promise.resolve()
      : api
          .get<BatchJobDetail>(`/api/admin/batch/jobs/${jobId}`)
          .then((d) => {
            if (current.current !== jobId) return
            setNotFound(false)
            setLoadErr('')
            setDetail(d)
          })
          .catch((e) => {
            if (current.current !== jobId) return
            const status = (e as { status?: number })?.status
            if (status === 404 || status === 403) {
              setNotFound(true)
              stopPoll.current?.()
              return
            }
            // A connection loss is not an answer: keep waiting, say nothing red.
            const text = loadFailure(e, t)
            if (text !== null) setLoadErr(text)
          })
  useEffect(() => {
    if (jobId == null) return
    setDetail(null)
    setNotFound(false)
    setLoadErr('')
    setSelected([])
    resetRows()
    current.current = jobId
    api.get<{ targets: BatchTarget[] }>('/api/admin/batch/targets').then((r) => setTargets(r?.targets || [])).catch(() => {})
    const stop = startVisiblePoll(load, 2500)
    stopPoll.current = stop
    return () => {
      stop()
      stopPoll.current = null
      current.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [jobId])

  const canCancel = detail != null && (admin || detail.job.created_by === user)
  const cancelRows = async (ids: Key[]) => {
    if (jobId == null || ids.length === 0) return
    try {
      await api.post(`/api/admin/batch/jobs/${jobId}/items/cancel`, { item_ids: ids.map(Number) })
      message.success(t('batch.msg.rowsCancelled', { n: ids.length }))
      setSelected([])
      await load()
    } catch (e) {
      notifyError(errText(e, t))
    }
  }

  const cancelJob = async () => {
    if (jobId == null) return
    try {
      await api.post(`/api/admin/batch/jobs/${jobId}/cancel`)
      message.success(t('batch.msg.cancelRequested'))
      await load()
    } catch (e) {
      notifyError(errText(e, t))
    }
  }
  // A row that has a Dify handle can be reconciled: fetch its true outcome from Dify without
  // re-running it. Rescues a run wrongly marked failed by a short timeout / dropped stream.
  const hasHandle = (it: BatchItem) => !!(it.run_id || it.conversation_id)
  const canReconcile = (it: BatchItem) => admin && hasHandle(it) && !itemActive(it.status) && it.status !== 'succeeded'
  const reconcile = async (it: BatchItem) => {
    try {
      const r = await api.post<{ status: string; note?: string }>(`/api/admin/batch/items/${it.id}/reconcile`)
      message.success(r.note ? t('queue.reconcileStillRunning') : t('queue.reconcileDone', { status: t(`batch.status.${r.status}`) }))
      await load()
    } catch (e) {
      notifyError(errText(e, t))
    }
  }
  // The footer's button on a single run cancels the JOB, like the Tasks row's quick cancel, so it ends as
  // cancelled; cancelling just its row would leave a "finished" job and raise a "run finished" notification.
  const cancelButton = (it: BatchItem, labelled: boolean) =>
    labelled ? (
      <Confirm title={t('queue.cancelConfirm')} onConfirm={cancelJob} okText={t('queue.cancelJob')}>
        <Button danger icon={<CloseCircleOutlined />}>
          {t('tasks.cancel')}
        </Button>
      </Confirm>
    ) : (
      <Confirm title={t('queue.cancelRowConfirm')} onConfirm={() => cancelRows([it.id])} okText={t('queue.cancelRow')}>
        <Button size="small" type="text" danger icon={<CloseCircleOutlined />} title={t('queue.cancelRow')} />
      </Confirm>
    )

  const cols: ColumnsType<BatchItem> = [
    { key: 'row', title: t('batch.col.row'), dataIndex: 'row_index', width: 56, minWidth: 48 },
    { key: 'inputs', title: t('batch.col.inputs'), width: 220, minWidth: 140, render: (_: unknown, it) => <InputsPreview inputs={it.inputs} rows={3} secondary={false} /> },
    { key: 'status', title: t('batch.col.status'), dataIndex: 'status', width: 100, minWidth: 92, render: (s: string) => statusTag(t, s) },
    {
      key: 'result',
      title: t('batch.col.result'),
      width: 220,
      minWidth: 140,
      render: (_: unknown, it) =>
        it.error ? (
          // Same bound as the inputs preview: a raw provider error can run to thousands of
          // characters, and an overlay that tall gets clipped by the viewport and flickers.
          // The full text is in the row's expanded detail.
          <Typography.Paragraph
            type="danger"
            ellipsis={{ rows: 3, tooltip: { title: clampText(it.error, INPUT_TOTAL_MAX), styles: TOOLTIP_STYLES } }}
            style={{ fontSize: 12, marginBottom: 0 }}
          >
            {it.error}
          </Typography.Paragraph>
        ) : it.status === 'succeeded' && symbolOf(it) ? (
          <Link to={`/stock/${encodeURIComponent(symbolOf(it))}`}>{t('queue.viewReport')}</Link>
        ) : (
          ''
        ),
    },
    {
      key: 'actions',
      title: '',
      width: 72,
      minWidth: 72,
      fixed: 'right',
      align: 'right',
      render: (_: unknown, it) => (
        <Space size={0}>
          {canReconcile(it) ? (
            <Confirm title={t('queue.reconcileConfirm')} onConfirm={() => reconcile(it)} okText={t('queue.reconcileAction')} danger={false}>
              <Button size="small" type="text" icon={<SyncOutlined />} title={t('queue.reconcile')} />
            </Confirm>
          ) : null}
          {canCancel && itemActive(it.status) ? cancelButton(it, false) : null}
        </Space>
      ),
    },
  ]
  const view = useTableView('job-rows', cols, ['row', 'actions'])
  // Selection exists only to cancel rows in bulk, so it shows only while some row can still be cancelled;
  // on a finished job every box would be a disabled control that does nothing.
  const selectable = canCancel && (detail?.items ?? []).some((it) => itemActive(it.status))
  // Once no row can be cancelled the selection column goes, and so must what was selected, or the
  // header's bulk cancel would linger with nothing on screen to clear it.
  useEffect(() => {
    if (!selectable) setSelected((v) => (v.length ? [] : v))
  }, [selectable])
  const rowSelection = selectable
    ? {
        selectedRowKeys: selected,
        onChange: setSelected,
        getCheckboxProps: (it: BatchItem) => ({ disabled: !itemActive(it.status) }),
      }
    : undefined

  const single = detail != null && detail.items.length === 1 ? detail.items[0] : null

  // One run: a record, not a table.
  const singleRun = (it: BatchItem, d: BatchJobDetail) => {
    const j = d.job
    const dash = <Typography.Text type="secondary">—</Typography.Text>
    const target = targets.find((tg) => tg.id === j.target_id)?.name || `#${j.target_id}`
    const started = it.started_at || j.started_at
    const finished = it.finished_at || j.finished_at
    // Durations are measured between instants: the strings above are zoneless, server-zone wall-clock.
    const startedMs = it.started_at_ms || j.started_at_ms || 0
    const finishedMs = it.finished_at_ms || j.finished_at_ms || 0
    let queueLine: ReactNode = null
    if (j.window_blocked) queueLine = t('queue.windowWaitHint')
    else if (j.status === 'queued') {
      queueLine = j.scheduled
        ? t('tasks.scheduledAt', { at: j.run_at })
        : j.ahead === undefined
          ? t('tasks.runStatus.queued')
          : j.ahead === 0
            ? t('tasks.next')
            : t('tasks.queuedAhead', { n: j.ahead })
    }
    const end = isTerminal(j.status) ? finishedMs : Date.now()
    const duration = startedMs && end >= startedMs ? formatElapsed(end - startedMs, t) : ''
    return (
      <>
        <Space wrap style={{ display: 'flex', marginBottom: 12 }}>
          {j.window_blocked ? queueStatusTag(t, j) : statusTag(t, it.status)}
          {executionTags(t, j)}
          {queueLine && <Typography.Text type="secondary">{queueLine}</Typography.Text>}
        </Space>
        {d.job.status === 'running' && !d.running_in_process && (
          <Alert type="info" showIcon title={t('queue.notInProcess')} description={t('queue.notInProcessHint')} />
        )}
        <Descriptions bordered size="small" column={1} styles={{ label: { width: 120 } }}>
          <Descriptions.Item label={t('queue.detail.workflow')}>{target}</Descriptions.Item>
          <Descriptions.Item label={t('batch.col.createdBy')}>{j.created_by || dash}</Descriptions.Item>
          <Descriptions.Item label={t('batch.col.inputs')}>
            <RunInputs inputs={it.inputs} />
          </Descriptions.Item>
          <Descriptions.Item label={t('queue.detail.submitted')}>{j.created_at || dash}</Descriptions.Item>
          <Descriptions.Item label={t('queue.startedAt')}>{started || dash}</Descriptions.Item>
          <Descriptions.Item label={t('queue.finishedAt')}>{finished || dash}</Descriptions.Item>
          <Descriptions.Item label={t('queue.detail.duration')}>{duration || dash}</Descriptions.Item>
          {it.error ? (
            <Descriptions.Item label={t('batch.col.error')}>
              <Typography.Text type="danger" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                {it.error}
              </Typography.Text>
            </Descriptions.Item>
          ) : null}
          {it.status === 'succeeded' && symbolOf(it) ? (
            <Descriptions.Item label={t('queue.viewReport')}>
              <Link to={`/stock/${encodeURIComponent(symbolOf(it))}`}>{t('queue.viewReport')}</Link>
            </Descriptions.Item>
          ) : null}
        </Descriptions>
        <RunTechnicalSection item={it} />
      </>
    )
  }

  const jobAction =
    detail && !single && canCancel && !isTerminal(detail.job.status) && detail.job.status !== 'cancelling' ? (
      <Confirm title={t('queue.cancelConfirm')} onConfirm={cancelJob} okText={t('queue.cancelJob')}>
        <Button danger icon={<CloseCircleOutlined />}>
          {t('queue.cancelJob')}
        </Button>
      </Confirm>
    ) : null
  const rowActions = single && (
    <Space wrap>
      {canReconcile(single) && (
        <Confirm title={t('queue.reconcileConfirm')} onConfirm={() => reconcile(single)} okText={t('queue.reconcileAction')} danger={false}>
          <Button icon={<SyncOutlined />}>{t('queue.reconcile')}</Button>
        </Confirm>
      )}
      {canCancel && itemActive(single.status) && detail?.job.status !== 'cancelling' && cancelButton(single, true)}
    </Space>
  )
  const footer =
    onOpenInQueue || rowActions || jobAction ? (
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
        {onOpenInQueue ? (
          <Button type="link" icon={<ArrowRightOutlined />} iconPlacement="end" onClick={onOpenInQueue} style={{ padding: 0 }}>
            {t('queue.openInQueue')}
          </Button>
        ) : (
          <span />
        )}
        {rowActions}
        {jobAction}
      </div>
    ) : undefined

  return (
    <Drawer
      title={detail ? t('batch.jobTitle', { id: detail.job.id }) : t('batch.jobDetail')}
      size={fullWidth ? '100%' : (detail ? !single : (rows ?? 1) > 1) ? JOB_DRAWER_WIDTH.batch : JOB_DRAWER_WIDTH.run}
      open={open}
      onClose={onClose}
      destroyOnHidden
      zIndex={zIndex}
      closeIcon={fullWidth ? <ArrowLeftOutlined aria-label={t('common.back')} /> : undefined}
      footer={detail ? footer : undefined}
      extra={
        !single && selected.length > 0 ? (
          <Confirm title={t('queue.cancelRowsConfirm', { n: selected.length })} onConfirm={() => cancelRows(selected)} okText={t('queue.cancelRowsAction')}>
            <Button danger size="small" icon={<CloseCircleOutlined />}>
              {t('queue.cancelSelected', { n: selected.length })}
            </Button>
          </Confirm>
        ) : null
      }
    >
      {notFound && <Alert type="warning" showIcon title={t('batch.jobNotFound')} />}
      {!detail && !notFound && (
        <LoadGate loading={!loadErr} error={loadErr} onRetry={() => { setLoadErr(''); void load() }} minHeight={200} title={t('common.loadFailedContent')}>
          {null}
        </LoadGate>
      )}
      {detail && single && singleRun(single, detail)}
      {detail && !single && (
        <>
          <Space wrap style={{ display: 'flex', marginBottom: 12 }}>
            {/* The rows only say "queued"; what holds them back is the job's avoided window. */}
            {detail.job.window_blocked && queueStatusTag(t, detail.job)}
            {executionTags(t, detail.job)}
            {detail.job.created_by && (
              <Typography.Text type="secondary">{t('queue.startedBy', { user: detail.job.created_by })}</Typography.Text>
            )}
            {detail.job.window_blocked && <Typography.Text type="secondary">{t('queue.windowWaitHint')}</Typography.Text>}
          </Space>
          {/* A job the queue calls "running" is not necessarily running HERE: after a restart the row
              survives while the goroutine driving it does not, and the portal reconciles it by polling
              rather than by executing. The one signal that tells an admin whether a stuck job is stuck
              in THIS process or merely being watched. Only said when it is worth saying. */}
          {detail.job.status === 'running' && !detail.running_in_process && (
            <Alert type="info" showIcon title={t('queue.notInProcess')} description={t('queue.notInProcessHint')} />
          )}
          <CardTable
            className={`${view.className} rp-job-rows`}
            components={view.components}
            tableLayout="fixed"
            openRowKeys={wanted}
            rowKey="id"
            size="small"
            rowSelection={rowSelection}
            dataSource={detail.items}
            columns={view.columns}
            pagination={{ pageSize: 20, size: 'small' }}
            scroll={{ x: view.scroll.x + 68 }}
            expandable={{
              expandedRowKeys: rendered,
              onExpand: toggleRow,
              expandRowByClick: false,
              columnWidth: 36,
              expandIcon: ({ record: it, onExpand }: { record: BatchItem; onExpand: (r: BatchItem, e: React.MouseEvent<HTMLElement>) => void }) => (
                <RowExpandChevron
                  open={wanted.includes(it.id)}
                  label={t('queue.detail.rowDetails', { row: it.row_index + 1 })}
                  onToggle={(e) => onExpand(it, e)}
                />
              ),
              expandedRowRender: (it: BatchItem) => (
                <Expand open={openRows.includes(it.id)}>
                  <div className="rp-job-row-detail">
                    <RunRowDetails item={it} />
                  </div>
                </Expand>
              ),
            }}
          />
        </>
      )}
    </Drawer>
  )
}
