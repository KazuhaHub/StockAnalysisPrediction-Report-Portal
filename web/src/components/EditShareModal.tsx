import { useId, useState, type ReactNode } from 'react'
import { App, Button, Modal, Radio, Select, Space, Input, Typography } from 'antd'
import { ReloadOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { NO_LIMIT, type ShareEditBody } from '../api/shares'
import { defaultLifetime, generatePasscode, lifetimePresets, passcodeTrimmed, passcodeValid, PASSCODE_MAX_BYTES, PASSCODE_MIN_BYTES } from '../lib/shares'
import { shareErrText } from '../lib/shareErrors'
import { notifyError } from '../lib/notify'
import type { Translate } from '../lib/translate'

// The one edit dialog for a link (ADR 0049): lifetime and passcode for a live link, the lifetime alone
// to extend an expired one. A lifetime counts from now, never from the old expiry. The same dialog
// serves the reader's own links and the administrator's, which differ only in the endpoint and in the
// bound they are held to.

/** Above antd's popup layers (a popover sits at 1030): the report page opens its dialogs from the Share
 *  popover, which stays open beneath them. antd hands the value on to popups inside the dialog. */
export const ABOVE_POPOVER_Z = 1100

type Lifetime = 'keep' | 'never' | number
type PasscodeChoice = 'keep' | 'set' | 'remove'

export interface EditableShare {
  id: number
  state: string
  has_passcode: boolean
}

export function lifetimeOptions(maxDays: number, t: Translate, keep: boolean) {
  const { days, never } = lifetimePresets(maxDays)
  return [
    ...(keep ? [{ value: 'keep', label: t('share.lifetime.keep') }] : []),
    ...days.map((d) => ({ value: d, label: t('share.lifetime.days', { count: d }) })),
    ...(never ? [{ value: 'never', label: t('share.lifetime.never') }] : []),
  ]
}

function EditShareForm({ share, maxDays, admin, onClose, onSaved }: {
  share: EditableShare
  maxDays: number
  admin: boolean
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const extending = share.state === 'expired'
  const [lifetime, setLifetime] = useState<Lifetime>(extending ? defaultLifetime(maxDays) : 'keep')
  const [choice, setChoice] = useState<PasscodeChoice>('keep')
  const [passcode, setPasscode] = useState('')
  const [saving, setSaving] = useState(false)
  const setting = choice === 'set'
  const valid = !setting || passcodeValid(passcode)
  const dirty = lifetime !== 'keep' || choice !== 'keep'

  const pick = (next: PasscodeChoice) => {
    setChoice(next)
    if (next === 'set' && !passcode) setPasscode(generatePasscode())
  }
  const save = async () => {
    const body: ShareEditBody = {}
    if (lifetime === 'never') body.never = true
    else if (typeof lifetime === 'number') body.days = lifetime
    if (!extending) {
      if (choice === 'set') body.passcode = passcode
      else if (choice === 'remove') body.passcode = null
    }
    setSaving(true)
    try {
      await api.patch(admin ? `/api/admin/shares/${share.id}` : `/api/shares/${share.id}`, body)
      message.success(t('common.saved'))
      onSaved()
    } catch (e) {
      notifyError(shareErrText(e, t))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      open
      title={t(extending ? 'share.extendTitle' : 'share.editTitle')}
      okText={t(extending ? 'share.extendAction' : 'share.editAction')}
      cancelText={t('common.cancel')}
      okButtonProps={{ disabled: !dirty || !valid }}
      confirmLoading={saving}
      closable={!saving}
      maskClosable={!saving}
      onOk={save}
      onCancel={onClose}
      keyboard={!saving}
      zIndex={ABOVE_POPOVER_Z}
      destroyOnHidden
    >
      <Space orientation="vertical" size={16} style={{ width: '100%' }}>
        <div>
          <Typography.Text strong>{t('share.lifetime.label')}</Typography.Text>
          <Select<Lifetime>
            aria-label={t('share.lifetime.label')}
            style={{ width: '100%', marginTop: 6 }}
            value={lifetime}
            onChange={setLifetime}
            options={lifetimeOptions(maxDays, t, !extending)}
          />
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t(extending ? 'share.lifetime.extendHint' : 'share.lifetime.fromNowHint')}
            {maxDays !== NO_LIMIT && ` ${t('share.lifetime.maxHint', { count: maxDays })}`}
          </Typography.Text>
        </div>
        {!extending && (
          <div>
            <Typography.Text strong>{t('share.passcode')}</Typography.Text>
            <Radio.Group value={choice} onChange={(e) => pick(e.target.value)} style={{ display: 'flex', flexDirection: 'column', gap: 4, marginTop: 6 }}>
              <Radio value="keep">{t(share.has_passcode ? 'share.passcodeKeep' : 'share.passcodeKeepNone')}</Radio>
              <Radio value="set">{t(share.has_passcode ? 'share.passcodeReplace' : 'share.passcodeAdd')}</Radio>
              {share.has_passcode && <Radio value="remove">{t('share.passcodeRemove')}</Radio>}
            </Radio.Group>
            {setting && <PasscodeField value={passcode} onChange={setPasscode} />}
          </div>
        )}
      </Space>
    </Modal>
  )
}

/** The passcode input with its generated default, a way to draw another, and the bytes rule beneath. */
export function PasscodeField({ value, onChange, disabled, autoFocus }: { value: string; onChange: (value: string) => void; disabled?: boolean; autoFocus?: boolean }): ReactNode {
  const { t } = useTranslation()
  const hintId = useId()
  return (
    <div style={{ marginTop: 8 }}>
      <div className="rp-share-generated">
        <Input aria-label={t('share.passcode')} aria-describedby={hintId} value={value} disabled={disabled} autoFocus={autoFocus}
          status={value && !passcodeValid(value) ? 'error' : undefined}
          onChange={(e) => onChange(e.target.value)} autoComplete="off" spellCheck={false} />
        <Button icon={<ReloadOutlined />} disabled={disabled} aria-label={t('share.passcodeNew')} title={t('share.passcodeNew')} onClick={() => onChange(generatePasscode())} />
      </div>
      <Typography.Text id={hintId} type={passcodeTrimmed(value) ? 'secondary' : 'danger'} style={{ fontSize: 12 }}>
        {t(passcodeTrimmed(value) ? 'share.passcodeHint' : 'share.passcodeEdgeSpace', { min: PASSCODE_MIN_BYTES, max: PASSCODE_MAX_BYTES })}
      </Typography.Text>
    </div>
  )
}

/**
 * Holds the edit dialog for whoever lists links. The parent renders `modal` outside any popover the list
 * sits in, and keeps that popover open while `active`: a click in the dialog is a click outside it.
 * `maxDays` is null until the longest lifetime is known: the dialog is then not offered (`ready` is false,
 * for the caller to disable Edit and Extend), since the dialog's choices and hint depend on that bound.
 */
export function useShareEditor({ admin, maxDays, onSaved }: { admin: boolean; maxDays: number | null; onSaved: () => void }) {
  const [share, setShare] = useState<EditableShare | null>(null)
  return {
    ready: maxDays !== null,
    edit: (row: EditableShare) => { if (maxDays !== null) setShare({ id: row.id, state: row.state, has_passcode: row.has_passcode }) },
    active: share !== null,
    modal: share && maxDays !== null && (
      <EditShareForm
        key={share.id}
        share={share}
        maxDays={maxDays}
        admin={admin}
        onClose={() => setShare(null)}
        onSaved={() => { setShare(null); onSaved() }}
      />
    ),
  }
}
