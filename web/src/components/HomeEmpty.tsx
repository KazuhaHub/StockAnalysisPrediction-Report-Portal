import { Button, Empty, Typography } from 'antd'
import { useTranslation } from 'react-i18next'

// The home feed when a view leaves no stocks (ADR 0055): what removed them, and one way back.

export default function HomeEmpty({ filters, onClear }: { filters: number; onClear: () => void }) {
  const { t } = useTranslation()
  return (
    <div className="rp-home-empty">
      <Empty
        image={Empty.PRESENTED_IMAGE_SIMPLE}
        description={
          <>
            <Typography.Text strong>{t('homeView.empty.title')}</Typography.Text>
            <br />
            <Typography.Text type="secondary">
              {filters ? t('homeView.empty.filtered', { count: filters }) : t('homeView.empty.view')}
            </Typography.Text>
          </>
        }
      >
        {filters > 0 && (
          <Button type="primary" onClick={onClear}>
            {t('homeView.empty.clear')}
          </Button>
        )}
      </Empty>
    </div>
  )
}
