import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { flushSync } from 'react-dom'
import { Alert, App, Button, Card, Checkbox, DatePicker, Descriptions, Flex, Form, Input, Result, Segmented, Space, Steps, Tag, Typography } from 'antd'
import { ArrowLeftOutlined, CopyOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { TokenRow } from '../../api/types'
import Expand from '../../components/Expand'
import LoadGate from '../../components/LoadGate'
import TokenSecret, { useCopyText } from '../../components/TokenSecret'
import { mcpErrText } from '../../lib/mcp'
import { notifyError } from '../../lib/notify'
import { gridFromScopes, gridEntries, scopeTagText } from '../../lib/scopes'
import { useNarrow } from '../../lib/useNarrow'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { useScopes } from '../../lib/useScopes'
import { usePendingSettings } from './AdminDraftBoundary'
import TokenPermissionRows from './TokenPermissionRows'
import useSettingsDraft from './useSettingsDraft'
import {
  addRow, blankDraft, createBody, curlCommand, draftFromToken, editBody, removeRow, setRowLevel, setRowResource,
  summaryLines, templateDraft, testRequest, tokenGrid, type TemplateKey, type TokenDraft,
} from './tokenDraft'

const LIST = '/manage/tokens'
const PUBLISHER = /^[a-z][a-z0-9-]{0,47}$/
type Step = 'template' | 'configure' | 'summary' | 'created'

// The create and edit pages of a machine API token, laid out after Cloudflare's "Create API Token": pick a template,
// configure it, review it in words, then see the secret once. An edit skips the template and starts from the token.
// The one draft lives here, so going back from the review keeps everything typed, and leaving the page with edits goes
// through the console's draft guard. The request bodies are built in tokenDraft.ts (ADR 0054).
export default function TokenEditorPage() {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const navigate = useNavigate()
  const narrow = useNarrow()
  const { id: param } = useParams()
  const editing = param !== undefined
  const { failure, retryKey } = useLoadFailure({ guardDrafts: true })
  const { info, error: scopesError, reload: reloadScopes } = useScopes()
  const draft = useSettingsDraft<TokenDraft>(blankDraft())
  const [step, setStep] = useState<Step>(editing ? 'configure' : 'template')
  const [original, setOriginal] = useState<TokenRow | null>(null)
  const [missing, setMissing] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [loaded, setLoaded] = useState(!editing)
  const [tried, setTried] = useState(false)
  const [saving, setSaving] = useState(false)
  const [dateMode, setDateMode] = useState(false)
  const [created, setCreated] = useState<{ token: string; draft: TokenDraft } | null>(null)

  usePendingSettings(draft.dirty, saving)

  const load = useCallback(async () => {
    try {
      const r = await api.get<{ tokens: TokenRow[] }>('/api/admin/tokens')
      const row = (r.tokens || []).find((x) => String(x.id) === param)
      setOriginal(row ?? null)
      setMissing(!row)
      if (row && draft.saved === null) { draft.accept(draftFromToken(row)); setDateMode(!!row.expires) }
      setLoadErr('')
      setLoaded(true)
    } catch (e) {
      // A lost connection is not an answer: the page keeps waiting and loads again when it returns.
      const text = failure(e)
      if (text !== null) { setLoadErr(text); setLoaded(true) }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [param, failure])
  useEffect(() => { if (editing) void load() }, [editing, load, retryKey])

  const d = draft.value
  const publisherBad = d.kind === 'notify' && !editing && !PUBLISHER.test(d.publisher)
  const noGrant = d.kind === 'grant' && tokenGrid(d).length === 0
  const dateMissing = dateMode && !d.expires
  const invalid = publisherBad || noGrant || dateMissing

  const chooseTemplate = (key: TemplateKey) => {
    if (!info) return
    draft.accept(templateDraft(info, key))
    setDateMode(false)
    setTried(false)
    setStep('configure')
  }
  const toSummary = () => {
    setTried(true)
    if (invalid) return
    setStep('summary')
  }

  const save = async () => {
    setSaving(true)
    try {
      if (editing && original) {
        await api.patch(`/api/admin/tokens/${original.id}`, editBody(d, original))
        // Cleared and left in one commit, so the draft guard does not ask about a token that was just saved: it
        // also counts a save in flight, so that flag goes down in the same commit.
        flushSync(() => { draft.acknowledge(d); setSaving(false) })
        message.success(t('common.saved'))
        navigate(LIST)
      } else {
        const result = await api.post<{ token: string }>('/api/admin/tokens', createBody(d))
        flushSync(() => { draft.acknowledge(d); setSaving(false) })
        setCreated({ token: result.token, draft: d })
        setStep('created')
      }
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setSaving(false) }
  }

  const back = (
    <Link to={LIST}><ArrowLeftOutlined aria-hidden="true" /> {t('tokens.backToList')}</Link>
  )

  if (editing && loaded && !loadErr && missing) {
    return (
      <>
        {back}
        <Result status="404" title={t('tokens.notFound')} extra={<Button type="primary" onClick={() => navigate(LIST)}>{t('tokens.backToList')}</Button>} />
      </>
    )
  }

  const gateError = loadErr || (scopesError ? t('scopes.loadFailed') : '')
  const ready = loaded && !!info
  const stepItems = editing
    ? [{ title: t('tokens.step.configure') }, { title: t('tokens.step.review') }]
    : [{ title: t('tokens.step.template') }, { title: t('tokens.step.configure') }, { title: t('tokens.step.review') }, { title: t('tokens.step.done') }]
  const current = editing ? (step === 'summary' ? 1 : 0) : ['template', 'configure', 'summary', 'created'].indexOf(step)

  return (
    <LoadGate loading={!ready} error={gateError} onRetry={() => { if (scopesError) reloadScopes(); if (loadErr) void load() }}>
      {info && (
        <div className="rp-token-flow">
          <div style={{ marginBottom: 12 }}>{back}</div>
          <Typography.Title level={3} style={{ marginTop: 0 }}>
            {editing ? t('tokens.editPage.title', { name: original?.name || t('settings.tokens') }) : t('tokens.new.title')}
          </Typography.Title>
          {/* A phone keeps the steps in one row, each title under its number, rather than stacking them (antd's default below 532px). */}
          <Steps className="rp-token-steps" size="small" responsive={false} titlePlacement={narrow ? 'vertical' : 'horizontal'} current={current} items={stepItems} />
          <div key={step} className="rp-fade-in rp-token-step">
            {step === 'template' && <TemplateStep info={info} onUse={chooseTemplate} />}
            {step === 'configure' && (
              <Form layout="vertical" component="div" className="rp-token-form">
                <Card>
                  <Form.Item label={t('tokens.section.name')} htmlFor="token-name" extra={t('tokens.name.help')}>
                    <Input id="token-name" autoComplete="off" placeholder={t('tokens.name.placeholder')} value={d.name} onChange={(e) => draft.patch({ name: e.target.value })} />
                  </Form.Item>
                </Card>
                {d.kind === 'grant' && (
                  <Card title={t('tokens.section.permissions')}>
                    {editing && original?.legacy_write_only && (
                      <Alert
                        type="warning"
                        showIcon
                        title={t('tokens.legacyRegrant')}
                        description={<Checkbox checked={d.regrant} onChange={(e) => draft.patch({ regrant: e.target.checked })}>{t('tokens.legacyRegrantAction')}</Checkbox>}
                      />
                    )}
                    <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>{t('scopes.machineHint')}</Typography.Paragraph>
                    <TokenPermissionRows
                      info={info}
                      rows={d.rows}
                      onResource={(rid, resource) => draft.patch({ rows: setRowResource(info, d, rid, resource).rows })}
                      onLevel={(rid, level) => draft.patch({ rows: setRowLevel(d, rid, level).rows })}
                      onAdd={() => draft.patch({ rows: addRow(d).rows })}
                      onRemove={(rid) => draft.patch({ rows: removeRow(d, rid).rows })}
                    />
                    {tried && noGrant && <Typography.Text type="danger" role="alert" style={{ display: 'block', marginTop: 8 }}>{t('scopes.pickOne')}</Typography.Text>}
                  </Card>
                )}
                {d.kind === 'notify' && (
                  <Card title={t('tokens.section.notify')}>
                    {editing ? (
                      <Alert type="info" showIcon title={t('tokens.notifyGrantFixed')} description={<Typography.Text code>{d.publisher}</Typography.Text>} />
                    ) : (
                      <Form.Item
                        label={t('notify.publisher')}
                        htmlFor="token-publisher"
                        extra={t('notify.publisherHelp')}
                        validateStatus={tried && publisherBad ? 'error' : undefined}
                        help={tried && publisherBad ? t('tokens.publisher.invalid') : undefined}
                        style={{ marginBottom: 0 }}
                      >
                        <Input id="token-publisher" autoComplete="off" value={d.publisher} onChange={(e) => draft.patch({ publisher: e.target.value })} />
                      </Form.Item>
                    )}
                  </Card>
                )}
                <Card title={t('tokens.section.expiry')}>
                  <Space orientation="vertical" size={12} style={{ width: '100%' }}>
                    <Segmented
                      aria-label={t('tokens.section.expiry')}
                      value={dateMode ? 'date' : 'never'}
                      options={[{ value: 'never', label: t('settings.tokenNeverExpires') }, { value: 'date', label: t('tokens.expiry.date') }]}
                      onChange={(v) => { setDateMode(v === 'date'); if (v === 'never') draft.patch({ expires: '' }) }}
                    />
                    <Expand open={dateMode}>
                      <Form.Item
                        style={{ marginBottom: 0, paddingTop: 4 }}
                        validateStatus={tried && dateMissing ? 'error' : undefined}
                        help={tried && dateMissing ? t('tokens.expiry.pick') : undefined}
                      >
                        <DatePicker
                          aria-label={t('tokens.expiry.date')}
                          style={{ width: '100%', maxWidth: 280 }}
                          placeholder={t('tokens.expiry.date')}
                          value={d.expires ? dayjs(d.expires) : null}
                          disabledDate={(day) => day.endOf('day').isBefore(dayjs())}
                          onChange={(day) => draft.patch({ expires: day ? day.format('YYYY-MM-DD') : '' })}
                        />
                      </Form.Item>
                    </Expand>
                  </Space>
                </Card>
                <Flex gap={8} wrap className="rp-token-actions">
                  <Button type="primary" onClick={toSummary}>{t('tokens.continue')}</Button>
                  <Button onClick={() => navigate(LIST)}>{t('common.cancel')}</Button>
                  {!editing && <Button type="link" onClick={() => setStep('template')}>{t('tokens.changeTemplate')}</Button>}
                </Flex>
              </Form>
            )}
            {step === 'summary' && <SummaryStep draft={d} original={original} saving={saving} onBack={() => setStep('configure')} onSave={save} />}
            {step === 'created' && created && <CreatedStep token={created.token} draft={created.draft} />}
          </div>
        </div>
      )}
    </LoadGate>
  )
}

const TEMPLATES: Array<{ key: TemplateKey; title: string; desc: string }> = [
  { key: 'ingest', title: 'scopes.preset.ingest', desc: 'tokens.template.ingest.desc' },
  { key: 'read_only', title: 'scopes.preset.read_only', desc: 'tokens.template.read_only.desc' },
  { key: 'everything', title: 'scopes.preset.everything', desc: 'tokens.template.everything.desc' },
  { key: 'notify', title: 'tokens.template.notify.title', desc: 'tokens.template.notify.desc' },
  { key: 'custom', title: 'tokens.template.custom.title', desc: 'tokens.template.custom.desc' },
]

function TemplateStep({ info, onUse }: { info: NonNullable<ReturnType<typeof useScopes>['info']>; onUse: (key: TemplateKey) => void }) {
  const { t } = useTranslation()
  // The three data templates are the backend's presets: one it does not send is not offered.
  const items = TEMPLATES.filter((x) => !['ingest', 'read_only', 'everything'].includes(x.key) || info.machine_presets.some((p) => p.key === x.key))
  return (
    <Card title={t('tokens.templates.title')}>
      <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>{t('tokens.templates.hint')}</Typography.Paragraph>
      <ul className="rp-token-templates">
        {items.map((item) => {
          const grant = info.machine_presets.find((p) => p.key === item.key)?.scopes
          return (
            <li key={item.key} className="rp-token-template" data-testid={`token-template-${item.key}`}>
              <div className="rp-token-template__text">
                <Typography.Text strong>{t(item.title)}</Typography.Text>
                <Typography.Text type="secondary">{t(item.desc)}</Typography.Text>
                {grant && (
                  <Space size={[4, 4]} wrap>
                    {gridEntries(gridFromScopes(grant)).map(([name, level]) => <Tag key={name} style={{ marginInlineEnd: 0 }}>{scopeTagText(t, name, level)}</Tag>)}
                  </Space>
                )}
              </div>
              <Button type={item.key === 'custom' ? 'default' : 'primary'} ghost={item.key !== 'custom'} onClick={() => onUse(item.key)}>{t('tokens.template.use')}</Button>
            </li>
          )
        })}
      </ul>
    </Card>
  )
}

function SummaryStep({ draft, original, saving, onBack, onSave }: { draft: TokenDraft; original: TokenRow | null; saving: boolean; onBack: () => void; onSave: () => void }) {
  const { t } = useTranslation()
  const s = summaryLines(t, draft)
  // A legacy write-only token stays so unless its grant is saved: the review must not show a grant it will not get.
  const keepsLegacy = !!original?.legacy_write_only && !draft.regrant
  const items = [
    { key: 'name', label: t('tokens.section.name'), children: s.name || '—' },
    ...(draft.kind === 'notify'
      ? [{ key: 'service', label: t('notify.publisher'), children: <Typography.Text code>{s.service}</Typography.Text> }]
      : [{
        key: 'permissions',
        label: t('tokens.section.permissions'),
        children: keepsLegacy
          ? <Typography.Text type="secondary">{t('tokens.summary.legacyKept')}</Typography.Text>
          : <ul className="rp-token-summary-list">{s.permissions.map((line) => <li key={line}>{line}</li>)}</ul>,
      }]),
    { key: 'expires', label: t('tokens.section.expiry'), children: s.expires },
  ]
  return (
    <Card title={t('tokens.summary.title')}>
      <Descriptions column={1} bordered size="small" items={items} className="rp-token-summary" />
      <Flex gap={8} wrap className="rp-token-actions">
        <Button type="primary" loading={saving} onClick={onSave}>{t(original ? 'tokens.saveChanges' : 'tokens.createAction')}</Button>
        <Button disabled={saving} onClick={onBack}>{t('common.back')}</Button>
      </Flex>
    </Card>
  )
}

function CreatedStep({ token, draft }: { token: string; draft: TokenDraft }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const copy = useCopyText()
  const command = useMemo(() => curlCommand(token, window.location.origin, testRequest(draft)), [token, draft])
  return (
    <Result
      status="success"
      title={t('settings.tokenCreated')}
      subTitle={draft.name || undefined}
      extra={<Button type="primary" onClick={() => navigate(LIST)}>{t('tokens.backToList')}</Button>}
    >
      <Space orientation="vertical" size={16} style={{ width: '100%', textAlign: 'start' }}>
        <TokenSecret token={token} />
        <div>
          <Flex justify="space-between" align="center" gap={8} wrap style={{ marginBottom: 8 }}>
            <Typography.Text strong>{t('tokens.testCommand')}</Typography.Text>
            <Button size="small" icon={<CopyOutlined />} onClick={() => copy(command)}>{t('tokens.copyCommand')}</Button>
          </Flex>
          <pre className="rp-code rp-code--nowrap">{command}</pre>
        </div>
      </Space>
    </Result>
  )
}

