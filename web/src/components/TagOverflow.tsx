import { Children, useState, type ReactNode } from 'react'
import { Space, Tag } from 'antd'
import { useTranslation } from 'react-i18next'

/**
 * A wrapping row of tags that shows the first `max` and folds the rest behind a "+N" tag, so a list
 * that grows over time (report versions, apps) never fills the card. The same control folds them
 * again once unfolded.
 */
export default function TagOverflow({ children, max = 6 }: { children: ReactNode; max?: number }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const all = Children.toArray(children)
  const hidden = all.length - max
  // A "+1" would take the room of the one tag it hides, so a single extra tag is simply shown.
  if (hidden <= 1) return <Space size={[4, 4]} wrap>{all}</Space>
  const toggle = (
    <Tag
      key="rp-tag-overflow"
      className="rp-tag-overflow"
      role="button"
      tabIndex={0}
      aria-expanded={open}
      aria-label={open ? t('common.showLess') : t('common.showAllCount', { count: all.length })}
      onClick={() => setOpen((v) => !v)}
      onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setOpen((v) => !v) } }}
    >
      {open ? t('common.showLess') : `+${hidden}`}
    </Tag>
  )
  return <Space size={[4, 4]} wrap>{open ? all : all.slice(0, max)}{toggle}</Space>
}
