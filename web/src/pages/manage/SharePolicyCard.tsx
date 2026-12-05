import { useEffect, useRef, useState } from 'react'
import { Alert, App, Card, Checkbox, Space, Switch, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import { NO_LIMIT, type SharePolicyEntry, type SharePolicyList, type SharePolicyPatch, type SharePolicyPreview, type SharePolicyResult } from '../../api/shares'
import LoadGate from '../../components/LoadGate'
import { confirmAction } from '../../components/Confirm'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { shareErrText, shareErrCode } from '../../lib/shareErrors'
import { notifyError } from '../../lib/notify'
import InheritField from './InheritField'
import { LifetimeLimitInput } from './ShareLimitsCard'
import SettingsSaveBar from './SettingsSaveBar'

// One unit's share-link policy (ADR 0049, "Admin console"): whether its members may share, and the longest
// lifetime they may give a link. Each setting inherits from the parent unit or is set here, as in every
// other OU policy. Switching sharing off asks first, naming how many live links it withdraws, and offers to
// revoke them in the same save.

interface Draft {
  allowedInherit: boolean
  allowed: boolean
  daysInherit: boolean
  days: number
}

const MAX_DAYS = 3650
const DEFAULT_DAYS = 30

const draftOf = (e: SharePolicyEntry): Draft => ({
  allowedInherit: e.allowed.own === null,
  allowed: e.allowed.effective,
  daysInherit: e.max_days.own === null,
  days: e.max_days.effective > 0 || e.max_days.effective === NO_LIMIT ? e.max_days.effective : DEFAULT_DAYS,
})

/** What the draft changes, in the tri-state body the server takes: absent = unchanged, null = inherit. */
export function policyPatch(e: SharePolicyEntry, d: Draft): SharePolicyPatch {
  const patch: SharePolicyPatch = {}
  const allowed = d.allowedInherit ? null : d.allowed
  if (allowed !== e.allowed.own) patch.allowed = allowed
  const days = d.daysInherit ? null : d.days
  if (days !== e.max_days.own) patch.max_days = days
  return patch
}

/** The value a field resolves to if this unit stopped overriding it: the parent's answer. */
function inheritedOf<T>(own: SharePolicyResult<T>, parent: SharePolicyResult<T> | undefined): { value: T; source: number } {
  if (own.own === null || !parent) return { value: own.effective, source: own.source_ou }
  return { value: parent.effective, source: parent.source_ou }
}

/** The switch-off confirmation's body: the count, and the choice to revoke now, on unless turned off. */
function WithdrawNotice({ count, choice }: { count: number; choice: { current: boolean } }) {
  const { t } = useTranslation()
  const [revoke, setRevoke] = useState(choice.current)
  return (
    <Space orientation="vertical" size={8}>
      <span>{t('share.policy.withdrawBody', { count })}</span>
      <Checkbox checked={revoke} onChange={(e) => { choice.current = e.target.checked; setRevoke(e.target.checked) }}>
        {t('share.policy.revokeNow', { count })}
      </Checkbox>
    </Space>
  )
}

export default function SharePolicyCard({ ou, onChanged, ignoreQuery }: { ou: number; onChanged?: () => void; ignoreQuery?: readonly string[] }) {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const [data, setData] = useState<SharePolicyList | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const load = (opts?: LoadOpts) => {
    setError('')
    return api.get<SharePolicyList>('/api/admin/shares/policy')
      .then((r) => setData(r))
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const entry = data?.groups.find((g) => g.id === ou)
  return (
    <Card size="small" title={t('share.policy.title')}>
      <LoadGate loading={loading} error={error} onRetry={load} minHeight={120}>
        {entry && data && (
          // A fresh draft whenever the server's answer for this unit changes.
          <Editor key={`${entry.id}:${JSON.stringify([entry.allowed.own, entry.max_days.own, entry.allowed.effective, entry.max_days.effective])}`}
            entry={entry} entries={data.groups} ceiling={data.ceiling} ignoreQuery={ignoreQuery}
            onSaved={() => { void load({ quiet: true }); onChanged?.() }} />
        )}
      </LoadGate>
    </Card>
  )
}

function Editor({ entry, entries, ceiling, ignoreQuery, onSaved }: {
  entry: SharePolicyEntry
  entries: SharePolicyEntry[]
  ceiling: number
  ignoreQuery?: readonly string[]
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const { message, modal } = App.useApp()
  const [draft, setDraft] = useState<Draft>(() => draftOf(entry))
  const [baseline, setBaseline] = useState(() => JSON.stringify(draftOf(entry)))
  const [busy, setBusy] = useState(false)
  const patch = policyPatch(entry, draft)
  const changed = Object.keys(patch).length > 0
  const dirty = JSON.stringify(draft) !== baseline && changed
  const parent = entries.find((g) => g.id === (entry.parent_id || entries.find((x) => x.is_default)?.id))
  const from = (id: number) => (id === 0 ? t('ou.systemDefault') : (entries.find((g) => g.id === id)?.name ?? String(id)))
  const inAllowed = inheritedOf(entry.allowed, parent?.allowed)
  const inDays = inheritedOf(entry.max_days, parent?.max_days)
  const daysText = (n: number) => (n === NO_LIMIT ? t('share.limits.noLimit') : t('share.policy.days', { count: n }))
  const range: [number, number] = [1, ceiling === NO_LIMIT ? MAX_DAYS : Math.min(MAX_DAYS, ceiling)]
  const effectiveDays = draft.daysInherit ? inDays.value : draft.days
  const lowering = patch.max_days !== undefined && effectiveDays !== NO_LIMIT && (entry.max_days.effective === NO_LIMIT || effectiveDays < entry.max_days.effective)
  const choice = useRef(true)

  const put = async (revoke: boolean) => {
    setBusy(true)
    try {
      const res = await api.put<{ revoked: number }>(`/api/admin/shares/policy/${entry.id}`, revoke ? { ...patch, revoke: true } : patch)
      setBaseline(JSON.stringify(draft))
      message.success(res.revoked > 0 ? t('share.policy.savedRevoked', { count: res.revoked }) : t('common.saved'))
      onSaved()
    } catch (e) {
      if (shareErrCode(e) === 'policy_changed') {
        // Another administrator changed a policy while this one was open: the preview no longer holds.
        message.warning(t('err.policy_changed'))
        onSaved()
      } else {
        notifyError(shareErrText(e, t))
      }
    } finally {
      setBusy(false)
    }
  }

  const save = async () => {
    if (patch.allowed === undefined) { await put(false); return }
    setBusy(true)
    let preview: SharePolicyPreview
    try {
      preview = await api.post<SharePolicyPreview>(`/api/admin/shares/policy/${entry.id}/preview`, patch)
    } catch (e) {
      notifyError(shareErrText(e, t))
      setBusy(false)
      return
    }
    setBusy(false)
    if (preview.withdraws <= 0) { await put(false); return }
    choice.current = true
    confirmAction(modal, {
      title: t('share.policy.withdrawTitle'),
      okText: t('share.policy.withdrawAction'),
      description: <WithdrawNotice count={preview.withdraws} choice={choice} />,
      onOk: () => put(choice.current),
    }, t)
  }

  return (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      <Typography.Text type="secondary">{t('share.policy.live', { count: entry.live_links })}</Typography.Text>
      <InheritField
        label={t('share.policy.allowed')}
        hint={t('share.policy.allowedHint')}
        from={from(inAllowed.source)}
        inherited={inAllowed.value ? t('ou.allowed') : t('ou.notAllowed')}
        inheriting={draft.allowedInherit}
        onInheritingChange={(v) => setDraft((d) => ({ ...d, allowedInherit: v }))}
        canInherit={!entry.is_default}
      >
        <Switch checked={draft.allowed} aria-label={t('share.policy.allowed')} onChange={(v) => setDraft((d) => ({ ...d, allowed: v }))} />
      </InheritField>
      <InheritField
        label={t('share.policy.maxDays')}
        hint={ceiling === NO_LIMIT ? t('share.policy.maxDaysHint') : `${t('share.policy.maxDaysHint')} ${t('share.policy.ceiling', { count: ceiling })}`}
        from={from(inDays.source)}
        inherited={daysText(inDays.value)}
        inheriting={draft.daysInherit}
        onInheritingChange={(v) => setDraft((d) => ({ ...d, daysInherit: v }))}
        canInherit={!entry.is_default}
      >
        <LifetimeLimitInput aria-label={t('share.policy.maxDays')} value={draft.days} range={range} fallback={DEFAULT_DAYS}
          onChange={(v) => setDraft((d) => ({ ...d, days: v }))} />
      </InheritField>
      {lowering && <Alert type="info" showIcon title={t('share.policy.lowering')} />}
      <SettingsSaveBar ignoreQuery={ignoreQuery} dirty={dirty} saving={busy} onSave={() => void save()} onDiscard={() => setDraft(JSON.parse(baseline))} />
    </Space>
  )
}
