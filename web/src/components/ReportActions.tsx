import { Dropdown, Space, type MenuProps } from 'antd'
import { DiffOutlined, EditOutlined, EllipsisOutlined } from '@ant-design/icons'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import ActionTrigger, { ActionBarContext } from './ActionTrigger'
import ShareButton from './ShareButton'
import ReaderControls from './ReaderControls'
import { ExportMenu } from './ExportButtons'
import { useAuth } from '../auth'
import { useNarrow } from '../lib/useNarrow'
import type { ReportForPrint } from '../lib/exportPdf'

/**
 * The actions on the report being read, in its card header, on every page that shows one. They are
 * ranked by how often a reader reaches for them: Share and Export are named, reading settings is an
 * icon (set once, rarely revisited), and Compare and Edit sit behind More. Every trigger is borderless
 * so the row does not compete with the report's title; on a phone even Share and Export become icons,
 * which keeps the row on one line.
 *
 * Edit always navigates to /report/new?from=<id>, whatever the report is, because only the server can
 * say what editing this one means (ADR 0026): a hand-written report is edited in place, a generated one
 * seeds a new hand-written form, and one that already has a hand-written form opens that.
 */
export default function ReportActions({
  reportId,
  report,
  symbol,
  date,
  name,
  onCompare,
}: {
  reportId: number
  report: ReportForPrint
  /** With a date, adds "all of this day's reports" to Export. */
  symbol?: string
  date?: string
  name?: string
  /** Offered in More when given. */
  onCompare?: () => void
}) {
  const { t } = useTranslation()
  const { can } = useAuth()
  const navigate = useNavigate()
  const narrow = useNarrow()

  const items: NonNullable<MenuProps['items']> = []
  if (onCompare) items.push({ key: 'compare', icon: <DiffOutlined />, label: t('compare.button'), onClick: onCompare })
  if (can('report_edit')) {
    items.push({ key: 'edit', icon: <EditOutlined />, label: t('reportEditor.edit'), onClick: () => navigate(`/report/new?from=${reportId}`) })
  }

  return (
    <ActionBarContext.Provider value={{ bar: true, iconOnly: narrow }}>
      <Space size={2}>
        <ShareButton reportId={reportId} />
        <ExportMenu id={reportId} report={report} symbol={symbol} date={date} name={name} />
        <ReaderControls />
        {items.length > 0 && (
          <Dropdown menu={{ items }} trigger={['click']} placement="bottomRight">
            <ActionTrigger iconOnly icon={<EllipsisOutlined />} label={t('common.more')} />
          </Dropdown>
        )}
      </Space>
    </ActionBarContext.Provider>
  )
}
