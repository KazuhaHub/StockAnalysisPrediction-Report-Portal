import { useRef, useState } from 'react'
import { App, Button, Dropdown, Form, Input, Modal, Radio, Tag, Tooltip, Typography, type MenuProps } from 'antd'
import { CheckOutlined, DownOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { confirmAction } from './Confirm'
import { BUILTIN_VIEW_ID, LIVE_DAYS, VIEW_NAME_MAX, type SavedView } from '../lib/homeViews'

// The saved views (ADR 0055 steps 2 and 3): one dropdown at the start of the home toolbar. The button
// names the view on screen and carries a dot once it differs from the one saved; revert and save sit
// beside it only then. Its menu lists the site's views and the reader's own, the defaults tagged there
// and nowhere on the bar, then save / save as / revert and what can be done with the open view.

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

export interface HomeViewPickerProps {
  tabs: ViewTab[]
  current: string
  dirty: boolean
  admin: boolean
  siteDefault: string
  myDefault: string | null
  liveDays: number
  onAction: (a: ViewAction) => void
  /** On a phone the button alone: revert and save stay in its menu. */
  compact?: boolean
}

type Dialog = { kind: 'saveAs' } | { kind: 'rename'; tab: ViewTab } | null

export default function HomeViewPicker({ tabs, current, dirty, admin, siteDefault, myDefault, liveDays, onAction, compact }: HomeViewPickerProps) {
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

  const actions = (v: ViewTab): NonNullable<MenuProps['items']> => {
    const own = canWrite(v)
    const why = builtin(v) ? t('homeView.views.builtin') : own ? undefined : t('homeView.views.onlyAdmin')
    const extra = (text?: string) => (text ? <span className="rp-home-vmenu__extra">{text}</span> : undefined)
    const items: NonNullable<MenuProps['items']> = [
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
        key: 'g:admin',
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
    return items
  }

  const saveBlocked = builtin(cur) ? t('homeView.views.builtinFixed') : canWrite(cur) ? '' : t('homeView.views.adminOnly')
  const tag = (v: ViewTab) => (isSiteDefault(v) ? t('homeView.views.siteDefault') : v.id === myDefault ? t('homeView.views.myDefault') : '')
  const viewItem = (v: ViewTab) => ({
    key: `v:${v.id}`,
    icon: <CheckOutlined className={v.id === cur.id ? 'rp-home-vpick__check' : 'rp-home-vpick__check rp-home-vpick__check--off'} />,
    label: (
      <span className="rp-home-vpick__item">
        <span className="rp-home-vpick__name">{v.name}</span>
        {tag(v) && <Tag color="blue" className="rp-home-vpick__tag">{tag(v)}</Tag>}
      </span>
    ),
  })
  const group = (scope: ViewScope) => tabs.filter((x) => x.scope === scope)
  const mine = group('mine')
  const items: NonNullable<MenuProps['items']> = [
    { type: 'group', key: 'g:shared', label: t('homeView.views.shared'), children: group('shared').map(viewItem) },
    ...(mine.length ? [{ type: 'group' as const, key: 'g:mine', label: t('homeView.views.mine'), children: mine.map(viewItem) }] : []),
    { type: 'divider' },
    {
      key: 'save',
      label: t('homeView.views.save'),
      title: saveBlocked || undefined,
      disabled: !dirty || !!saveBlocked,
      extra: saveBlocked ? <span className="rp-home-vmenu__extra">{builtin(cur) ? t('homeView.views.builtin') : t('homeView.views.onlyAdmin')}</span> : undefined,
    },
    { key: 'saveAs', label: t('homeView.views.saveAs') },
    { key: 'revert', label: t('homeView.views.revert'), disabled: !dirty },
    { type: 'divider' },
    ...actions(cur),
  ]
  const onMenu: MenuProps['onClick'] = ({ key }) => {
    const v = cur
    if (key.startsWith('v:')) onAction({ kind: 'select', id: key.slice(2) })
    else if (key === 'save') onAction({ kind: 'save' })
    else if (key === 'saveAs') openDialog({ kind: 'saveAs' })
    else if (key === 'revert') onAction({ kind: 'revert' })
    else if (key === 'rename') openDialog({ kind: 'rename', tab: v })
    else if (key === 'copy') onAction({ kind: 'copy', id: v.id })
    else if (key === 'myDefault') onAction({ kind: 'myDefault', id: v.id === myDefault ? null : v.id })
    else if (key === 'delete') confirmDelete(v)
    else if (key === 'siteDefault') onAction({ kind: 'siteDefault', id: v.id })
    else if (key === 'share') onAction({ kind: 'share', id: v.id })
    else if (key === 'unshare') onAction({ kind: 'unshare', id: v.id })
    else if (key.startsWith('liveDays:')) onAction({ kind: 'liveDays', days: Number(key.slice(9)) })
  }
  const name = dirty ? `${t('homeView.views.label')}: ${cur.name}, ${t('homeView.views.dirty')}` : `${t('homeView.views.label')}: ${cur.name}`

  return (
    <span className="rp-home-vpick">
      {/* The open view is the menu's selected item, so assistive technology announces it. */}
      <Dropdown menu={{ items, onClick: onMenu, selectable: true, selectedKeys: [`v:${cur.id}`] }} trigger={['click']} placement="bottomLeft">
        <Button className="rp-home-vpick__btn" aria-label={name} title={dirty ? t('homeView.views.dirty') : undefined}>
          <span className="rp-home-vpick__label">{cur.name}</span>
          {dirty && <span className="rp-home-vpick__dot" aria-hidden />}
          <DownOutlined className="rp-home-caret" />
        </Button>
      </Dropdown>
      {dirty && !compact && (
        <>
          <Button onClick={() => onAction({ kind: 'revert' })}>{t('homeView.views.revert')}</Button>
          {saveBlocked ? (
            // Why there is no "save" here: the built-in view, or a shared one for a reader.
            <Tooltip title={saveBlocked}>
              <Button type="primary" ghost onClick={() => openDialog({ kind: 'saveAs' })}>{t('homeView.views.saveAs')}</Button>
            </Tooltip>
          ) : (
            <Button type="primary" onClick={() => onAction({ kind: 'save' })}>{t('homeView.views.save')}</Button>
          )}
        </>
      )}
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
    </span>
  )
}
