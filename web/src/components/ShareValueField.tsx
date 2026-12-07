import { Button, Input, Typography } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'

/**
 * A value the sharer copies out of a dialog (a link's address or its passcode): a label row with Copy on
 * its right, then the read-only value, which selects itself on focus so a copy by hand stays possible
 * where the clipboard is not. Shared by the "link created" panel and the passcode viewer so the two
 * cannot drift apart.
 */
export default function ShareValueField({ label, value, copyLabel, onCopy, multiline }: {
  label: string
  value: string
  /** Accessible name of the Copy button. */
  copyLabel: string
  onCopy: () => void
  /** A long value (the link's address) wraps in an auto-sizing text area. */
  multiline?: boolean
}) {
  const { t } = useTranslation()
  return (
    <div className="rp-share-created__field">
      <div className="rp-share-created__head">
        <Typography.Text type="secondary">{label}</Typography.Text>
        <Button size="small" type="link" icon={<CopyOutlined />} aria-label={copyLabel} onClick={onCopy}>{t('common.copy')}</Button>
      </div>
      {multiline ? (
        <Input.TextArea readOnly aria-label={label} value={value} autoSize={{ minRows: 1, maxRows: 4 }}
          className="rp-share-created__value" onFocus={(e) => e.currentTarget.select()} />
      ) : (
        <Input readOnly aria-label={label} value={value} className="rp-share-created__value" onFocus={(e) => e.currentTarget.select()} />
      )}
    </div>
  )
}
