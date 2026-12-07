import { useId } from 'react'
import { App, Button, Input, Space, Typography } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { copyText } from '../lib/mcp'

/**
 * A short value to copy: a label, the value in a read-only field, and its own Copy button. The connect page
 * uses it for the portal's address at the top and again inside each assistant's guide, so both read and
 * behave the same. For a block of several lines use CodeSnippet instead.
 */
export default function CopyField({ label, value, size = 'large' }: { label: string; value: string; size?: 'small' | 'middle' | 'large' }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const id = useId()
  const copy = async () => {
    if (await copyText(value)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }
  return (
    <div className="rp-copy-field">
      <Typography.Text strong id={id}>{label}</Typography.Text>
      <Space.Compact style={{ width: '100%' }}>
        <Input size={size} readOnly aria-labelledby={id} value={value} className="rp-mono" onFocus={(e) => e.currentTarget.select()} />
        <Button size={size} type="primary" icon={<CopyOutlined />} onClick={() => void copy()}>{t('common.copy')}</Button>
      </Space.Compact>
    </div>
  )
}
