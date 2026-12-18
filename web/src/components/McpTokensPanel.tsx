import { useEffect, useMemo, useRef, useState } from 'react'
import { Alert, App, Button, Card, Checkbox, Form, Input, InputNumber, Modal, Select, Space, Typography } from 'antd'
import { CopyOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { useAuth } from '../auth'
import { MCP_DAYS_CEILING, MCP_DEFAULT_DAYS, MCP_NO_LIMIT, MCP_SURFACES, MCP_TOKEN_NAME_MAX, mcpRank, methodAllows, tokenSurfaces, type McpLevel, type McpToken, type McpTokenCreate, type McpSurface, type McpTokenCreated, type McpTokenLevel } from '../api/mcp'
import { copyText, mcpEndpoint, mcpErrText } from '../lib/mcp'
import { accountFor, accountLimits, defaultScopesFor, gridFromScopes, sameScopes, scopesFromGrid, type ScopeGridValue, type ScopesInfo } from '../lib/scopes'
import { useScopes } from '../lib/useScopes'
import ScopeGrid from './ScopeGrid'
import { clientName, tokenSnippets, type McpClient } from '../lib/mcpClients'
import { useMcpTokenSource, type McpTokenSource } from '../lib/useMcpTokenSource'
import { notifyError } from '../lib/notify'
import useFormDraft from '../pages/manage/useFormDraft'
import CodeSnippet from './CodeSnippet'
import LoadGate from './LoadGate'
import McpTokenTable from './McpTokenTable'
import ProofModal, { takeStepUpResume } from './StepUpModal'

// The signed-in account's MCP tokens (ADR 0050, "Account credentials"): list, create with a step-up, show the
// value once with the lines to paste into a client, revoke. What the account may create is what its unit
// grants now, read from the same answer as the list, so the form never offers what the server would refuse.
//
// An account that signs in through an identity provider re-proves itself by leaving the page, so the form is
// kept in sessionStorage across the round trip (name, level and lifetime only, never a value) and the creation
// is finished when the page comes back, as passkey registration is. The section is in the address, so the
// return lands here.
const DRAFT_KEY = 'rp_mcp_create_draft'
const RESUME = 'mcp-create'

function keepDraft(v: McpTokenCreate) {
  try { sessionStorage.setItem(DRAFT_KEY, JSON.stringify(v)) } catch { /* storage disabled: the trip still works, it just will not resume itself */ }
}
/** The request body for a form: a token that never expires carries no lifetime. */
function draftBody(v: FormValues, info: ScopesInfo | null): McpTokenCreate {
  const surfaces = orderedSurfaces(v.surfaces)
  const base: McpTokenCreate = v.never ? { name: v.name.trim(), level: v.level, never: true, surfaces } : { name: v.name.trim(), level: v.level, days: v.days, surfaces }
  // A grid left on everything the account may grant at this level names no grant: the token then follows its
  // account as it always did. Only a narrowed grid is a grant of its own.
  if (!info || !v.grid) return base
  const chosen = scopesFromGrid(v.grid)
  return sameScopes(chosen, defaultGrant(info, v.level, surfaces)) ? base : { ...base, scopes: chosen }
}

/** What a new token holds at a level until the grid is changed: the backend's own default, so the grid shows what is issued. */
function defaultGrant(info: ScopesInfo, level: McpTokenLevel, surfaces: McpSurface[]): string[] {
  return defaultScopesFor(info, level, surfaces)
}

/** The surfaces in the order the server writes them, whatever order they were ticked in. */
const orderedSurfaces = (picked: McpSurface[] | undefined): McpSurface[] => MCP_SURFACES.filter((x) => picked?.includes(x))

/** The grid of the create form, a form field. It cannot offer what the account lacks or what the level excludes. */
function AccountGrant({ info, level, surfaces, value, onChange }: { info: ScopesInfo; level: McpTokenLevel; surfaces: McpSurface[]; value?: ScopeGridValue; onChange?: (v: ScopeGridValue) => void }) {
  const limits = useMemo(() => accountLimits(info.resources, accountFor(info, surfaces).grantable, level), [info, level, surfaces])
  return <ScopeGrid resources={info.resources} limits={limits} value={value ?? {}} onChange={(v) => onChange?.(v)} />
}
function dropDraft() {
  try { sessionStorage.removeItem(DRAFT_KEY) } catch { /* nothing kept */ }
}
function takeDraft(): McpTokenCreate | null {
  try {
    const raw = sessionStorage.getItem(DRAFT_KEY)
    sessionStorage.removeItem(DRAFT_KEY)
    const v = raw ? JSON.parse(raw) : null
    return v && typeof v.name === 'string' && (v.level === 'read' || v.level === 'account') && (v.never === true || Number.isInteger(v.days)) && Array.isArray(v.surfaces) && v.surfaces.length > 0 ? v : null
  } catch { return null }
}

// A token's value lives in this component's state while the "new token" dialog is open and nowhere else:
// closing the dialog drops it, and the list only ever carries a prefix.

interface FormValues {
  name: string
  level: McpTokenLevel
  days: number
  never?: boolean
  grid?: ScopeGridValue
  surfaces: McpSurface[]
}

/** The wording that differs by the surface a page is about: the title, the notices and the dialog's title. */
const WORDS: Record<McpSurface, { title: string; hint: string; offPortal: string; offOU: string; createTitle: string }> = {
  mcp: { title: 'mcp.me.title', hint: 'mcp.me.hint', offPortal: 'mcp.me.offPortal', offOU: 'mcp.me.offOU', createTitle: 'mcp.me.createTitle' },
  api: { title: 'apiAccess.tokens.title', hint: 'apiAccess.tokens.hint', offPortal: 'apiAccess.offPortal', offOU: 'apiAccess.offOU', createTitle: 'apiAccess.tokens.createTitle' },
}

/**
 * `surface`: the product the page around the panel is about. A token made here is for it (the Connect page
 * makes MCP tokens, the API access page API tokens), and the form offers the other surface as a second box.
 * `client`: the assistant the connect page is setting up, so a new token's config is shown for that client.
 * `source`: the account's already-loaded answer, when the page around the panel loaded it; without one the
 * panel loads it itself.
 */
export default function McpTokensPanel({ client, source, surface = 'mcp' }: { client?: McpClient; source?: McpTokenSource; surface?: McpSurface } = {}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { totpEnabled } = useAuth()
  const own = useMcpTokenSource(!source)
  const { info: scopes, error: scopesError, reload: reloadScopes } = useScopes()
  const { data, error, loading, reload: load } = source ?? own
  const [busy, setBusy] = useState(false)

  const personal = (data?.tokens ?? []).filter((x) => x.kind !== 'oauth')
  const apps = (data?.tokens ?? []).filter((x) => x.kind === 'oauth')
  // The portal switch and the unit's level are each surface's own; this page's surface decides the notices and
  // the create button, and the dialog checks the other one for itself.
  const portalOn = (x: McpSurface): boolean => (x === 'api' ? data?.api_enabled === true : data?.enabled === true)
  const accessOn = (x: McpSurface): McpLevel => (x === 'api' ? data?.policy.api_access : data?.policy.access) ?? 'off'
  const usable = (x: McpSurface): boolean => !!data && portalOn(x) && mcpRank(accessOn(x)) > 0
  const words = WORDS[surface]
  const portalOff = data ? !portalOn(surface) : false
  const access = accessOn(surface)
  const unitOff = data ? mcpRank(access) === 0 : false
  // A unit that does not allow personal tokens has no create button at all, not a disabled one: there is nothing
  // the account can do about it here. The tokens it already holds stay listed, marked suspended.
  const tokensAllowed = methodAllows(data?.policy.auth_methods, 'token')
  const oauthAllowed = methodAllows(data?.policy.auth_methods, 'oauth')
  const canCreate = usable(surface) && tokensAllowed
  // 0 is "no limit": the form then offers any lifetime up to the ceiling, and a token that never expires.
  const noLimit = !!data && data.policy.max_days === MCP_NO_LIMIT
  const maxDays = noLimit ? MCP_DAYS_CEILING : Math.max(1, Math.min(data?.policy.max_days ?? 1, MCP_DAYS_CEILING))

  const revoke = async (token: McpToken) => {
    setBusy(true)
    try {
      await api.del(`/api/me/mcp/tokens/${token.id}`)
      message.success(t(token.kind === 'oauth' ? 'mcp.apps.revoked' : 'mcp.revoked'))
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
  const levelNow = Form.useWatch('level', form) as McpTokenLevel | undefined
  const surfacesNow = orderedSurfaces(Form.useWatch('surfaces', form) as McpSurface[] | undefined)

  // The far side of a trip to the identity provider: the proof is a cookie the browser already carries, so the
  // interrupted creation runs with an empty typed proof.
  const resumed = useRef(false)
  useEffect(() => {
    if (resumed.current) return
    resumed.current = true
    if (takeStepUpResume(RESUME) !== RESUME) { dropDraft(); return }
    const kept = takeDraft()
    if (kept) void create('', kept)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // The lowest level among the surfaces the token is for caps its own level, as the server checks it.
  const levelsFor = (picked: McpSurface[]): McpTokenLevel[] => {
    const ceiling = Math.min(...(picked.length > 0 ? picked : [surface]).map((x) => mcpRank(accessOn(x))))
    return (['read', 'account'] as McpTokenLevel[]).filter((level) => mcpRank(level) <= ceiling)
  }
  const levels = useMemo(() => levelsFor(surfacesNow), [surfacesNow, data]) // eslint-disable-line react-hooks/exhaustive-deps
  const openCreate = () => {
    form.resetFields()
    const picked: McpSurface[] = [surface]
    const level = levelsFor(picked)[0] ?? 'read'
    form.setFieldsValue({ name: '', level, days: Math.min(MCP_DEFAULT_DAYS, maxDays), never: false, surfaces: picked, grid: scopes ? gridFromScopes(defaultGrant(scopes, level, picked)) : undefined })
    setOpen(true)
  }
  // Ticking or unticking a surface can lower what the token may be: its level and its grid follow, as they do
  // when the level itself is changed.
  const onSurfacesChange = (next: McpSurface[]) => {
    const picked = orderedSurfaces(next)
    form.setFieldValue('surfaces', picked)
    const allowed = levelsFor(picked)
    const current = form.getFieldValue('level') as McpTokenLevel
    const level = allowed.includes(current) ? current : (allowed[allowed.length - 1] ?? 'read')
    form.setFieldValue('level', level)
    if (scopes) form.setFieldValue('grid', gridFromScopes(defaultGrant(scopes, level, picked)))
  }

  // The form is checked first, then the proof is asked for, then the one request is sent with both. The
  // proof is typed into the dialog and dies with it; nothing is kept for next time.
  const submitForm = async () => {
    // A field the form refuses already says why, beside the field.
    try { await form.validateFields() } catch { return }
    const v = form.getFieldsValue(true) as FormValues
    keepDraft(draftBody(v, scopes))
    setProofOpen(true)
  }
  const create = async (proof: string, given?: McpTokenCreate) => {
    setProofOpen(false)
    dropDraft()
    setCreating(true)
    try {
      const v = form.getFieldsValue(true) as FormValues
      const chosen: McpTokenCreate = given ?? draftBody(v, scopes)
      const result = await api.stepUp<McpTokenCreated>('POST', '/api/me/mcp/tokens', proof, chosen)
      setOpen(false)
      setCreated(result)
      await load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setCreating(false) }
  }

  return (
    <Card
      title={t(words.title)}
      extra={<Button aria-label={t('mcp.refresh')} icon={<ReloadOutlined />} disabled={busy} onClick={() => void load()} />}
    >
      <LoadGate loading={loading} error={error} onRetry={() => void load()} minHeight={160} title={t('mcp.loadFailed')}>
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>{t(words.hint)}</Typography.Paragraph>
          {portalOff && <Alert type="warning" showIcon title={t(words.offPortal)} />}
          {!portalOff && unitOff && <Alert type="warning" showIcon title={t(words.offOU)} />}
          {canCreate && (
            <Typography.Text type="secondary">
              {noLimit ? t('mcp.me.limitsNone', { level: t(`mcp.level.${access}`) }) : t('mcp.me.limits', { level: t(`mcp.level.${access}`), count: maxDays })}
            </Typography.Text>
          )}
          {!portalOff && !unitOff && !tokensAllowed && <Alert type="info" showIcon title={t('mcp.me.tokenOff')} />}
          {tokensAllowed && (
            <div>
              <Button type="primary" icon={<PlusOutlined />} disabled={!canCreate} onClick={openCreate}>{t('mcp.me.create')}</Button>
            </div>
          )}
          <McpTokenTable tokens={personal} surface={surface} busy={busy} onRevoke={revoke} />
          {canCreate && surface === 'mcp' && (
            <Typography.Text type="secondary">{t('mcp.me.urlHint', { url: mcpEndpoint(data?.public_url) })}</Typography.Text>
          )}
          {surface === 'mcp' && apps.length > 0 && (
            <>
              <Typography.Text strong>{t('mcp.apps.title')}</Typography.Text>
              <Typography.Text type="secondary">{t('mcp.apps.hint')}</Typography.Text>
              {!portalOff && !unitOff && !oauthAllowed && <Alert type="info" showIcon title={t('mcp.me.oauthOff')} />}
              <McpTokenTable tokens={apps} apps busy={busy} onRevoke={revoke} />
            </>
          )}
        </Space>
      </LoadGate>

      <Modal
        open={open}
        title={t(words.createTitle)}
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
            name="surfaces"
            label={t('mcp.me.surfaces')}
            extra={t('mcp.me.surfacesHint')}
            rules={[{ validator: (_, v: McpSurface[] | undefined) => ((v ?? []).length > 0 ? Promise.resolve() : Promise.reject(new Error(t('mcp.me.surfacesRequired')))) }]}
          >
            <Checkbox.Group
              onChange={(next) => onSurfacesChange(next as McpSurface[])}
              options={MCP_SURFACES.map((x) => ({
                value: x,
                // A surface the account cannot use right now cannot be ticked, and says so; the page's own is
                // never disabled here, because the page does not offer to create when it is off.
                disabled: x !== surface && !usable(x),
                label: x !== surface && !usable(x) ? `${t(`mcp.surface.${x}`)} (${t('mcp.me.surfaceUnavailable')})` : t(`mcp.surface.${x}`),
              }))}
            />
          </Form.Item>
          <Form.Item
            name="level"
            label={t('mcp.me.level')}
            extra={levels.map((level) => t(`mcp.levelHint.${level}`)).join(' ')}
          >
            <Select
              options={levels.map((level) => ({ value: level, label: t(`mcp.level.${level}`) }))}
              onChange={(level: McpTokenLevel) => { if (scopes) form.setFieldValue('grid', gridFromScopes(defaultGrant(scopes, level, surfacesNow))) }}
            />
          </Form.Item>
          {scopesError && <Alert type="warning" showIcon title={t('scopes.loadFailed')} action={<Button size="small" onClick={reloadScopes}>{t('common.retry')}</Button>} />}
          {scopes && (
            <Form.Item
              name="grid"
              label={t('scopes.personalLabel')}
              extra={t('scopes.personalHint')}
              rules={[{ validator: (_, v: ScopeGridValue | undefined) => (scopesFromGrid(v ?? {}).length > 0 ? Promise.resolve() : Promise.reject(new Error(t('scopes.pickOne')))) }]}
            >
              <AccountGrant info={scopes} level={levelNow ?? 'read'} surfaces={surfacesNow} />
            </Form.Item>
          )}
          <Form.Item noStyle shouldUpdate={(a, b) => a.never !== b.never}>
            {({ getFieldValue }) => (
              <Form.Item name="days" label={t('mcp.me.days')} extra={noLimit ? undefined : t('mcp.me.daysHint', { count: maxDays })} rules={[{ required: !getFieldValue('never'), type: 'number', min: 1, max: maxDays }]}>
                <InputNumber min={1} max={maxDays} precision={0} suffix={t('mcp.me.daysUnit')} style={{ width: 160 }} disabled={!!getFieldValue('never')} />
              </Form.Item>
            )}
          </Form.Item>
          {noLimit && (
            <Form.Item name="never" valuePropName="checked" extra={t('mcp.me.neverHint')}>
              <Checkbox>{t('mcp.me.never')}</Checkbox>
            </Form.Item>
          )}
        </Form>
      </Modal>

      <ProofModal
        open={proofOpen}
        totpEnabled={totpEnabled}
        resume={RESUME}
        onCancel={() => { setProofOpen(false); dropDraft() }}
        onSubmit={(proof) => create(proof)}
      />

      <CreatedModal created={created} base={data?.public_url} client={client} onClose={() => setCreated(null)} />
    </Card>
  )
}

/** The new token's value, once, with what to paste into a client. Closing it forgets the value. */
function CreatedModal({ created, base, client, onClose }: { created: McpTokenCreated | null; base?: string; client?: McpClient; onClose: () => void }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const url = mcpEndpoint(base)
  const token = created?.token ?? ''
  const copy = async (text: string) => {
    if (await copyText(text)) message.success(t('mcp.me.copied'))
    else message.warning(t('mcp.me.copyFailed'))
  }
  // The configuration of the assistant being set up, or none: another client's lines would not work in it.
  const own = client ? tokenSnippets(client, url, token) : []
  // The assistant hint is for a token that works on MCP; one made for the API alone has nothing to configure.
  const forMcp = !created || tokenSurfaces(created.item ?? {}).includes('mcp')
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
          {client && own.length > 0 ? (
            <>
              <Typography.Text strong>{t('mcp.me.setupFor', { name: clientName(client, t) })}</Typography.Text>
              {own.map((snippet) => <CodeSnippet key={snippet.text} label={t(`connect.snippet.${snippet.kind}`)} text={snippet.text} />)}
            </>
          ) : (
            !client && forMcp && <Typography.Text type="secondary">{t('mcp.me.pickClient')}</Typography.Text>
          )}
        </Space>
      )}
    </Modal>
  )
}
