import { useEffect, useState } from 'react'
import { App, Button, Card, Form, Input, Modal, Select, Space, Tag, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { ApiOutlined, DeleteOutlined, PlusOutlined, SendOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Confirm from '../../components/Confirm'
import { api, errText } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import LoadGate from '../../components/LoadGate'
import type { Webhook, WebhooksResp } from '../../api/types'
import useFormDraft from './useFormDraft'
import CardTable from '../../components/CardTable'
import { useTableView } from '../../components/TableView'
import { notifyError } from '../../lib/notify'
import StatusTag from '../../components/StatusTag'

export default function WebhooksPage() {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure()
  const { message } = App.useApp()
  const [hooks, setHooks] = useState<Webhook[]>([])
  const [events, setEvents] = useState<string[]>([])
  const [open, setOpen] = useState(false)
  const [form] = Form.useForm()
  // One GET carries both halves of this page: the receivers and the event vocabulary the Add
  // form offers. Until it lands an empty table says this deployment notifies nobody, and the
  // Add form would offer no events to subscribe to — neither being anything the server said.
  const [loading, setLoading] = useState(true)
  // Separate from `loading` so the reload after adding, testing or deleting a hook refreshes the
  // table in place rather than swapping it for a spinner.
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [search, setSearch] = useState('')
  const [saving, setSaving] = useState(false)
  const draft = useFormDraft(form, open, saving, () => setOpen(false))

  const load = (opts?: LoadOpts) => {
    setLoading(true)
    setLoadErr('')
    return api
      .get<WebhooksResp>('/api/admin/webhooks')
      .then((r) => {
        setHooks(r.webhooks || [])
        setEvents(r.events || [])
        setLoaded(true)
      })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }
  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [retryKey])

  const eventLabel = (code: string) => t(`webhook.event.${code}`, code)

  const submit = async () => {
    const v = await form.validateFields()
    setSaving(true)
    try {
      await api.post('/api/admin/webhooks', { url: v.url, events: v.events, secret: v.secret || '' })
      setOpen(false)
      message.success(t('webhook.msgAdded'))
      await load({ quiet: true })
    } catch (e) { notifyError(errText(e, t)) } finally { setSaving(false) }
  }

  const test = async (id: number) => {
    const r = await api.post<{ ok: boolean; status: number; error: string }>(`/api/admin/webhooks/${id}/test`)
    if (r.ok) message.success(t('webhook.msgTested', { status: r.status }))
    else notifyError(t('webhook.msgTestFailed', { error: r.error || r.status }))
    load({ quiet: true })
  }

  const remove = async (id: number) => {
    await api.del(`/api/admin/webhooks/${id}`)
    load({ quiet: true })
  }

  const statusTag = (h: Webhook) => {
    if (!h.last_delivered_at) return <Typography.Text type="secondary">{t('webhook.never')}</Typography.Text>
    const ok = h.last_status >= 200 && h.last_status < 400
    const label = h.last_status ? String(h.last_status) : h.last_error || '—'
    return (
      <StatusTag tone={ok ? 'success' : 'error'} title={h.last_error}>
        {label}
      </StatusTag>
    )
  }

  const cols: ColumnsType<Webhook> = [
    { key: 'url', title: t('webhook.url'), dataIndex: 'url', ellipsis: true, width: 280, minWidth: 160 },
    {
      key: 'events',
      title: t('webhook.events'),
      dataIndex: 'events',
      width: 220,
      minWidth: 140,
      render: (evs: string[]) => (evs || []).map((e) => <Tag key={e}>{eventLabel(e)}</Tag>),
    },
    { key: 'lastStatus', title: t('webhook.lastStatus'), width: 200, minWidth: 110, render: (_: unknown, h: Webhook) => statusTag(h) },
    {
      key: 'actions',
      title: t('batch.col.actions'),
      width: 170,
      minWidth: 150,
      fixed: 'right',
      align: 'right',
      render: (_: unknown, h: Webhook) => (
        <Space>
          <Button size="small" icon={<SendOutlined />} onClick={() => test(h.id)}>
            {t('webhook.test')}
          </Button>
          <Confirm title={t('webhook.deleteConfirm')} onConfirm={() => remove(h.id)} okText={t('webhook.deleteAction')}>
            <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
          </Confirm>
        </Space>
      ),
    },
  ]
  const view = useTableView('webhooks', cols, ['url', 'actions'])

  return (
    <Card
      title={
        <Space>
          <ApiOutlined />
          {t('webhook.title')}
        </Space>
      }
      extra={
        <Button
          type="primary"
          icon={<PlusOutlined />}
          // The Events field is required and its options come from this page's GET, so opening
          // the form early would ask for a choice out of an empty list.
          disabled={!loaded}
          onClick={() => {
            form.resetFields()
            setOpen(true)
          }}
        >
          {t('webhook.add')}
        </Button>
      }
    >
      <Space orientation="vertical" size={12} style={{ width: '100%' }}>
        <Typography.Text type="secondary">{t('webhook.hint')}</Typography.Text>
        <Input.Search aria-label={t('manage.listSearch')} placeholder={t('manage.listSearch')} allowClear value={search} onChange={(e) => setSearch(e.target.value)} />
        <LoadGate loading={loading && !loaded} error={loaded ? undefined : loadErr} onRetry={load} minHeight={180} title={t('common.loadFailedContent')}>
          <CardTable rowKey="id" size="small" filtered={!!search.trim()} onClearFilters={() => setSearch('')} dataSource={hooks.filter((hook) => `${hook.url} ${hook.events.map(eventLabel).join(' ')} ${hook.events.join(' ')}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))} columns={view.columns} components={view.components} className={view.className} tableLayout="fixed" pagination={{ pageSize: 15, hideOnSinglePage: true, showSizeChanger: false }} scroll={{ x: view.scroll.x }} />
        </LoadGate>
      </Space>

      <Modal title={t('webhook.add')} open={open} onOk={submit} onCancel={draft.close} confirmLoading={saving} closable={!saving} maskClosable={!saving} destroyOnHidden>
        <Form form={form} disabled={saving} layout="vertical">
          <Form.Item name="url" label={t('webhook.url')} rules={[{ required: true, message: t('webhook.required') }]}>
            <Input placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..." />
          </Form.Item>
          <Form.Item name="events" label={t('webhook.events')} rules={[{ required: true, message: t('webhook.required') }]}>
            <Select
              mode="multiple"
              placeholder={t('webhook.events')}
              options={events.map((e) => ({ value: e, label: eventLabel(e) }))}
            />
          </Form.Item>
          <Form.Item name="secret" label={t('webhook.secret')} extra={t('webhook.secretHint')}>
            <Input.Password autoComplete="new-password" />
          </Form.Item>
        </Form>
      </Modal>
    </Card>
  )
}
