import type { MouseEvent } from 'react'
import { Button } from 'antd'
import { RightOutlined } from '@ant-design/icons'

/**
 * The leading disclosure control of an expandable table row (the audit log's, shared): a small quiet
 * chevron that turns down when its row is open. The row may also expand on click; this is the
 * keyboard's way in, so its click is stopped from counting twice.
 */
export default function RowExpandChevron({
  open,
  label,
  title,
  onToggle,
}: {
  open: boolean
  label: string
  title?: string
  onToggle: (event: MouseEvent<HTMLElement>) => void
}) {
  return (
    <Button
      size="small"
      type="text"
      className={`rp-row-chevron${open ? ' is-open' : ''}`}
      icon={<RightOutlined />}
      title={title}
      aria-label={label}
      aria-expanded={open}
      onClick={(e) => {
        e.stopPropagation()
        onToggle(e)
      }}
    />
  )
}
