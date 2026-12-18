import { useEffect, useState } from 'react'
import { Alert, App, Button, DatePicker, Form, Input, Modal, Select, Space, Tag, Typography } from 'antd'
import { CopyOutlined, DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Confirm from '../../components/Confirm'
import { api, errText } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import type { TokenRow } from '../../api/types'
import LoadGate from '../../components/LoadGate'
import useFormDraft from './useFormDraft'
import CardTable from '../../components/CardTable'
import { useTableView } from '../../components/TableView'
import type { ColumnsType } from 'antd/es/table'
import { notifyError } from '../../lib/notify'

const SCOPE_COLORS: Record<string, string> = { all: 'gold', ingest: 'blue', query: 'green' }

// A token is a fixed-width secret: proportional type makes it unreadable and unverifiable.
const MONO = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

// Bearer tokens for the machine API (/api/v1 and the legacy ingest/query routes).
// Scopes: all / ingest / query. A secret is shown once on creation; the table keeps only its prefix.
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
  const [open, setOpen] = useState(false)
  const [selected, setSelected] = useState<number[]>([])
  const [form] = Form.useForm()
  const draft = useFormDraft(form, open, creating, () => setOpen(false))
  const selectedScope = Form.useWatch('scope', form)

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
    form.resetFields()
    form.setFieldsValue({ scope: 'all' })
    setOpen(true)
  }

  const create = async () => {
    const v = await form.validateFields()
    setCreating(true)
    try {
    const result = await api.post<{ token: string }>('/api/admin/tokens', {
      name: v.name || '',
      scope: v.scope === 'notify' ? `notify:${v.publisher || ''}` : v.scope || 'all',
      expires: v.expires ? v.expires.format('YYYY-MM-DD') : '',
    })
    setOpen(false)
    // The secret is shown exactly once, so this dialog is the only chance to get it out intact.
    // It gets a read-only field rather than running text: a field never breaks the token across
    // lines, selects itself on focus, and scrolls instead of wrapping when the modal is narrow.
    modal.success({
      title: t('settings.tokenCreated'),
      // Sized so all 48 monospace chars clear the copy button and the confirm icon's indent (~40px
      // of slack measured against SF Mono, the widest of the stack). Should a font ever overrun it
      // anyway, the field scrolls and Copy still yields the whole secret — it degrades, not breaks.
      width: 640,
      content: (
        <Space orientation="vertical" size={12} style={{ width: '100%', marginTop: 8 }}>
          <Space.Compact style={{ width: '100%' }}>
            <Input readOnly value={result.token} onFocus={(e) => e.currentTarget.select()} style={{ fontFamily: MONO }} />
            <Button icon={<CopyOutlined />} onClick={() => copyToken(result.token)}>
              {t('common.copy')}
            </Button>
          </Space.Compact>
          <Typography.Text type="warning" style={{ fontSize: 12 }}>
            {t('settings.tokenCreatedHint')}
          </Typography.Text>
        </Space>
      ),
    })
    load({ quiet: true })
    } catch (e) { notifyError(errText(e, t)) } finally { setCreating(false) }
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

  const cols: ColumnsType<TokenRow> = [
    { key: 'name', title: t('settings.tokenName'), dataIndex: 'name', width: 200, minWidth: 140, ellipsis: true, render: (n: string) => n || '—' },
    {
      key: 'prefix',
      title: t('settings.tokenValue'),
      dataIndex: 'prefix',
      width: 130,
      minWidth: 110,
      render: (prefix: string) => (
        <Typography.Text type="secondary" style={{ fontFamily: MONO }}>
          {prefix}…
        </Typography.Text>
      ),
    },
    {
      key: 'scope',
      title: t('settings.tokenScope'),
      dataIndex: 'scope',
      width: 180,
      minWidth: 120,
      render: (s: string) => <Tag color={SCOPE_COLORS[s] || 'default'}>{s.startsWith('notify:') ? `${t('scope.notify')}: ${s.slice(7)}` : t(`scope.${s}`, s)}</Tag>,
    },
    { key: 'expires', title: t('settings.tokenExpires'), dataIndex: 'expires', width: 170, minWidth: 120, ellipsis: true, render: (e: string) => e || t('settings.tokenNeverExpires') },
    { key: 'lastUsed', title: t('settings.tokenLastUsed'), dataIndex: 'lastUsed', width: 170, minWidth: 120, ellipsis: true, render: (e: string) => e || '—' },
    {
      key: 'actions',
      title: '',
      width: 64,
      minWidth: 56,
      fixed: 'right',
      align: 'right',
      render: (_, r) => (
        <Confirm title={t('common.deleteConfirm')} onConfirm={() => remove(r.id)} okText={t('tokens.deleteAction')} irreversible>
          <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
        </Confirm>
      ),
    },
  ]
  const view = useTableView('tokens', cols, ['name', 'actions'])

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
        dataSource={tokens.filter((token) => `${token.name} ${token.scope} ${t(`scope.${token.scope}`, token.scope)} ${token.prefix}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))}
        pagination={{ pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }}
        scroll={{ x: view.scroll.x + 32 }}
        rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as number[]) }}
        columns={view.columns}
        components={view.components}
        className={view.className}
        tableLayout="fixed"
      />

      <Modal
        open={open}
        confirmLoading={creating}
        closable={!creating}
        maskClosable={!creating}
        title={t('settings.tokens')}
        onOk={create}
        onCancel={draft.close}
        okText={t('common.add')}
        cancelText={t('common.cancel')}
        destroyOnHidden
      >
        <Form form={form} disabled={creating} layout="vertical" initialValues={{ scope: 'all' }}>
          <Form.Item name="name" label={t('settings.tokenName')}>
            <Input placeholder={t('settings.tokenName')} />
          </Form.Item>
          <Form.Item name="scope" label={t('settings.tokenScope')}>
            <Select
              options={[
                { value: 'all', label: t('scope.all') },
                { value: 'ingest', label: t('scope.ingest') },
                { value: 'query', label: t('scope.query') },
                { value: 'notify', label: t('scope.notify') },
              ]}
            />
          </Form.Item>
          {selectedScope === 'notify' && <Form.Item name="publisher" label={t('notify.publisher')} extra={t('notify.publisherHelp')} rules={[{ required: true, pattern: /^[a-z][a-z0-9-]{0,47}$/ }]}><Input /></Form.Item>}
          <Form.Item name="expires" label={t('settings.tokenExpires')}>
            <DatePicker style={{ width: '100%' }} placeholder={t('settings.tokenNeverExpires')} />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
    </LoadGate>
  )
}
