import { useEffect, useState } from 'react'
import { Alert, App, Button, Card, Input, Space, Switch } from 'antd'
import { CopyOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { McpSettings } from '../../api/mcp'
import LoadGate from '../../components/LoadGate'
import { confirmAction } from '../../components/Confirm'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { copyText, mcpEndpoint, mcpErrText } from '../../lib/mcp'
import { notifyError } from '../../lib/notify'
import { useLoadFailure } from '../../lib/useOnReconnect'
import SettingsField from './SettingsField'
import SettingsSaveBar from './SettingsSaveBar'

// The portal-wide switches and the address clients connect to (ADR 0050, "Administration"; ADR 0054, "Separate
// switches"). MCP and the REST API are separate products, each with a switch that is off by default. Turning one
// off stops every account token on that surface at once, so that save asks first; turning one on does not.
export default function McpSettingsCard() {
  const { t } = useTranslation()
  const { message, modal } = App.useApp()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const [saved, setSaved] = useState<McpSettings | null>(null)
  const [enabled, setEnabled] = useState(false)
  const [apiEnabled, setApiEnabled] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)

  const load = (opts?: LoadOpts) => {
    setError('')
    return api.get<McpSettings>('/api/admin/mcp/settings')
      .then((r) => { setSaved(r); setEnabled(r.enabled); setApiEnabled(r.api_enabled === true) })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const put = async () => {
    setSaving(true)
    try {
      // Only a switch that changed is sent, so saving one never rewrites the other.
      const body: { enabled?: boolean; api_enabled?: boolean } = {}
      if (enabled !== saved?.enabled) body.enabled = enabled
      if (apiEnabled !== (saved?.api_enabled === true)) body.api_enabled = apiEnabled
      const r = await api.put<McpSettings>('/api/admin/mcp/settings', body)
      setSaved(r)
      setEnabled(r.enabled)
      setApiEnabled(r.api_enabled === true)
      message.success(t('common.saved'))
    } catch (e) {
      notifyError(mcpErrText(e, t))
    } finally {
      setSaving(false)
    }
  }
  const save = () => {
    // What this save turns off, each with its own consequence.
    const mcpOff = saved?.enabled === true && !enabled
    const apiOff = saved?.api_enabled === true && !apiEnabled
    if (mcpOff || apiOff) {
      const both = mcpOff && apiOff
      const key = both ? 'bothOff' : mcpOff ? 'off' : 'apiOff'
      confirmAction(modal, {
        title: t(`mcp.page.${key}Confirm`),
        description: t(`mcp.page.${key}Consequence`),
        okText: t(`mcp.page.${key}Action`),
        onOk: put,
      }, t)
      return
    }
    void put()
  }

  // The trusted public URL when one is set; otherwise the address this page was served from, and the card says so.
  const fromPublicUrl = !!saved?.public_url
  const url = mcpEndpoint(saved?.public_url, saved?.path ?? '/mcp')
  const copy = async () => {
    if (await copyText(url)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }

  return (
    <Card size="small" title={t('mcp.page.title')}>
      <LoadGate loading={loading} error={error} onRetry={load} minHeight={120}>
        <Space orientation="vertical" size={16} style={{ width: '100%' }}>
          {saved?.issuer_insecure && (
            <Alert type="warning" showIcon title={t('mcp.page.insecureIssuer', { issuer: saved.issuer ?? '' })} />
          )}
          <SettingsField label={t('mcp.page.enabled')} hint={t('mcp.page.enabledHint')}>
            <Switch checked={enabled} onChange={setEnabled} />
          </SettingsField>
          <SettingsField label={t('mcp.page.apiEnabled')} hint={t('mcp.page.apiEnabledHint')}>
            <Switch checked={apiEnabled} onChange={setApiEnabled} />
          </SettingsField>
          <SettingsField label={t('mcp.page.endpoint')} hint={`${t('mcp.page.endpointHint')} ${t(fromPublicUrl ? 'mcp.page.endpointFromPublicUrl' : 'mcp.page.endpointFromOrigin')} ${t('mcp.page.urlHint')}`}>
            <Input
              readOnly
              value={url}
              onFocus={(e) => e.currentTarget.select()}
              className="rp-mono"
              suffix={<Button type="text" size="small" icon={<CopyOutlined />} aria-label={t('common.copy')} onClick={() => void copy()} />}
            />
          </SettingsField>
        </Space>
        <SettingsSaveBar dirty={!!saved && (enabled !== saved.enabled || apiEnabled !== (saved.api_enabled === true))} saving={saving} onSave={save} onDiscard={() => { setEnabled(saved?.enabled ?? false); setApiEnabled(saved?.api_enabled === true) }} />
      </LoadGate>
    </Card>
  )
}
