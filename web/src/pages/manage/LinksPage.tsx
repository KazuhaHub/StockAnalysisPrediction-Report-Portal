import { useEffect, useMemo, useState } from 'react'
import { App, Button, Checkbox, Empty, Form, Input, Modal, Radio, Select, Space, Switch, Tag, Tooltip, Typography, theme } from 'antd'
import { DeleteOutlined, EditOutlined, FolderAddOutlined, FolderOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Confirm from '../../components/Confirm'
import { DndContext, closestCenter, type DragEndEvent } from '@dnd-kit/core'
import { restrictToParentElement, restrictToVerticalAxis } from '@dnd-kit/modifiers'
import { SortableContext, arrayMove, verticalListSortingStrategy } from '@dnd-kit/sortable'
import { api, errText } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { useAuth } from '../../auth'
import type { AppLayoutEntry, AppLayoutResp, BatchTarget, ChatTarget, LinkGroup, LinkGroupMode, LinkItem } from '../../api/types'
import { difyModeKind } from '../../lib/batchUi'
import { DragHandle, SortableItem, useSortableSensors } from './dnd'
import { EntryIcon, LINK_ICON_OPTIONS, linkIconComponent } from '../../components/linkIcons'
import LoadGate from '../../components/LoadGate'
import { APP_SHORTCUTS, PLATFORM_PIN_PREFIX, builtinAppOptions, linkDisplayLabel, shortcutOfUrl, shortcutUrl, type ShortcutKey } from '../../lib/shortcuts'
import { platformPinOptions } from '../../lib/appPins'
import { parseAppDisplay, type AppDisplayView } from '../../lib/appDisplayV2'
import { usePrefs } from '../../prefs'
import StatusTag from '../../components/StatusTag'
import { BUILTIN_PIN_PREFIX } from '../../lib/builtinApps'
import useFormDraft from './useFormDraft'
import { notifyError } from '../../lib/notify'

const iconSelectOptions = LINK_ICON_OPTIONS.map(({ value }) => {
  const Icon = linkIconComponent(value)
  return { value, label: <Space size={8}><Icon />{value}</Space> }
})

// One row in the admin's single drag list: either a group header or an entry button.
type Row = { key: string; type: 'group'; group: LinkGroup } | { key: string; type: 'link'; link: LinkItem }

export default function LinksPage() {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure()
  const { message } = App.useApp()
  const { token } = theme.useToken()
  const { can } = useAuth()
  const canRun = can('run_batch')
  const [links, setLinks] = useState<LinkItem[]>([])
  const [groups, setGroups] = useState<LinkGroup[]>([])
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [editing, setEditing] = useState<LinkItem | null>(null)
  const [open, setOpen] = useState(false)
  const [form] = Form.useForm()
  const [groupEditing, setGroupEditing] = useState<LinkGroup | null>(null)
  const [groupOpen, setGroupOpen] = useState(false)
  const [groupForm] = Form.useForm()
  const [saving, setSaving] = useState(false)
  const [groupSaving, setGroupSaving] = useState(false)
  const draft = useFormDraft(form, open, saving, () => setOpen(false))
  const groupDraft = useFormDraft(groupForm, groupOpen, groupSaving, () => setGroupOpen(false))
  const [batchTargets, setBatchTargets] = useState<BatchTarget[]>([])
  const [chatTargets, setChatTargets] = useState<ChatTarget[]>([])
  // The administrator's layout, once read: null until then, so a pin is not called uninstalled while it loads.
  const [layoutApps, setLayoutApps] = useState<AppLayoutEntry[] | null>(null)
  // Whether the layout has answered (a failure too): the names of the entries pinned to apps come from it.
  const [layoutAnswered, setLayoutAnswered] = useState(false)
  const { lang } = usePrefs()
  const platformOptions = useMemo(() => platformPinOptions(layoutApps ?? [], lang), [layoutApps, lang])
  // What a blank entry pinned to a platform app shows: its display name.
  const platformNames = useMemo(() => Object.fromEntries(platformOptions.map((o) => [o.value, o.label])), [platformOptions])
  // The installed apps' own icons, by pin key: an entry pinned to one with no icon chosen shows its icon.
  const platformDisplays = useMemo(() => {
    const out: Record<string, AppDisplayView> = {}
    for (const e of layoutApps ?? []) {
      const display = e.kind === 'platform' && e.installation_id && e.display != null ? parseAppDisplay(e.display) : null
      if (display) out[PLATFORM_PIN_PREFIX + e.installation_id] = display
    }
    return out
  }, [layoutApps])
  const pinsApp = links.some((l) => !!shortcutOfUrl(l.url)?.param?.startsWith(PLATFORM_PIN_PREFIX))
  // Same sensors as SortableWrapper, from the same place: this page has its own DndContext (see the
  // comment at the list below), and a second hand-rolled sensor list is how the two quietly diverge.
  const sensors = useSortableSensors()

  const load = (opts?: LoadOpts) => {
    setLoading(true)
    setLoadErr('')
    return api
      .get<{ links: LinkItem[]; groups: LinkGroup[] }>('/api/admin/links')
      .then((r) => {
        setLinks(r.links || [])
        setGroups(r.groups || [])
        setLoaded(true)
      })
      // The `!loading` guard below covered the wait but not the failure: `finally` alone dropped
      // the rejection and settled the page on "No entry buttons yet", which is what a genuinely
      // empty home page looks like.
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [retryKey])

  useEffect(() => {
    // The administrator's layout, not the reader listing: closing an app for the administrator's own OU
    // must not remove it from the entry-button picker.
    api
      .get<AppLayoutResp>('/api/admin/apps/layout')
      .then((r) => { setLayoutApps(r.apps || []); setLayoutAnswered(true) })
      .catch(() => setLayoutAnswered(true))
    if (canRun) {
      api.get<{ targets: BatchTarget[] }>('/api/admin/batch/targets').then((r) => setBatchTargets(r.targets || [])).catch(() => {})
      api.get<{ targets: ChatTarget[] }>('/api/chat/targets').then((r) => setChatTargets(r.targets || [])).catch(() => {})
    }
  }, [canRun])

  const targetOptionsFor = (key?: string): { value: string; label: string }[] => {
    if (key === 'run-analysis') return batchTargets.filter((tg) => difyModeKind(tg.mode) !== 'agent').map((tg) => ({ value: String(tg.id), label: tg.name }))
    if (key === 'chat') return chatTargets.map((tg) => ({ value: String(tg.id), label: tg.name }))
    // Built-in features first, then the platform installations (the retired v1 apps are not offered).
    if (key === 'apps') return [...builtinAppOptions((k) => t(k)), ...platformOptions]
    return []
  }

  const modeOptions: { value: LinkGroupMode; label: string }[] = [
    { value: 'row', label: t('links.mode.row') },
    { value: 'expand', label: t('links.mode.expand') },
    { value: 'popover', label: t('links.mode.popover') },
    { value: 'modal', label: t('links.mode.modal') },
  ]

  // The flat display list: ungrouped links first (top level), then each group header
  // followed by its own links. A link's group is whichever header sits above it.
  const rows = useMemo<Row[]>(() => {
    const linksIn = (gid: number) => links.filter((l) => (l.groupId || 0) === gid).sort((a, b) => a.ord - b.ord)
    const out: Row[] = []
    for (const l of linksIn(0)) out.push({ key: 'l:' + l.id, type: 'link', link: l })
    for (const g of [...groups].sort((a, b) => a.ord - b.ord)) {
      out.push({ key: 'g:' + g.id, type: 'group', group: g })
      for (const l of linksIn(g.id)) out.push({ key: 'l:' + l.id, type: 'link', link: l })
    }
    return out
  }, [links, groups])
  const ids = rows.map((r) => r.key)

  // Persist the whole layout after a drag: the backend re-derives each link's group + order
  // and each group's order from the item sequence.
  //
  // A rejection reloads rather than being swallowed. The optimistic order is already on screen by
  // the time this runs, so a discarded error left the admin looking at an arrangement the server
  // never took — and on THIS page that is not cosmetic: the same payload carries each button's
  // group membership, so a failed save means buttons are not where the screen says they are.
  const persistLayout = (orderedIds: string[]) =>
    api
      .post('/api/admin/links/layout', {
        items: orderedIds.map((k) => ({ kind: k.startsWith('g:') ? 'group' : 'link', id: Number(k.slice(2)) })),
      })
      .catch((e) => {
        notifyError(errText(e, t))
        load({ quiet: true })
      })

  // Optimistically rebuild links (group + order) and groups (order) from a new sequence.
  const applyOrder = (orderedIds: string[]) => {
    const linkById = new Map(links.map((l) => [l.id, l]))
    const groupById = new Map(groups.map((g) => [g.id, g]))
    let current = 0
    const nextLinks: LinkItem[] = []
    const groupOrder: number[] = []
    orderedIds.forEach((key) => {
      const id = Number(key.slice(2))
      if (key.startsWith('g:')) {
        current = id
        groupOrder.push(id)
      } else {
        const l = linkById.get(id)
        if (l) nextLinks.push({ ...l, groupId: current, ord: nextLinks.length })
      }
    })
    setLinks(nextLinks)
    setGroups(groupOrder.map((id, i) => ({ ...(groupById.get(id) as LinkGroup), ord: i })))
  }

  const onDragEnd = ({ active, over }: DragEndEvent) => {
    if (!over || active.id === over.id) return
    const from = ids.indexOf(String(active.id))
    const to = ids.indexOf(String(over.id))
    if (from === -1 || to === -1) return
    let next = arrayMove(ids, from, to)
    // Moving a group header carries its links: pull them out and reinsert right after the
    // header, so the whole group travels as a block (links alone drag normally).
    if (String(active.id).startsWith('g:')) {
      const gid = Number(String(active.id).slice(2))
      const childKeys = links.filter((l) => (l.groupId || 0) === gid).map((l) => 'l:' + l.id)
      next = next.filter((k) => !childKeys.includes(k))
      const at = next.indexOf(String(active.id))
      next.splice(at + 1, 0, ...childKeys)
    }
    applyOrder(next)
    persistLayout(next)
  }

  // Groups are edited through the same button→modal flow as links (no more always-live inline
  // fields): "add group" opens a blank modal, the pencil on a group row opens it pre-filled.
  const openGroupAdd = () => {
    setGroupEditing(null)
    groupForm.resetFields()
    groupForm.setFieldsValue({ mode: 'expand', showLabel: true, icon: undefined })
    setGroupOpen(true)
  }
  const openGroupEdit = (g: LinkGroup) => {
    setGroupEditing(g)
    groupForm.setFieldsValue({ name: g.name, mode: g.mode, showLabel: g.showLabel, icon: g.icon || undefined })
    setGroupOpen(true)
  }
  const submitGroup = async () => {
    const v = await groupForm.validateFields()
    setGroupSaving(true)
    try {
    // Preserve the visibility toggle across an edit (the modal doesn't expose it).
    const payload = { name: (v.name || '').trim(), mode: v.mode, showLabel: !!v.showLabel, icon: v.icon || '', visible: groupEditing ? groupEditing.visible !== false : true }
    if (groupEditing) await api.put(`/api/admin/link-groups/${groupEditing.id}`, payload)
    else await api.post('/api/admin/link-groups', payload)
    setGroupOpen(false)
    message.success(t('common.saved'))
    await load({ quiet: true })
    } catch (e) { notifyError(errText(e, t)) } finally { setGroupSaving(false) }
  }
  const deleteGroup = async (id: number) => {
    await api.del(`/api/admin/link-groups/${id}`)
    load({ quiet: true })
  }
  // Home-page show/hide toggle. Reuses the edit endpoint with the group's current fields so it
  // reads as an inline binary toggle (auto-saves + toasts, per the console save conventions).
  const toggleGroupVisible = async (g: LinkGroup, visible: boolean) => {
    await api.put(`/api/admin/link-groups/${g.id}`, { name: g.name, mode: g.mode, showLabel: g.showLabel, icon: g.icon || '', visible })
    message.success(visible ? t('links.shown') : t('links.hidden'))
    load({ quiet: true })
  }

  const openAdd = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({ kind: 'url', newTab: true })
    setOpen(true)
  }
  const openEdit = (l: LinkItem) => {
    setEditing(l)
    const res = shortcutOfUrl(l.url)
    form.setFieldsValue({
      label: l.label,
      icon: l.icon,
      kind: res ? 'shortcut' : 'url',
      shortcut: res?.shortcut.key,
      shortcutTarget: res?.param,
      url: res ? '' : l.url,
      newTab: l.newTab !== false,
    })
    setOpen(true)
  }
  const submit = async () => {
    const v = await form.validateFields()
    setSaving(true)
    try {
    // Preserve the visibility toggle across an edit (the modal doesn't expose it).
    const visible = editing ? editing.visible !== false : true
    const payload =
      v.kind === 'shortcut'
        ? { label: v.label, url: shortcutUrl(v.shortcut, v.shortcutTarget), icon: v.icon, newTab: false, visible }
        : { label: v.label, url: v.url, icon: v.icon, newTab: v.newTab, visible }
    if (editing) await api.put(`/api/admin/links/${editing.id}`, payload)
    else await api.post('/api/admin/links', payload)
    setOpen(false)
    message.success(t('common.saved'))
    await load({ quiet: true })
    } catch (e) { notifyError(errText(e, t)) } finally { setSaving(false) }
  }
  const onValuesChange = (changed: Record<string, unknown>) => {
    // Changing the shortcut type invalidates any pinned target (its options come from the old type) —
    // clear it so a stale value can't be saved (e.g. an apps `builtin:recurring` left on run-analysis
    // would serialize to a malformed pin).
    if ('shortcut' in changed) form.setFieldValue('shortcutTarget', undefined)
    // Picking a Dify target pre-fills its name, since that name is admin data with no translation
    // anyway. An app is left blank so the button follows the reader's language: a built-in app by its
    // i18n key, a platform app by the per-language names in its signed display.
    const target = changed.shortcutTarget
    if (typeof target === 'string' && target && !target.startsWith(BUILTIN_PIN_PREFIX) && !target.startsWith(PLATFORM_PIN_PREFIX) && !form.getFieldValue('label')) {
      const name = targetOptionsFor(form.getFieldValue('shortcut')).find((o) => o.value === changed.shortcutTarget)?.label
      if (name) form.setFieldValue('label', name)
    }
  }
  const remove = async (id: number) => {
    await api.del(`/api/admin/links/${id}`)
    load({ quiet: true })
  }
  // Home-page show/hide toggle (see toggleGroupVisible) — reuses the edit endpoint with the entry's
  // current fields so a flip is a self-contained auto-save.
  const toggleLinkVisible = async (l: LinkItem, visible: boolean) => {
    await api.put(`/api/admin/links/${l.id}`, { label: l.label, url: l.url, icon: l.icon, newTab: l.newTab !== false, visible })
    message.success(visible ? t('links.shown') : t('links.hidden'))
    load({ quiet: true })
  }

  // A link's URL rendered as a link or a shortcut tag.
  const urlDisplay = (u: string) => {
    const res = shortcutOfUrl(u)
    if (!res)
      return (
        <a href={u} target="_blank" rel="noreferrer">
          {u}
        </a>
      )
    // A pin to a platform installation that the layout no longer lists was uninstalled: say so, so it can be cleaned up.
    const gone = !!layoutApps && res.shortcut.key === 'apps' && !!res.param?.startsWith(PLATFORM_PIN_PREFIX) && !platformNames[res.param]
    const suffix = res.param && !gone ? ` · ${targetOptionsFor(res.shortcut.key).find((o) => o.value === res.param)?.label ?? '#' + res.param}` : ''
    return (
      <Space size={6} wrap>
        <Tag color="blue" style={{ marginInlineEnd: 0 }}>
          {t('links.shortcutTag', { name: t(res.shortcut.labelKey) })}
          {suffix}
        </Tag>
        {gone && <StatusTag tone="warning">{t('links.appUninstalled')}</StatusTag>}
      </Space>
    )
  }

  const groupHeader = (g: LinkGroup) => {
    const GroupIcon = g.icon ? linkIconComponent(g.icon) : FolderOutlined
    const modeLabel = modeOptions.find((m) => m.value === g.mode)?.label ?? g.mode
    return (
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: 8,
          flexWrap: 'wrap',
          padding: '8px 10px',
          borderRadius: token.borderRadius,
          background: token.colorFillSecondary,
          border: `1px solid ${token.colorBorderSecondary}`,
          opacity: g.visible === false ? 0.55 : 1, // dim a hidden group so its state reads at a glance
        }}
      >
        <DragHandle label={t('common.reorder')} />
        <GroupIcon style={{ color: token.colorTextTertiary }} />
        <Typography.Text strong={!!g.name} type={g.name ? undefined : 'secondary'}>
          {g.name || t('links.unnamedGroup')}
        </Typography.Text>
        <Tag>{modeLabel}</Tag>
        {g.showLabel && (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t('links.showName')}
          </Typography.Text>
        )}
        <div style={{ flex: 1 }} />
        <Tooltip title={t('links.showOnHome')}>
          <Switch size="small" checked={g.visible !== false} onChange={(v) => toggleGroupVisible(g, v)} />
        </Tooltip>
        <Button size="small" icon={<EditOutlined />} onClick={() => openGroupEdit(g)} aria-label={t('common.edit')} />
        <Confirm title={t('links.deleteGroupConfirm')} onConfirm={() => deleteGroup(g.id)} okText={t('links.deleteGroupAction')}>
          <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
        </Confirm>
      </div>
    )
  }

  const linkRow = (l: LinkItem) => {
    const grouped = !!(l.groupId && l.groupId > 0)
    return (
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          // Wraps on a narrow screen rather than pushing the actions past the edge.
          flexWrap: 'wrap',
          gap: 10,
          padding: '6px 10px',
          paddingInlineStart: grouped ? 30 : 10, // indent grouped links to show nesting
          borderRadius: token.borderRadius,
          border: `1px solid ${token.colorBorderSecondary}`,
          background: token.colorBgContainer,
          opacity: l.visible === false ? 0.55 : 1, // dim a hidden entry so its state reads at a glance
        }}
      >
        <DragHandle label={t('common.reorder')} />
        <EntryIcon icon={l.icon} url={l.url} displays={platformDisplays} />
        <Typography.Text style={{ minWidth: 0, flex: '0 1 auto' }} ellipsis>
          {linkDisplayLabel(l, t, platformNames)}
        </Typography.Text>
        {!l.label.trim() && <Tag style={{ flexShrink: 0 }}>{t('links.labelAuto')}</Tag>}
        <span style={{ flex: '1 1 120px', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{urlDisplay(l.url)}</span>
        {l.newTab === false ? null : (
          <Typography.Text type="secondary" style={{ fontSize: 12, flexShrink: 0 }}>
            {t('links.newTab')}
          </Typography.Text>
        )}
        <Tooltip title={t('links.showOnHome')}>
          <Switch size="small" checked={l.visible !== false} onChange={(v) => toggleLinkVisible(l, v)} />
        </Tooltip>
        <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(l)} aria-label={t('common.edit')} />
        <Confirm title={t('common.deleteConfirm')} onConfirm={() => remove(l.id)} okText={t('links.deleteAction')}>
          <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
        </Confirm>
      </div>
    )
  }

  return (
    <Space orientation="vertical" size={16} style={{ width: '100%' }}>
      <Space style={{ justifyContent: 'space-between', width: '100%' }} wrap>
        <Typography.Text type="secondary">{t('links.hint')}</Typography.Text>
        <Space>
          <Button icon={<FolderAddOutlined />} onClick={openGroupAdd}>
            {t('links.addGroup')}
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={openAdd}>
            {t('common.add')}
          </Button>
        </Space>
      </Space>

      <LoadGate loading={(loading && !loaded) || (loaded && pinsApp && !layoutAnswered)} error={loaded ? undefined : loadErr} onRetry={load} minHeight={200} title={t('common.loadFailedContent')}>
      {!loading && rows.length === 0 ? (
        <Empty description={t('links.empty')} />
      ) : (
        // Not SortableWrapper: dragging a group header has to carry its links with it, which needs
        // the ACTIVE id and not just the reordered sequence the shared wrapper hands back. The one
        // thing that must stay true either way is below — every SortableItem shares the single flex
        // container, because restrictToParentElement clamps the drag to the dragged node's parent
        // and a per-item wrapper would pin every row in place. See dnd.tsx.
        <DndContext sensors={sensors} collisionDetection={closestCenter} modifiers={[restrictToVerticalAxis, restrictToParentElement]} onDragEnd={onDragEnd}>
          <SortableContext items={ids} strategy={verticalListSortingStrategy}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {rows.map((row) => (
                <SortableItem key={row.key} id={row.key}>
                  {row.type === 'group' ? groupHeader(row.group) : linkRow(row.link)}
                </SortableItem>
              ))}
            </div>
          </SortableContext>
        </DndContext>
      )}
      </LoadGate>

      <Modal
        open={groupOpen}
        title={groupEditing ? t('links.editGroup') : t('links.addGroup')}
        onOk={submitGroup}
        onCancel={groupDraft.close}
        confirmLoading={groupSaving}
        closable={!groupSaving}
        maskClosable={!groupSaving}
        cancelButtonProps={{ disabled: groupSaving }}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        destroyOnHidden
      >
        <Form form={groupForm} disabled={groupSaving} layout="vertical">
          <Form.Item name="name" label={t('links.groupName')}>
            <Input placeholder={t('links.groupNamePlaceholder')} />
          </Form.Item>
          <Form.Item name="mode" label={t('links.groupMode')} initialValue="expand">
            <Select<LinkGroupMode> options={modeOptions} />
          </Form.Item>
          <Form.Item name="icon" label={t('links.icon')}>
            <Select allowClear showSearch placeholder={t('links.iconPlaceholder')} options={iconSelectOptions} optionFilterProp="value" />
          </Form.Item>
          <Form.Item name="showLabel" valuePropName="checked" initialValue>
            <Checkbox>{t('links.showName')}</Checkbox>
          </Form.Item>
        </Form>
      </Modal>

      <Modal open={open} title={editing ? t('common.edit') : t('common.add')} onOk={submit} onCancel={draft.close} confirmLoading={saving} closable={!saving} maskClosable={!saving} cancelButtonProps={{ disabled: saving }} okText={t('common.save')} cancelText={t('common.cancel')} destroyOnHidden>
        <Form form={form} disabled={saving} layout="vertical" onValuesChange={onValuesChange}>
          {/* A shortcut's text is optional: left blank, the home page names it in the reader's
              language (linkDisplayLabel). A plain link has no such name, so it stays required. */}
          <Form.Item noStyle shouldUpdate={(a, b) => a.kind !== b.kind || a.shortcut !== b.shortcut || a.shortcutTarget !== b.shortcutTarget}>
            {({ getFieldValue }) => {
              const isShortcut = getFieldValue('kind') === 'shortcut'
              const key = getFieldValue('shortcut') as ShortcutKey | undefined
              const auto = isShortcut && key ? linkDisplayLabel({ label: '', url: shortcutUrl(key, getFieldValue('shortcutTarget')) }, t, platformNames) : ''
              return (
                <Form.Item name="label" label={t('links.label')} rules={[{ required: !isShortcut }]} extra={isShortcut ? t('links.labelAutoHint') : undefined}>
                  <Input placeholder={auto} />
                </Form.Item>
              )
            }}
          </Form.Item>
          <Form.Item name="kind" label={t('links.type')} initialValue="url">
            <Radio.Group optionType="button" buttonStyle="solid">
              <Radio.Button value="url">{t('links.typeUrl')}</Radio.Button>
              <Radio.Button value="shortcut">{t('links.typeShortcut')}</Radio.Button>
            </Radio.Group>
          </Form.Item>
          <Form.Item noStyle shouldUpdate={(a, b) => a.kind !== b.kind || a.shortcut !== b.shortcut}>
            {({ getFieldValue }) => {
              if (getFieldValue('kind') !== 'shortcut') {
                return (
                  <Form.Item name="url" label={t('links.url')} rules={[{ required: true }]}>
                    <Input placeholder="https://…" />
                  </Form.Item>
                )
              }
              const key = getFieldValue('shortcut') as string | undefined
              const sc = APP_SHORTCUTS.find((s) => s.key === key)
              return (
                <>
                  <Form.Item name="shortcut" label={t('links.shortcut')} rules={[{ required: true }]}>
                    <Select placeholder={t('links.shortcutPlaceholder')} options={APP_SHORTCUTS.map((s) => ({ value: s.key, label: t(s.labelKey) }))} />
                  </Form.Item>
                  {sc?.hasTarget && (
                    <Form.Item name="shortcutTarget" label={t('links.shortcutTarget')}>
                      <Select allowClear showSearch optionFilterProp="label" placeholder={t('links.shortcutTargetPlaceholder')} options={targetOptionsFor(key)} />
                    </Form.Item>
                  )}
                </>
              )
            }}
          </Form.Item>
          {/* Left empty, the icon is the default: a shortcut follows what it opens (the pinned app's own
              icon included), a plain link shows the link glyph. The placeholder shows which one. */}
          <Form.Item noStyle shouldUpdate={(a, b) => a.kind !== b.kind || a.shortcut !== b.shortcut || a.shortcutTarget !== b.shortcutTarget}>
            {({ getFieldValue }) => {
              const isShortcut = getFieldValue('kind') === 'shortcut'
              const key = getFieldValue('shortcut') as ShortcutKey | undefined
              // A shortcut with no action picked yet has nothing to follow: the text alone, no glyph to contradict it.
              const preview = isShortcut ? (key ? <EntryIcon url={shortcutUrl(key, getFieldValue('shortcutTarget'))} displays={platformDisplays} /> : null) : <EntryIcon url="" />
              return (
                <Form.Item name="icon" label={t('links.icon')}>
                  <Select
                    allowClear
                    showSearch
                    placeholder={
                      <Space size={8}>
                        {preview}
                        {isShortcut ? t('links.iconFollow') : t('links.iconDefaultLink')}
                      </Space>
                    }
                    options={iconSelectOptions}
                    optionFilterProp="value"
                  />
                </Form.Item>
              )
            }}
          </Form.Item>
          <Form.Item noStyle shouldUpdate={(a, b) => a.kind !== b.kind}>
            {({ getFieldValue }) =>
              getFieldValue('kind') === 'shortcut' ? null : (
                <Form.Item name="newTab" valuePropName="checked">
                  <Checkbox>{t('links.newTab')}</Checkbox>
                </Form.Item>
              )
            }
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  )
}
