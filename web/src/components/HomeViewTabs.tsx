import { useRef, useState } from 'react'
import { App, Button, Dropdown, Form, Input, Modal, Radio, Tabs, Tag, Tooltip, Typography, type MenuProps } from 'antd'
import { EllipsisOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { confirmAction } from './Confirm'
import Expand from './Expand'
import { BUILTIN_VIEW_ID, LIVE_DAYS, VIEW_NAME_MAX, type SavedView } from '../lib/homeViews'

// The saved views above the home view bar (ADR 0055 steps 2 and 3): the site's views, then the
// reader's own, as tabs; the open view's ⋯ menu; and the bar that appears once the view on screen
// differs from the one saved, with revert / save as / save.

export type ViewScope = 'shared' | 'mine'
export interface ViewTab extends SavedView {
  scope: ViewScope
}

export type ViewAction =
  | { kind: 'select'; id: string }
  | { kind: 'save' }
  | { kind: 'revert' }
  | { kind: 'saveAs'; name: string; scope: ViewScope }
  | { kind: 'rename'; id: string; name: string }
  | { kind: 'copy'; id: string }
  | { kind: 'delete'; id: string }
  | { kind: 'myDefault'; id: string | null }
  | { kind: 'siteDefault'; id: string }
  | { kind: 'share'; id: string }
  | { kind: 'unshare'; id: string }
  | { kind: 'liveDays'; days: number }

export interface HomeViewTabsProps {
  tabs: ViewTab[]
  current: string
  dirty: boolean
  admin: boolean
  siteDefault: string
  myDefault: string | null
  liveDays: number
  onAction: (a: ViewAction) => void
}

type Dialog = { kind: 'saveAs' } | { kind: 'rename'; tab: ViewTab } | null

export default function HomeViewTabs({ tabs, current, dirty, admin, siteDefault, myDefault, liveDays, onAction }: HomeViewTabsProps) {
  const { modal } = App.useApp()
  const { t } = useTranslation()
  const [dialog, setDialog] = useState<Dialog>(null)
  const [form] = Form.useForm<{ name: string; scope: ViewScope }>()
  const cur = tabs.find((x) => x.id === current) ?? tabs[0]
  const builtin = (v: ViewTab) => v.id === BUILTIN_VIEW_ID
  const isSiteDefault = (v: ViewTab) => v.id === (siteDefault || BUILTIN_VIEW_ID)
  // Readers may change a shared view on screen and keep the change only under a new name.
  const canWrite = (v: ViewTab) => !builtin(v) && (v.scope === 'mine' || admin)

  // One dialog, one action: the form is a real <form>, so Enter submits it, and a second submit
  // (a double click on OK, Enter while the first is validating) must not repeat the action.
  const submitted = useRef(false)
  const openDialog = (d: NonNullable<Dialog>) => {
    submitted.current = false
    form.setFieldsValue(d.kind === 'rename' ? { name: d.tab.name } : { name: t('homeView.views.copyName', { name: cur.name }).slice(0, VIEW_NAME_MAX), scope: 'mine' })
    setDialog(d)
  }
  const submit = async () => {
    // A refused name stays in the dialog with its message; nothing else to do.
    const values = await form.validateFields().catch(() => null)
    if (!values || submitted.current) return
    const { name, scope } = values
    submitted.current = true
    if (dialog?.kind === 'rename') onAction({ kind: 'rename', id: dialog.tab.id, name: name.trim() })
    else onAction({ kind: 'saveAs', name: name.trim(), scope: admin ? scope : 'mine' })
    setDialog(null)
  }
  const confirmDelete = (v: ViewTab) =>
    confirmAction(
      modal,
      {
        title: t('homeView.views.deleteTitle', { name: v.name }),
        description: v.scope === 'shared' ? t('homeView.views.deleteShared') : undefined,
        okText: t('homeView.views.deleteAction'),
        irreversible: true,
        onOk: () => onAction({ kind: 'delete', id: v.id }),
      },
      t,
    )

  const menu = (v: ViewTab): MenuProps => {
    const own = canWrite(v)
    const why = builtin(v) ? t('homeView.views.builtin') : own ? undefined : t('homeView.views.onlyAdmin')
    const extra = (text?: string) => (text ? <span className="rp-home-vmenu__extra">{text}</span> : undefined)
    const items: MenuProps['items'] = [
      { key: 'rename', label: t('homeView.views.rename'), disabled: !own, extra: extra(why) },
      { key: 'copy', label: t('homeView.views.copy') },
      { key: 'myDefault', label: v.id === myDefault ? t('homeView.views.unsetMyDefault') : t('homeView.views.setMyDefault') },
      {
        key: 'delete',
        label: t('homeView.views.delete'),
        danger: true,
        disabled: !own || isSiteDefault(v),
        extra: extra(why ?? (isSiteDefault(v) ? t('homeView.views.siteDefault') : undefined)),
        title: isSiteDefault(v) ? t('homeView.views.deleteSiteDefault') : undefined,
      },
    ]
    if (admin) {
      items.push({ type: 'divider' })
      items.push({
        type: 'group',
        label: t('homeView.views.adminGroup'),
        children: [
          ...(v.scope === 'shared'
            ? [
                { key: 'siteDefault', label: isSiteDefault(v) ? t('homeView.views.isSiteDefault') : t('homeView.views.setSiteDefault'), disabled: isSiteDefault(v) },
                ...(builtin(v) ? [] : [{ key: 'unshare', label: t('homeView.views.unshare'), disabled: isSiteDefault(v) }]),
              ]
            : [{ key: 'share', label: t('homeView.views.share') }]),
          {
            key: 'liveDays',
            label: t('homeView.views.liveDays'),
            children: LIVE_DAYS.map((d) => ({ key: `liveDays:${d}`, label: t('homeView.date.lastDays', { count: d }), disabled: d === liveDays })),
          },
        ],
      })
    }
    return {
      items,
      onClick: ({ key }) => {
        if (key === 'rename') openDialog({ kind: 'rename', tab: v })
        else if (key === 'copy') onAction({ kind: 'copy', id: v.id })
        else if (key === 'myDefault') onAction({ kind: 'myDefault', id: v.id === myDefault ? null : v.id })
        else if (key === 'delete') confirmDelete(v)
        else if (key === 'siteDefault') onAction({ kind: 'siteDefault', id: v.id })
        else if (key === 'share') onAction({ kind: 'share', id: v.id })
        else if (key === 'unshare') onAction({ kind: 'unshare', id: v.id })
        else if (key.startsWith('liveDays:')) onAction({ kind: 'liveDays', days: Number(key.slice(9)) })
      },
    }
  }

  const label = (v: ViewTab) => {
    const tag = isSiteDefault(v) ? t('homeView.views.siteDefault') : v.id === myDefault ? t('homeView.views.myDefault') : ''
    return (
      <span className="rp-home-vtab">
        <span className="rp-home-vtab__name">{v.name}</span>
        {tag && <Tag color="blue" className="rp-home-vtab__tag">{tag}</Tag>}
        {v.id === current && (
          <Dropdown menu={menu(v)} trigger={['click']} placement="bottomLeft">
            <Button
              type="text"
              size="small"
              className="rp-home-vtab__more"
              icon={<EllipsisOutlined />}
              aria-label={`${t('homeView.views.more')}: ${v.name}`}
              onClick={(e) => e.stopPropagation()}
            />
          </Dropdown>
        )}
      </span>
    )
  }
  const group = (scope: ViewScope) => tabs.filter((x) => x.scope === scope)
  const items = [
    { key: '__shared', label: <span className="rp-home-vgroup">{t('homeView.views.shared')}</span>, disabled: true },
    ...group('shared').map((v) => ({ key: v.id, label: label(v) })),
    ...(group('mine').length
      ? [{ key: '__mine', label: <span className="rp-home-vgroup rp-home-vgroup--sep">{t('homeView.views.mine')}</span>, disabled: true }, ...group('mine').map((v) => ({ key: v.id, label: label(v) }))]
      : []),
  ]
  const saveBlocked = builtin(cur) ? t('homeView.views.builtinFixed') : canWrite(cur) ? '' : t('homeView.views.adminOnly')

  return (
    <div className="rp-home-views">
      <Tabs
        className="rp-home-vtabs"
        size="small"
        activeKey={cur.id}
        items={items}
        onChange={(id) => onAction({ kind: 'select', id })}
        aria-label={t('homeView.views.label')}
      />
      <Expand open={dirty}>
        <div className="rp-home-dirty__in" role="status">
          <span className="rp-home-dirty__dot" />
          <span>{t('homeView.views.dirty')}</span>
          <span className="rp-home-viewbar__spacer" />
          <Button size="small" onClick={() => onAction({ kind: 'revert' })}>{t('homeView.views.revert')}</Button>
          <Button size="small" onClick={() => openDialog({ kind: 'saveAs' })}>{t('homeView.views.saveAs')}</Button>
          <Tooltip title={saveBlocked}>
            <Button size="small" type="primary" disabled={!!saveBlocked} onClick={() => onAction({ kind: 'save' })}>
              {t('homeView.views.save')}
            </Button>
          </Tooltip>
        </div>
      </Expand>
      <Modal
        open={!!dialog}
        title={dialog?.kind === 'rename' ? t('homeView.views.renameTitle') : t('homeView.views.saveAs')}
        okText={dialog?.kind === 'rename' ? t('common.ok') : t('homeView.views.save')}
        cancelText={t('common.cancel')}
        onOk={submit}
        onCancel={() => setDialog(null)}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" preserve={false} onFinish={submit}>
          <Form.Item
            name="name"
            label={t('homeView.views.nameLabel')}
            rules={[{ required: true, whitespace: true, message: t('homeView.views.nameLabel') }, { max: VIEW_NAME_MAX }]}
          >
            <Input maxLength={VIEW_NAME_MAX} autoFocus />
          </Form.Item>
          {dialog?.kind === 'saveAs' &&
            (admin ? (
              <Form.Item name="scope" initialValue="mine">
                <Radio.Group
                  optionType="button"
                  options={[
                    { value: 'mine', label: t('homeView.views.scopeMine') },
                    { value: 'shared', label: t('homeView.views.scopeShared') },
                  ]}
                />
              </Form.Item>
            ) : (
              <Typography.Text type="secondary">{t('homeView.views.mineHint')}</Typography.Text>
            ))}
        </Form>
      </Modal>
    </div>
  )
}
