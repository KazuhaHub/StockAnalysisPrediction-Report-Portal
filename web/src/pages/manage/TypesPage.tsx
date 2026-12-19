import { useEffect, useState } from 'react'
import {
  App,
  AutoComplete,
  Button,
  Checkbox,
  ConfigProvider,
  Form,
  Input,
  Modal,
  Popover,
  Space,
  Tag,
  Tooltip,
  Typography,
} from 'antd'
import { DeleteOutlined, DownOutlined, PlusOutlined, ReloadOutlined, RollbackOutlined } from '@ant-design/icons'
import type { ColumnsType } from 'antd/es/table'
import { useTranslation } from 'react-i18next'
import Confirm from '../../components/Confirm'
import { api, errText } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import type { TypeGroup, TypeRow, TypesResp } from '../../api/types'
import { DragHandle, SortableWrapper, sortableTableComponents } from './dnd'
import LoadGate from '../../components/LoadGate'
import SettingsSaveBar from './SettingsSaveBar'
import CardTable, { NoMatches } from '../../components/CardTable'
import { notifyError } from '../../lib/notify'
import { useTableView } from '../../components/TableView'

// antd's Tag preset colors (https://ant.design/components/tag) — "default" maps
// to no color prop (the neutral grey Tag).
const TAG_COLORS = [
  'default',
  'magenta',
  'red',
  'volcano',
  'orange',
  'gold',
  'lime',
  'green',
  'cyan',
  'blue',
  'geekblue',
  'purple',
]

// Representative hex for each preset (Tag itself only exposes the named token,
// not a hex, and we need a solid fill for the swatch dots below).
const SWATCH_HEX: Record<string, string> = {
  magenta: '#eb2f96',
  red: '#f5222d',
  volcano: '#fa541c',
  orange: '#fa8c16',
  gold: '#faad14',
  lime: '#a0d911',
  green: '#52c41a',
  cyan: '#13c2c2',
  blue: '#1677ff',
  geekblue: '#2f54eb',
  purple: '#722ed1',
}

function ColorSwatch({ color, size, selected }: { color: string; size: number; selected?: boolean }) {
  const hex = SWATCH_HEX[color]
  return (
    <span
      style={{
        display: 'inline-block',
        width: size,
        height: size,
        borderRadius: '50%',
        flexShrink: 0,
        background: hex || 'var(--ant-color-fill-tertiary)',
        border: hex ? 'none' : '1px solid var(--ant-color-border)',
        boxShadow: selected
          ? `0 0 0 2px var(--ant-color-bg-container), 0 0 0 4px ${hex || 'var(--ant-color-text-tertiary)'}`
          : undefined,
      }}
    />
  )
}

// Compact swatch-grid color picker: a small dot button that opens a palette of
// dot buttons on click, replacing a plain <Select> of color-name Tags (which
// visually doubled up as nested pills-in-a-list).
function KindColorPicker({ color, onChange }: { color: string; onChange: (color: string) => void }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Popover
      trigger="click"
      open={open}
      onOpenChange={setOpen}
      placement="bottomLeft"
      content={
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, width: 168 }}>
          {TAG_COLORS.map((c) => (
            <Tooltip key={c} title={c}>
              <button
                type="button"
                aria-label={c}
                onClick={() => {
                  onChange(c)
                  setOpen(false)
                }}
                style={{ padding: 2, border: 'none', background: 'none', cursor: 'pointer', lineHeight: 0 }}
              >
                <ColorSwatch color={c} size={20} selected={c === color} />
              </button>
            </Tooltip>
          ))}
        </div>
      }
    >
      <button
        type="button"
        aria-label={t('types.kindColor')}
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          gap: 5,
          padding: '3px 7px',
          border: '1px solid var(--ant-color-border)',
          borderRadius: 'var(--ant-border-radius-sm)',
          background: 'var(--ant-color-bg-container)',
          cursor: 'pointer',
        }}
      >
        <ColorSwatch color={color} size={14} />
        <DownOutlined style={{ fontSize: 9, color: 'var(--ant-color-text-tertiary)' }} />
      </button>
    </Popover>
  )
}

export default function TypesPage() {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const { message } = App.useApp()
  const [groups, setGroups] = useState<TypeGroup[]>([])
  const [kinds, setKinds] = useState<string[]>([])
  const [colors, setColors] = useState<Record<string, string>>({})
  const [loading, setLoading] = useState(true) // a request is in flight
  const [loaded, setLoaded] = useState(false) // …and at least one has landed, so the page has something to show
  const [loadErr, setLoadErr] = useState('')
  const [saving, setSaving] = useState(false)
  const [ordering, setOrdering] = useState(false)
  const busy = saving || ordering
  const [savedGroups, setSavedGroups] = useState<TypeGroup[]>([])
  const [search, setSearch] = useState('')
  const signature = (items: TypeGroup[]) => JSON.stringify(items.flatMap((group) => group.rows).map(({ name, label, kind, isSummary }) => ({ name, label, kind, isSummary })).sort((a, b) => a.name.localeCompare(b.name)))
  const dirty = loaded && signature(groups) !== signature(savedGroups)
  const [open, setOpen] = useState(false)
  const [selected, setSelected] = useState<string[]>([])
  const [reclassifying, setReclassifying] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const [addForm] = Form.useForm()

  const load = (opts?: LoadOpts) => {
    setLoading(true)
    setLoadErr('')
    return api
      .get<TypesResp>('/api/admin/types')
      .then((r) => {
        setGroups(r.groups || [])
        setSavedGroups(r.groups || [])
        setKinds(r.kinds || [])
        setColors(r.colors || {})
        setLoaded(true)
      })
      // Not optional here: save() posts every row this page holds, so a swallowed failure would
      // leave an empty `groups` under a live Save button — one click from writing "no types at
      // all" over the real configuration.
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }

  const saveColor = async (kind: string, color: string) => {
    setColors((c) => ({ ...c, [kind]: color }))
    await api.post('/api/admin/kind-colors', { kind, color })
  }

  useEffect(() => {
    load()
  }, [retryKey])

  const update = (name: string, patch: Partial<TypeRow>) =>
    setGroups((gs) => gs.map((g) => ({ ...g, rows: g.rows.map((r) => (r.name === name ? { ...r, ...patch } : r)) })))

  // Not async: SortableWrapper calls onReorder without awaiting it, so a rejected save from an
  // async function was an unhandled promise rejection — no toast, no revert, and the admin left
  // looking at an order the server never took. Handled here instead, and a rejection reloads.
  const reorderGroup = (kind: string, orderedNames: string[]) => {
    if (dirty || busy || search.trim()) return
    setOrdering(true)
    setGroups((gs) =>
      gs.map((g) =>
        g.kind === kind ? { ...g, rows: orderedNames.map((n) => g.rows.find((r) => r.name === n)!) } : g,
      ),
    )
    api.post('/api/admin/types/reorder', { names: orderedNames }).then(() => {
      setSavedGroups((gs) => gs.map((g) => g.kind === kind ? { ...g, rows: orderedNames.map((n) => g.rows.find((r) => r.name === n)!) } : g))
    }).catch(async (e) => {
      notifyError(errText(e, t))
      await load({ quiet: true })
    }).finally(() => setOrdering(false))
  }

  const remove = async (name: string) => {
    await api.del(`/api/admin/types/${encodeURIComponent(name)}`)
    load({ quiet: true })
  }

  const save = async () => {
    setSaving(true)
    try {
      const rows = groups
        .flatMap((g) => g.rows)
        .map((r) => ({ name: r.name, label: r.label, kind: r.kind, summary: r.isSummary }))
      await api.post('/api/admin/types/save', { rows })
      message.success(t('common.saved'))
      setSavedGroups(groups)
      await load({ quiet: true })
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setSaving(false)
    }
  }

  const add = async () => {
    const v = await addForm.validateFields()
    await api.post('/api/admin/types/add', { ...v, summary: !!v.summary })
    setOpen(false)
    message.success(t('common.done'))
    load({ quiet: true })
  }

  const openAdd = () => {
    addForm.resetFields()
    setOpen(true)
  }

  // Re-apply the current subtype→大类 mapping to every stored report.
  const reclassify = async () => {
    setReclassifying(true)
    try {
      const r = await api.post<{ updated: number }>('/api/admin/types/recompute', {})
      message.success(t('types.reclassifyDone', { n: r.updated }))
      load({ quiet: true })
    } finally {
      setReclassifying(false)
    }
  }

  // Wipe this page's type config and re-seed the shipped first-run defaults.
  // Custom types are removed; stored report data is untouched.
  const restoreDefaults = async () => {
    setRestoring(true)
    try {
      const r = await api.post<{ restored: number }>('/api/admin/types/restore-defaults', {})
      message.success(t('types.restoreDefaultsDone', { n: r.restored }))
      load({ quiet: true })
    } finally {
      setRestoring(false)
    }
  }

  const removeSelected = async () => {
    await Promise.all(selected.map((name) => api.del(`/api/admin/types/${encodeURIComponent(name)}`)))
    setSelected([])
    message.success(t('common.done'))
    load({ quiet: true })
  }

  const kindOptions = kinds.map((k) => ({ value: k, label: k }))

  const columns: ColumnsType<TypeRow> = [
    { key: 'sort', width: 44, minWidth: 44, align: 'center' as const, render: () => <ConfigProvider componentDisabled={dirty || busy || !!search.trim()}><DragHandle label={t('common.reorder')} /></ConfigProvider> },
    {
      key: 'name',
      title: t('common.name'),
      dataIndex: 'name',
      width: 180,
      minWidth: 120,
      render: (n: string) => <Typography.Text strong>{n}</Typography.Text>,
    },
    {
      key: 'label',
      title: t('types.label'),
      dataIndex: 'label',
      width: 200,
      minWidth: 120,
      render: (_: any, r: TypeRow) => (
        <Input
          size="small"
          value={r.label}
          placeholder={r.name}
          onChange={(e) => update(r.name, { label: e.target.value })}
        />
      ),
    },
    {
      key: 'kind',
      title: t('types.kind'),
      dataIndex: 'kind',
      width: 150,
      minWidth: 110,
      render: (_: any, r: TypeRow) => (
        <AutoComplete
          size="small"
          value={r.kind}
          options={kindOptions}
          style={{ width: '100%' }}
          onChange={(v) => update(r.name, { kind: v })}
          filterOption={(input, opt) => String(opt?.value ?? '').toLowerCase().includes(input.toLowerCase())}
        />
      ),
    },
    {
      key: 'isSummary',
      title: t('types.summary'),
      dataIndex: 'isSummary',
      width: 80,
      minWidth: 64,
      align: 'center' as const,
      render: (_: any, r: TypeRow) => (
        <Checkbox checked={r.isSummary} onChange={(e) => update(r.name, { isSummary: e.target.checked })} />
      ),
    },
    {
      key: 'actions',
      title: '',
      width: 60,
      minWidth: 56,
      fixed: 'right',
      align: 'right' as const,
      render: (_: any, r: TypeRow) => (
        <Confirm title={t('common.deleteConfirm')} onConfirm={() => remove(r.name)} okText={t('types.deleteAction')}>
          <Button size="small" danger disabled={dirty || busy} icon={<DeleteOutlined />} aria-label={t('common.delete')} />
        </Confirm>
      ),
    },
  ]
  const view = useTableView('types', columns, ['sort', 'name', 'actions'], { sort: t('common.reorder') })

  const matchesSearch = (r: TypeRow) => `${r.name} ${r.label} ${r.kind}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase())

  return (
    // A plain flex column (not antd Space) so the sticky save bar's parent is a tall block it can
    // pin against — Space wraps each child in an item box only as tall as the bar itself.
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16, width: '100%' }}>
      {/* Everything below acts on the type configuration — including a Save that posts every row
          the page holds. None of it may render off the initial empty state. Only the FIRST load
          gates: a reload after saving keeps the page up and spins the tables instead. */}
      <LoadGate loading={loading && !loaded} error={loaded ? undefined : loadErr} onRetry={load}>
      <Space wrap>
        <Input.Search aria-label={t('manage.listSearch')} placeholder={t('manage.listSearch')} allowClear value={search} onChange={(e) => setSearch(e.target.value)} style={{ width: 280, maxWidth: '100%' }} />
        <Button type="primary" disabled={dirty || busy} icon={<PlusOutlined />} onClick={openAdd}>
          {t('common.add')}
        </Button>
        <Confirm title={t('types.reclassifyConfirm')} onConfirm={reclassify} okText={t('types.reclassifyAction')} danger={false}>
          <Button disabled={dirty || busy} icon={<ReloadOutlined />} loading={reclassifying}>
            {t('types.reclassify')}
          </Button>
        </Confirm>
        <Confirm title={t('types.restoreDefaultsConfirm')} onConfirm={restoreDefaults} okText={t('types.restoreDefaultsAction')} irreversible>
          <Button disabled={dirty || busy} icon={<RollbackOutlined />} loading={restoring}>
            {t('types.restoreDefaults')}
          </Button>
        </Confirm>
        {selected.length > 0 && (
          <Confirm title={t('common.deleteConfirm')} onConfirm={removeSelected} okText={t('types.deleteSelectedAction')}>
            <Button danger disabled={dirty || busy} icon={<DeleteOutlined />}>
              {t('common.deleteSelected')} ({selected.length})
            </Button>
          </Confirm>
        )}
      </Space>
      <Typography.Text type="secondary">{t('manage.typesSaveScope')}</Typography.Text>
      <ConfigProvider componentDisabled={busy}>
      {search.trim() && !groups.some((g) => g.rows.some(matchesSearch)) && <NoMatches onClear={() => setSearch('')} />}
      {groups.filter((g) => g.rows.some(matchesSearch)).map((g) => {
        const groupNames = g.rows.map((r) => r.name)
        return (
          <div key={g.kind}>
            <Space align="center" style={{ marginBottom: 8 }}>
              <Tag color={colors[g.kind] || 'default'} style={{ fontSize: 13 }}>
                {g.kind}
              </Tag>
              <KindColorPicker color={colors[g.kind] || 'default'} onChange={(color) => saveColor(g.kind, color)} />
            </Space>
            <SortableWrapper ids={groupNames} onReorder={(names) => reorderGroup(g.kind, names)}>
              <CardTable<TypeRow>
                rowKey="name"
                size="small"
                loading={loading}
                dataSource={g.rows.filter(matchesSearch)}
                pagination={false}
                className={view.className}
                tableLayout="fixed"
                scroll={{ x: view.scroll.x + 32 }}
                components={{ ...sortableTableComponents, ...view.components }}
                rowSelection={{
                  selectedRowKeys: selected.filter((n) => groupNames.includes(n)),
                  onChange: (keys) =>
                    setSelected((prev) => [
                      ...prev.filter((n) => !groupNames.includes(n)),
                      ...(keys as string[]),
                    ]),
                }}
                columns={view.columns}
              />
            </SortableWrapper>
          </div>
        )
      })}
      </ConfigProvider>
      <SettingsSaveBar dirty={dirty} saving={busy} onSave={save} onDiscard={() => setGroups(savedGroups)} />
      </LoadGate>

      <Modal
        open={open}
        title={t('common.add')}
        onOk={add}
        onCancel={() => setOpen(false)}
        okText={t('common.add')}
        cancelText={t('common.cancel')}
        destroyOnHidden
      >
        <Form form={addForm} layout="vertical">
          <Form.Item name="name" label={t('types.addName')} rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="kind" label={t('types.kind')}>
            <AutoComplete
              options={kindOptions}
              allowClear
              filterOption={(input, opt) => String(opt?.value ?? '').toLowerCase().includes(input.toLowerCase())}
            />
          </Form.Item>
          <Form.Item name="label" label={t('types.label')}>
            <Input />
          </Form.Item>
          <Form.Item name="summary" valuePropName="checked">
            <Checkbox>{t('types.summary')}</Checkbox>
          </Form.Item>
        </Form>
      </Modal>
    </div>
  )
}
