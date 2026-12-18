import { useEffect, useState } from 'react'
import { Alert, App, Button, Checkbox, DatePicker, Form, Input, Modal, Segmented, Space, Tag, Tooltip, Typography } from 'antd'
import { CopyOutlined, DeleteOutlined, EditOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'
import Confirm from '../../components/Confirm'
import { api } from '../../api/client'
import ScopeGrid from '../../components/ScopeGrid'
import { mcpErrText } from '../../lib/mcp'
import { useScopes } from '../../lib/useScopes'
import { gridEntries, gridFromScopes, legacyScopes, machineLimits, sameScopes, scopeRank, scopesFromGrid, scopeTagText, type ScopeGridValue, type ScopeLevel, type ScopesInfo } from '../../lib/scopes'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import type { TokenRow } from '../../api/types'
import LoadGate from '../../components/LoadGate'
import useFormDraft from './useFormDraft'
import CardTable from '../../components/CardTable'
import { notifyError } from '../../lib/notify'

// What a token holds, as the list shows it: the stored grant, or for a token made before grants existed the
// scopes its old single scope means. A notification publisher token (notify:<service>) holds no grant.
const grantOf = (r: TokenRow): string[] => (r.scopes && r.scopes.length > 0 ? r.scopes : legacyScopes(r.scope))
const PRESET_KEYS = ['ingest', 'read_only', 'everything'] as const

// The grid of the create form with its three presets. A form field: it takes `value` and `onChange` from the Form.Item.
function MachineGrant({ info, failed, onRetry, value, onChange }: { info: ScopesInfo | null; failed: boolean; onRetry: () => void; value?: ScopeGridValue; onChange?: (v: ScopeGridValue) => void }) {
  const { t } = useTranslation()
  if (failed) return <Alert type="error" showIcon title={t('scopes.loadFailed')} action={<Button size="small" onClick={onRetry}>{t('common.retry')}</Button>} />
  if (!info) return null
  const grid = value ?? {}
  return (
    <Space orientation="vertical" size={8} style={{ width: '100%' }}>
      <Space wrap size={8} role="group" aria-label={t('scopes.presets')}>
        {PRESET_KEYS.map((key) => {
          const preset = info.machine_presets.find((p) => p.key === key)
          if (!preset) return null
          const active = sameScopes(scopesFromGrid(grid), preset.scopes)
          return (
            <Button key={key} size="small" type={active ? 'primary' : 'default'} aria-pressed={active} onClick={() => onChange?.(gridFromScopes(preset.scopes))}>
              {t(`scopes.preset.${key}`)}
            </Button>
          )
        })}
      </Space>
      <ScopeGrid resources={info.resources} limits={machineLimits(info.resources)} value={grid} onChange={(v) => onChange?.(v)} />
    </Space>
  )
}

// A token is a fixed-width secret: proportional type makes it unreadable and unverifiable.
const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

// Bearer tokens for the machine API (/api/v1 and the legacy ingest/query routes).
// A token holds a grant of resource:level scopes (ADR 0054), chosen on a grid. A secret is shown once on creation; the table keeps only its prefix.
export default function TokensPage() {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure()
  const { message, modal } = App.useApp()
  const [tokens, setTokens] = useState<TokenRow[]>([])
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [search, setSearch] = useState('')
  const [creating, setCreating] = useState(false)
  // The token whose dialog is open for editing; null when the dialog creates one.
  const [editing, setEditing] = useState<TokenRow | null>(null)
  const [open, setOpen] = useState(false)
  // Ticked to lift a legacy write-only token's limit by saving the grid as its grant (ADR 0054).
  const [regrant, setRegrant] = useState(false)
  const [selected, setSelected] = useState<number[]>([])
  const [form] = Form.useForm()
  const draft = useFormDraft(form, open, creating, () => setOpen(false))
  const watchedKind = Form.useWatch('kind', form)
  // An existing token keeps its kind, and the kind switch is not rendered for it, so the form has no kind to watch.
  const kind = editing ? (editing.scope.startsWith('notify:') ? 'notify' : 'grant') : watchedKind
  const { info: scopes, error: scopesError, reload: reloadScopes } = useScopes()

  const load = (opts?: LoadOpts) => {
    setLoading(true); setLoadErr('')
    return api
      .get<{ tokens: TokenRow[] }>('/api/admin/tokens')
      .then((r) => { setTokens(r.tokens || []); setLoaded(true) })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }

  useEffect(() => {
    load()
  }, [retryKey])

  const openAdd = () => {
    setEditing(null)
    form.resetFields()
    const everything = scopes?.machine_presets.find((p) => p.key === 'everything')
    form.setFieldsValue({ kind: 'grant', grid: gridFromScopes(everything?.scopes) })
    setOpen(true)
  }

  // The secret is shown exactly once, so this dialog is the only chance to get it out intact.
  // It gets a read-only field rather than running text: a field never breaks the token across
  // lines, selects itself on focus, and scrolls instead of wrapping when the modal is narrow.
  const showSecret = (title: string, token: string) => {
    modal.success({
      title,
      // Sized so all 48 monospace chars clear the copy button and the confirm icon's indent (~40px
      // of slack measured against SF Mono, the widest of the stack). Should a font ever overrun it
      // anyway, the field scrolls and Copy still yields the whole secret — it degrades, not breaks.
      width: 640,
      content: (
        <Space orientation="vertical" size={12} style={{ width: '100%', marginTop: 8 }}>
          <Space.Compact style={{ width: '100%' }}>
            <Input readOnly value={token} onFocus={(e) => e.currentTarget.select()} style={{ fontFamily: MONO }} />
            <Button icon={<CopyOutlined />} onClick={() => copyToken(token)}>
              {t('common.copy')}
            </Button>
          </Space.Compact>
          <Typography.Text type="warning" style={{ fontSize: 12 }}>
            {t('settings.tokenCreatedHint')}
          </Typography.Text>
        </Space>
      ),
    })
  }

  const create = async () => {
    // A field the form refuses already says why, beside the field.
    let v: Awaited<ReturnType<typeof form.validateFields>>
    try { v = await form.validateFields() } catch { return }
    setCreating(true)
    try {
    const expires = v.expires ? v.expires.format('YYYY-MM-DD') : ''
    const result = await api.post<{ token: string }>('/api/admin/tokens', v.kind === 'notify'
      ? { name: v.name || '', scope: `notify:${v.publisher || ''}`, expires }
      : { name: v.name || '', scopes: scopesFromGrid(v.grid ?? {}), expires })
    setOpen(false)
    showSecret(t('settings.tokenCreated'), result.token)
    load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setCreating(false) }
  }

  // navigator.clipboard needs a secure context; where it is unavailable the field above is still
  // focus-to-select, so the token stays recoverable by hand rather than silently lost.
  const copyToken = async (token: string) => {
    try {
      await navigator.clipboard.writeText(token)
      message.success(t('common.done'))
    } catch {
      message.warning(t('settings.tokenCreatedHint'))
    }
  }

  const grantTags = (r: TokenRow) => {
    if (r.scope.startsWith('notify:')) return [{ key: 'notify', text: `${t('scope.notify')}: ${r.scope.slice(7)}`, level: 'read' as ScopeLevel }]
    const grid = gridFromScopes(grantOf(r))
    return gridEntries(grid).map(([name, level]) => ({ key: name, text: scopeTagText(t, name, level), level }))
  }
  const grantText = (r: TokenRow) => grantTags(r).map((x) => x.text).join(' ')

  const openEdit = (r: TokenRow) => {
    setEditing(r)
    setRegrant(false)
    form.resetFields()
    const publisher = r.scope.startsWith('notify:')
    form.setFieldsValue({
      kind: publisher ? 'notify' : 'grant',
      name: r.name,
      grid: publisher ? undefined : gridFromScopes(grantOf(r)),
      expires: r.expires ? dayjs(r.expires) : undefined,
    })
    setOpen(true)
  }

  // Saves the open dialog: PATCH for an existing token, POST for a new one. An edit sends only what changed, so
  // a rename can never rewrite the grant or truncate an expiry set through the API. The grant goes when the grid
  // changed or, for a legacy write-only token, when the admin ticked the box that lifts the limit (ADR 0054).
  const save = async () => {
    if (!editing) return create()
    let v: Awaited<ReturnType<typeof form.validateFields>>
    try { v = await form.validateFields() } catch { return }
    setCreating(true)
    try {
      const body: Record<string, unknown> = { name: v.name || '' }
      const expires = v.expires ? v.expires.format('YYYY-MM-DD') : ''
      if (expires !== editing.expires.slice(0, 10)) body.expires = expires
      if (!editing.scope.startsWith('notify:')) {
        const next = scopesFromGrid(v.grid ?? {})
        if ((editing.legacy_write_only && regrant) || !sameScopes(next, grantOf(editing))) body.scopes = next
      }
      await api.patch(`/api/admin/tokens/${editing.id}`, body)
      setOpen(false)
      message.success(t('common.done'))
      load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) } finally { setCreating(false) }
  }

  const regenerate = async (id: number) => {
    try {
      const result = await api.post<{ token: string }>(`/api/admin/tokens/${id}/rotate`)
      showSecret(t('tokens.regenerated'), result.token)
      load({ quiet: true })
    } catch (e) { notifyError(mcpErrText(e, t)) }
  }

  const remove = async (id: number) => {
    await api.del(`/api/admin/tokens/${id}`)
    load({ quiet: true })
  }

  const removeSelected = async () => {
    await Promise.all(selected.map((id) => api.del(`/api/admin/tokens/${id}`)))
    setSelected([])
    message.success(t('common.done'))
    load({ quiet: true })
  }

  return (
    <LoadGate loading={loading && !loaded} error={loaded ? undefined : loadErr} onRetry={load}>
    <Space orientation="vertical" size={16} style={{ width: '100%' }}>
      {loaded && loadErr && <Alert type="error" title={loadErr} />}
      <Space wrap>
        <Input.Search allowClear aria-label={t('manage.listSearch')} placeholder={t('manage.listSearch')} value={search} onChange={(e) => setSearch(e.target.value)} style={{ width: 280, maxWidth: '100%' }} />
        <Button type="primary" icon={<PlusOutlined />} onClick={openAdd}>
          {t('common.add')}
        </Button>
        {selected.length > 0 && (
          <Confirm title={t('common.deleteConfirm')} onConfirm={removeSelected} okText={t('tokens.deleteSelectedAction')} irreversible>
            <Button danger icon={<DeleteOutlined />}>
              {t('common.deleteSelected')} ({selected.length})
            </Button>
          </Confirm>
        )}
      </Space>

      <CardTable<TokenRow>
        rowKey="id"
        size="small"
        loading={loading}
        filtered={!!search.trim()}
        onClearFilters={() => setSearch('')}
        dataSource={tokens.filter((token) => `${token.name} ${token.scope} ${grantText(token)} ${token.prefix}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))}
        pagination={{ pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }}
        scroll={{ x: 'max-content' }}
        rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as number[]) }}
        columns={[
          { title: t('settings.tokenName'), dataIndex: 'name', render: (n: string) => n || '—' },
          {
            title: t('settings.tokenValue'),
            dataIndex: 'prefix',
            render: (prefix: string) => (
              <Typography.Text type="secondary" style={{ fontFamily: MONO }}>
                {prefix}…
              </Typography.Text>
            ),
          },
          {
            title: t('settings.tokenScope'),
            dataIndex: 'scope',
            render: (_: string, r: TokenRow) => {
              const tags = grantTags(r)
              if (tags.length === 0) return <Typography.Text type="secondary">{t('scopes.noGrant')}</Typography.Text>
              return (
                <Space size={[4, 4]} wrap>
                  {tags.map((x) => <Tag key={x.key} color={scopeRank(x.level) > 1 ? 'blue' : 'default'} style={{ marginInlineEnd: 0 }}>{x.text}</Tag>)}
                  {r.legacy_write_only && (
                    <Tooltip title={t('scopes.legacyWriteOnlyHint')}>
                      <Tag color="gold" style={{ marginInlineEnd: 0 }}>{t('scopes.legacyWriteOnly')}</Tag>
                    </Tooltip>
                  )}
                </Space>
              )
            },
          },
          { title: t('settings.tokenExpires'), dataIndex: 'expires', render: (e: string) => e || t('settings.tokenNeverExpires') },
          { title: t('settings.tokenLastUsed'), dataIndex: 'lastUsed', render: (e: string) => e || '—' },
          {
            title: '',
            width: 120,
            align: 'right',
            render: (_, r) => (
              <Space size={4}>
                <Tooltip title={t('common.edit')}>
                  <Button size="small" icon={<EditOutlined />} aria-label={t('common.edit')} onClick={() => openEdit(r)} />
                </Tooltip>
                <Confirm title={t('tokens.regenerateConfirm')} description={t('tokens.regenerateDescription')} onConfirm={() => regenerate(r.id)} okText={t('tokens.regenerateAction')}>
                  <Tooltip title={t('tokens.regenerate')}>
                    <Button size="small" icon={<ReloadOutlined />} aria-label={t('tokens.regenerate')} />
                  </Tooltip>
                </Confirm>
                <Confirm title={t('common.deleteConfirm')} onConfirm={() => remove(r.id)} okText={t('tokens.deleteAction')} irreversible>
                  <Tooltip title={t('common.delete')}>
                    <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
                  </Tooltip>
                </Confirm>
              </Space>
            ),
          },
        ]}
      />

      <Modal
        open={open}
        confirmLoading={creating}
        closable={!creating}
        maskClosable={!creating}
        title={editing ? t('tokens.editTitle') : t('settings.tokens')}
        onOk={save}
        onCancel={draft.close}
        okText={editing ? t('common.save') : t('common.add')}
        cancelText={t('common.cancel')}
        destroyOnHidden
      >
        <Form form={form} disabled={creating} layout="vertical" initialValues={{ kind: 'grant' }}>
          <Form.Item name="name" label={t('settings.tokenName')}>
            <Input placeholder={t('settings.tokenName')} />
          </Form.Item>
          {!editing && <Form.Item name="kind" label={t('tokens.kind')}>
            <Segmented block options={[{ value: 'grant', label: t('tokens.kind.grant') }, { value: 'notify', label: t('tokens.kind.notify') }]} />
          </Form.Item>}
          {editing?.legacy_write_only && (
            <Alert
              type="warning"
              showIcon
              title={t('tokens.legacyRegrant')}
              description={<Checkbox checked={regrant} onChange={(e) => setRegrant(e.target.checked)}>{t('tokens.legacyRegrantAction')}</Checkbox>}
            />
          )}
          {kind !== 'notify' && (
            <Form.Item
              name="grid"
              label={t('settings.tokenScope')}
              extra={t('scopes.machineHint')}
              rules={[{ validator: (_, v: ScopeGridValue | undefined) => (scopesFromGrid(v ?? {}).length > 0 ? Promise.resolve() : Promise.reject(new Error(t('scopes.pickOne')))) }]}
            >
              <MachineGrant info={scopes} failed={scopesError} onRetry={reloadScopes} />
            </Form.Item>
          )}
          {editing && kind === 'notify' && <Alert type="info" showIcon title={t('tokens.notifyGrantFixed')} />}
          {!editing && kind === 'notify' && <Form.Item name="publisher" label={t('notify.publisher')} extra={t('notify.publisherHelp')} rules={[{ required: true, pattern: /^[a-z][a-z0-9-]{0,47}$/ }]}><Input /></Form.Item>}
          <Form.Item name="expires" label={t('settings.tokenExpires')}>
            <DatePicker style={{ width: '100%' }} placeholder={t('settings.tokenNeverExpires')} />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
    </LoadGate>
  )
}
