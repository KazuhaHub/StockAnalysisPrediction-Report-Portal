import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, App, Button, Card, Form, Input, InputNumber, Modal, Select, Space, Tabs, Typography } from 'antd'
import { CopyOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { useAuth } from '../auth'
import { MCP_DAYS_CEILING, MCP_DEFAULT_DAYS, MCP_TOKEN_NAME_MAX, mcpRank, type McpToken, type McpTokenCreate, type McpTokenCreated, type McpTokenLevel, type McpTokenList } from '../api/mcp'
import { claudeCodeSnippet, copyText, cursorSnippet, mcpEndpoint, mcpErrText } from '../lib/mcp'
import type { LoadOpts } from '../lib/loadFailure'
import { useLoadFailure } from '../lib/useOnReconnect'
import { notifyError } from '../lib/notify'
import useFormDraft from '../pages/manage/useFormDraft'
import LoadGate from './LoadGate'
import McpTokenTable from './McpTokenTable'
import ProofModal from './StepUpModal'

// The signed-in account's MCP tokens (ADR 0050, "Account credentials"): list, create with a step-up, show the
// value once with the lines to paste into a client, revoke. What the account may create is what its unit
// grants now, read from the same answer as the list, so the form never offers what the server would refuse.
//
// A token's value lives in this component's state while the "new token" dialog is open and nowhere else:
// closing the dialog drops it, and the list only ever carries a prefix.

interface FormValues {
  name: string
  level: McpTokenLevel
  days: number
}

export default function McpTokensPanel() {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { totpEnabled } = useAuth()
  const { failure, retryKey } = useLoadFailure()
  const [data, setData] = useState<McpTokenList | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async (opts?: LoadOpts) => {
    try {
      const r = await api.get<McpTokenList>('/api/me/mcp/tokens')
      setData({ ...r, tokens: r.tokens ?? [] })
      setError('')
      setLoading(false)
    } catch (e) {
      // A lost connection is not an answer: the panel keeps waiting and loads again when it returns.
      const text = failure(e, opts)
      if (text !== null) { setError(text); setLoading(false) }
    }
  }, [failure])
  useEffect(() => { void load() }, [load, retryKey])

  const portalOff = data ? !data.enabled : false
  const access = data?.policy.access ?? 'off'
  const unitOff = data ? mcpRank(access) === 0 : false
  const canCreate = !!data && data.enabled && mcpRank(access) > 0
  const maxDays = Math.max(1, Math.min(data?.policy.max_days ?? 1, MCP_DAYS_CEILING))

  const revoke = async (token: McpToken) => {
    setBusy(true)
    try {
      await api.del(`/api/me/mcp/tokens/${token.id}`)
      message.success(t('mcp.revoked'))
      await load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setBusy(false) }
  }

  // ---------- create ----------
  const [form] = Form.useForm<FormValues>()
  const [open, setOpen] = useState(false)
  const [proofOpen, setProofOpen] = useState(false)
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<McpTokenCreated | null>(null)
  const draft = useFormDraft(form, open, creating, () => setOpen(false))

  const levels = useMemo(() => (['read', 'account'] as McpTokenLevel[]).filter((level) => mcpRank(level) <= mcpRank(access)), [access])
  const openCreate = () => {
    form.resetFields()
    form.setFieldsValue({ name: '', level: levels[0] ?? 'read', days: Math.min(MCP_DEFAULT_DAYS, maxDays) })
    setOpen(true)
  }

  // The form is checked first, then the proof is asked for, then the one request is sent with both. The
  // proof is typed into the dialog and dies with it; nothing is kept for next time.
  const submitForm = async () => {
    // A field the form refuses already says why, beside the field.
    try { await form.validateFields() } catch { return }
    setProofOpen(true)
  }
  const create = async (proof: string) => {
    setProofOpen(false)
    setCreating(true)
    try {
      const v = form.getFieldsValue(true) as FormValues
      const body: McpTokenCreate = { name: v.name.trim(), level: v.level, days: v.days }
      const result = await api.stepUp<McpTokenCreated>('POST', '/api/me/mcp/tokens', proof, body)
      setOpen(false)
      setCreated(result)
      await load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setCreating(false) }
  }

  return (
    <Card
      title={t('mcp.me.title')}
      extra={<Button aria-label={t('mcp.refresh')} icon={<ReloadOutlined />} disabled={busy} onClick={() => void load()} />}
    >
      <LoadGate loading={loading} error={error} onRetry={() => void load()} minHeight={160} title={t('mcp.loadFailed')}>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t('mcp.me.hint')}</Typography.Paragraph>
          {portalOff && <Alert type="warning" showIcon title={t('mcp.me.offPortal')} />}
          {!portalOff && unitOff && <Alert type="warning" showIcon title={t('mcp.me.offOU')} />}
          {canCreate && (
            <Typography.Text type="secondary">
              {t('mcp.me.limits', { level: t(`mcp.level.${access}`), days: maxDays })}
            </Typography.Text>
          )}
          <div>
            <Button type="primary" icon={<PlusOutlined />} disabled={!canCreate} onClick={openCreate}>{t('mcp.me.create')}</Button>
          </div>
          <McpTokenTable tokens={data?.tokens ?? []} busy={busy} onRevoke={revoke} />
        </Space>
      </LoadGate>

      <Modal
        open={open}
        title={t('mcp.me.createTitle')}
        okText={t('mcp.me.createAction')}
        confirmLoading={creating}
        closable={!creating}
        mask={{ closable: false }}
        onOk={() => void submitForm()}
        onCancel={draft.close}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" disabled={creating} component="div">
          <Form.Item name="name" label={t('mcp.me.name')} rules={[{ required: true, whitespace: true, message: t('mcp.me.nameRequired') }]}>
            <Input maxLength={MCP_TOKEN_NAME_MAX} placeholder={t('mcp.me.namePlaceholder')} autoComplete="off" />
          </Form.Item>
          <Form.Item
            name="level"
            label={t('mcp.me.level')}
            extra={levels.map((level) => t(`mcp.levelHint.${level}`)).join(' ')}
          >
            <Select options={levels.map((level) => ({ value: level, label: t(`mcp.level.${level}`) }))} />
          </Form.Item>
          <Form.Item name="days" label={t('mcp.me.days')} extra={t('mcp.me.daysHint', { max: maxDays })} rules={[{ required: true, type: 'number', min: 1, max: maxDays }]}>
            <InputNumber min={1} max={maxDays} precision={0} suffix={t('mcp.me.daysUnit')} style={{ width: 160 }} />
          </Form.Item>
        </Form>
      </Modal>

      <ProofModal
        open={proofOpen}
        totpEnabled={totpEnabled}
        onCancel={() => setProofOpen(false)}
        onSubmit={create}
      />

      <CreatedModal created={created} onClose={() => setCreated(null)} />
    </Card>
  )
}

/** The new token's value, once, with what to paste into a client. Closing it forgets the value. */
function CreatedModal({ created, onClose }: { created: McpTokenCreated | null; onClose: () => void }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const url = mcpEndpoint()
  const token = created?.token ?? ''
  const copy = async (text: string) => {
    if (await copyText(text)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }
  const snippets = [
    { key: 'claude', label: t('mcp.me.claudeCode'), text: claudeCodeSnippet(url, token) },
    { key: 'cursor', label: t('mcp.me.cursor'), text: cursorSnippet(url, token) },
  ]
  return (
    <Modal
      open={created !== null}
      title={t('mcp.me.created')}
      width={680}
      closable={false}
      mask={{ closable: false }}
      keyboard={false}
      onCancel={onClose}
      footer={<Button type="primary" onClick={onClose}>{t('mcp.me.saved')}</Button>}
      destroyOnHidden
    >
      {created && (
        <Space orientation="vertical" size={12} style={{ width: '100%' }}>
          <Alert type="warning" showIcon title={t('mcp.me.createdWarn')} />
          <Space.Compact style={{ width: '100%' }}>
            <Input readOnly aria-label={t('mcp.me.tokenValue')} value={token} onFocus={(e) => e.currentTarget.select()} className="rp-mono" />
            <Button icon={<CopyOutlined />} onClick={() => void copy(token)}>{t('common.copy')}</Button>
          </Space.Compact>
          <Typography.Text strong>{t('mcp.me.setup')}</Typography.Text>
          <Typography.Text type="secondary">{t('mcp.me.setupHint', { url })}</Typography.Text>
          <Tabs
            size="small"
            items={snippets.map((s) => ({
              key: s.key,
              label: s.label,
              children: (
                <Space orientation="vertical" size={8} style={{ width: '100%' }}>
                  <pre className="rp-code rp-code--nowrap">{s.text}</pre>
                  <Button size="small" icon={<CopyOutlined />} onClick={() => void copy(s.text)}>{t('mcp.me.copySnippet')}</Button>
                </Space>
              ),
            }))}
          />
        </Space>
      )}
    </Modal>
  )
}
