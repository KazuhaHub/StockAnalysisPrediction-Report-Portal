import { useRef, useState } from 'react'
import { App, Button, Dropdown, Modal, Space, Spin, Typography } from 'antd'
import { DownOutlined, DownloadOutlined, FilePdfOutlined, FileZipOutlined } from '@ant-design/icons'
import type { MenuProps } from 'antd'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { exportReportPdf, exportDayZip, DayExportEmptyError, DayExportQuotaError, isAbortError, type ReportForPrint } from '../lib/exportPdf'
import { notifyError } from '../lib/notify'
import ActionTrigger from './ActionTrigger'

// Server-side PDF rendering (wkhtmltopdf) streams back a single finished blob with no
// real progress %, so exports show an honest indeterminate spinner. It lives in a small
// modal with a Cancel button rather than just a button spinner, so a mis-click costs
// nothing: Cancel aborts the in-flight request (AbortController) and closes the dialog.

// useCancelableExport runs one async task at a time, exposing a busy flag (drives the
// modal + button spinner) and a cancel() that aborts the task's fetch. The task owns its
// own success/error toasts; this hook only manages the busy/abort lifecycle.
function useCancelableExport() {
  const [busy, setBusy] = useState(false)
  const ctrlRef = useRef<AbortController | null>(null)

  const run = async (task: (signal: AbortSignal) => Promise<void>) => {
    if (busy) return // guard against a second launch while one is in flight
    const ctrl = new AbortController()
    ctrlRef.current = ctrl
    setBusy(true)
    try {
      await task(ctrl.signal)
    } finally {
      setBusy(false)
      ctrlRef.current = null
    }
  }

  const cancel = () => ctrlRef.current?.abort()
  return { busy, run, cancel }
}

// ExportProgressModal is the shared cancelable "working…" dialog. Cancel (button or ESC)
// calls onCancel; mask-click is disabled so the dialog isn't dismissed by accident.
function ExportProgressModal({ open, text, onCancel }: { open: boolean; text: string; onCancel: () => void }) {
  const { t } = useTranslation()
  return (
    <Modal
      open={open}
      centered
      width={320}
      closable={false}
      maskClosable={false}
      onCancel={onCancel}
      title={null}
      footer={[
        <Button key="cancel" onClick={onCancel}>
          {t('common.cancel')}
        </Button>,
      ]}
    >
      <Space align="center" size={12} style={{ padding: '8px 0' }}>
        <Spin />
        <Typography.Text>{text}</Typography.Text>
      </Space>
    </Modal>
  )
}

// The two export actions as cancelable tasks, owning their own success/error toasts.
type Message = ReturnType<typeof App.useApp>['message']

function pdfTask(t: TFunction, message: Message, id: number, report: ReportForPrint) {
  return async (signal: AbortSignal) => {
    try {
      const result = await exportReportPdf(id, report, signal)
      message[result === 'printed' ? 'info' : 'success'](
        t(result === 'printed' ? 'export.pdfPrinted' : 'export.pdfReady'),
      )
    } catch (e) {
      if (isAbortError(e)) message.info(t('export.cancelled'))
      else notifyError(t('export.pdfFailed'))
    }
  }
}

function dayTask(t: TFunction, message: Message, symbol: string, date: string, name?: string) {
  return async (signal: AbortSignal) => {
    try {
      await exportDayZip(symbol, date, name, signal)
      message.success(t('export.dayReady'))
    } catch (e) {
      if (isAbortError(e)) message.info(t('export.cancelled'))
      else if (e instanceof DayExportEmptyError) notifyError(t('export.dayEmpty'))
      else if (e instanceof DayExportQuotaError) notifyError(t('err.read_quota'))
      else notifyError(t('export.dayFailed'))
    }
  }
}

// ExportMenu is the one "Export ▾" control for a report: Markdown, PDF and, when the page knows the stock
// and date, every report of that day as one ZIP. PDF and the day archive run as cancelable tasks behind
// the same progress dialog.
export function ExportMenu({
  id,
  report,
  symbol,
  date,
  name,
}: {
  id: number
  report: ReportForPrint
  symbol?: string
  date?: string
  name?: string
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { busy, run, cancel } = useCancelableExport()
  const [text, setText] = useState('')

  const items: MenuProps['items'] = [
    { key: 'md', icon: <DownloadOutlined />, label: <a href={`/report/${id}/md`}>{t('stock.exportMd')}</a> },
    { key: 'pdf', icon: <FilePdfOutlined />, label: t('stock.exportPdf') },
    ...(symbol && date ? [{ key: 'day', icon: <FileZipOutlined />, label: t('stock.exportDay') }] : []),
  ]

  const onClick: MenuProps['onClick'] = ({ key }) => {
    if (key === 'pdf') {
      setText(t('export.pdfGenerating'))
      run(pdfTask(t, message, id, report))
    } else if (key === 'day' && symbol && date) {
      setText(t('export.dayExporting'))
      run(dayTask(t, message, symbol, date, name))
    }
    // 'md' is handled by the anchor in its label.
  }

  return (
    <>
      <Dropdown menu={{ items, onClick }} trigger={['click']} disabled={busy}>
        <ActionTrigger icon={<DownloadOutlined />} label={t('stock.export')} suffix={<DownOutlined />} />
      </Dropdown>
      <ExportProgressModal open={busy} text={text} onCancel={cancel} />
    </>
  )
}
