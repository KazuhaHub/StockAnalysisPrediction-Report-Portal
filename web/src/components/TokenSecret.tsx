import { App, Button, Input, Space, Typography } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'

// A token is a fixed-width secret: proportional type makes it unreadable and unverifiable.
export const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

/**
 * Copies text for a button. navigator.clipboard needs a secure context; where it is unavailable the secret field is
 * still focus-to-select, so a token stays recoverable by hand rather than silently lost.
 */
export function useCopyText(failureKey = 'settings.tokenCreatedHint') {
  const { message } = App.useApp()
  const { t } = useTranslation()
  return async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      message.success(t('common.done'))
    } catch {
      message.warning(t(failureKey))
    }
  }
}

/**
 * A secret shown exactly once, so this is the only chance to get it out intact. It is a read-only field rather than
 * running text: a field never breaks the token across lines, selects itself on focus, and scrolls instead of wrapping
 * when the box is narrow.
 */
export default function TokenSecret({ token }: { token: string }) {
  const { t } = useTranslation()
  const copy = useCopyText()
  return (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      <Space.Compact style={{ width: '100%' }}>
        <Input readOnly aria-label={t('settings.tokenValue')} value={token} onFocus={(e) => e.currentTarget.select()} style={{ fontFamily: MONO }} />
        <Button icon={<CopyOutlined />} onClick={() => copy(token)}>{t('common.copy')}</Button>
      </Space.Compact>
      <Typography.Text type="warning" style={{ fontSize: 12 }}>{t('settings.tokenCreatedHint')}</Typography.Text>
    </Space>
  )
}
