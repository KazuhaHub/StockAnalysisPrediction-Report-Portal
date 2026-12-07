import { App, Button, Collapse, Typography } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { copyText } from '../lib/mcp'

/**
 * A block to paste into another program. A single line is shown as it is, with its Copy button. Several
 * lines (a JSON configuration, a multi-line command) start collapsed to one row carrying the label and a
 * Copy button that works without opening it; clicking the row opens the code. The disclosure is an antd
 * Collapse, so it animates and honours reduced motion with the rest of the app.
 */
export default function CodeSnippet({ label, text }: { label: string; text: string }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const copy = async () => {
    if (await copyText(text)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }
  const button = (
    <Button
      size="small"
      icon={<CopyOutlined />}
      onClick={(e) => { e.stopPropagation(); void copy() }}
    >{t('mcp.me.copySnippet')}</Button>
  )
  if (!text.includes('\n')) {
    return (
      <div className="rp-connect-snippet">
        <Typography.Text type="secondary">{label}</Typography.Text>
        <pre className="rp-code rp-code--nowrap">{text}</pre>
        {button}
      </div>
    )
  }
  return (
    <Collapse
      className="rp-code-collapse"
      items={[{
        key: 'code',
        label: <Typography.Text type="secondary">{label}</Typography.Text>,
        extra: button,
        children: <pre className="rp-code rp-code--nowrap" style={{ margin: 0 }}>{text}</pre>,
      }]}
    />
  )
}
