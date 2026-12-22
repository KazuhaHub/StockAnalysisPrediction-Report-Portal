import { Drawer, type DrawerProps } from 'antd'
import { ArrowLeftOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { useNarrow } from '../lib/useNarrow'

/**
 * The right-hand drawer. `size` is its width on a wide window; on a narrow one every side drawer fills
 * the screen and closes with a back arrow, so going from one to another never changes the width.
 */
export default function SideDrawer({ size, ...props }: Omit<DrawerProps, 'placement' | 'closeIcon'>) {
  const { t } = useTranslation()
  const narrow = useNarrow()
  return (
    <Drawer
      {...props}
      size={narrow ? '100%' : size}
      closeIcon={narrow ? <ArrowLeftOutlined aria-label={t('common.back')} /> : undefined}
    />
  )
}
