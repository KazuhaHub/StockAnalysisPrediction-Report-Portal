import { useEffect, useState } from 'react'
import { Alert, Button, InputNumber, Space, Switch, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api, errText } from '../../../api/client'
import type { ExportPolicyEntry } from '../../../api/types'
import { inheritedView, policyDraft, policyDraftValid, policyPatch, quotaBelowMax, type PolicyDraft } from '../../../lib/exportMode'
import InheritField from '../InheritField'
import OUPolicyConsole from '../OUPolicyConsole'
import { notifyError } from '../../../lib/notify'
import { usePendingSettings } from '../AdminDraftBoundary'

// The reader-export policy console (ADR 0046), a section at the foot of the administrator's Export
// page: for the chosen OU three settings that each either inherit or are set here, showing the
// effective value and the OU it comes from, as Workspace's service settings do. The Export page owns
// this policy; the OU detail page does not repeat it.
export default function ReaderExportPolicy() {
  const { t } = useTranslation()
  return (
    <OUPolicyConsole<ExportPolicyEntry>
      title={t('export.reader.policyTitle')}
      hint={t('export.reader.policyHint')}
      url="/api/admin/exports/policy"
      draftKey={(e) => [e.allowed, e.max_reports, e.daily_quota]}
      editor={({ key, ...props }) => <PolicyEditor key={key} {...props} />}
    />
  )
}

function PolicyEditor({ entry, entries, defaultId, onSaved, onDirtyChange }: {
  entry: ExportPolicyEntry
  entries: Map<number, ExportPolicyEntry>
  defaultId: number
  onSaved: () => void
  onDirtyChange: (dirty: boolean) => void
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<PolicyDraft>(() => policyDraft(entry))
  const [busy, setBusy] = useState(false)
  // The draft as last loaded or saved. Dirty is any difference from it, valid or not, so a half-typed
  // value still guards the page; saving additionally needs a valid draft that changes something.
  const [baseline, setBaseline] = useState(() => JSON.stringify(policyDraft(entry)))
  const patch = policyPatch(entry, draft)
  // An edit that changes nothing in effect (an explicit value equal to the inherited one) is not
  // unsaved work; a half-typed, invalid value is.
  const valid = policyDraftValid(entry, draft)
  const dirty = JSON.stringify(draft) !== baseline && (Object.keys(patch).length > 0 || !valid)
  const saveable = dirty && Object.keys(patch).length > 0 && valid
  usePendingSettings(dirty, busy)
  useEffect(() => {
    onDirtyChange(dirty)
    return () => onDirtyChange(false)
  }, [dirty, onDirtyChange])
  const setField = <K extends keyof PolicyDraft>(key: K, next: Partial<PolicyDraft[K]>) => setDraft((d) => ({ ...d, [key]: { ...d[key], ...next } }))
  const parent = entries.get(entry.parent_id || defaultId)
  const from = (id: number) => (id === 0 ? t('ou.systemDefault') : (entries.get(id)?.name ?? String(id)))
  const inAllowed = inheritedView(entry, parent, 'allowed')
  const inMax = inheritedView(entry, parent, 'max_reports')
  const inQuota = inheritedView(entry, parent, 'daily_quota')
  const canInherit = !entry.is_default

  const effectiveMax = draft.max_reports.inheriting ? inMax.value : draft.max_reports.value
  const effectiveQuota = draft.daily_quota.inheriting ? inQuota.value : draft.daily_quota.value

  const save = async () => {
    setBusy(true)
    try {
      await api.put(`/api/admin/exports/policy/${entry.id}`, patch)
      setBaseline(JSON.stringify(draft))
      onSaved()
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      <Typography.Title level={5} style={{ margin: 0 }}>
        {entry.name}
      </Typography.Title>
      <InheritField
        label={t('export.reader.fieldAllowed')}
        hint={t('export.reader.fieldAllowedHint')}
        from={from(inAllowed.source)}
        inherited={inAllowed.value ? t('ou.allowed') : t('ou.notAllowed')}
        inheriting={draft.allowed.inheriting}
        onInheritingChange={(v) => setField('allowed', { inheriting: v })}
        canInherit={canInherit}
      >
        <Switch
          checked={draft.allowed.value}
          onChange={(v) => setField('allowed', { value: v })}
          aria-label={t('export.reader.fieldAllowed')}
        />
      </InheritField>
      <InheritField
        label={t('export.reader.fieldMax')}
        hint={t('export.reader.fieldMaxHint')}
        from={from(inMax.source)}
        inherited={String(inMax.value)}
        inheriting={draft.max_reports.inheriting}
        onInheritingChange={(v) => setField('max_reports', { inheriting: v })}
        canInherit={canInherit}
      >
        <InputNumber size="small" min={1} max={5000} precision={0} value={draft.max_reports.value} aria-label={t('export.reader.fieldMax')} onChange={(v) => setField('max_reports', { value: typeof v === 'number' ? v : null })} />
      </InheritField>
      <InheritField
        label={t('export.reader.fieldQuota')}
        hint={t('export.reader.fieldQuotaHint')}
        from={from(inQuota.source)}
        inherited={String(inQuota.value)}
        inheriting={draft.daily_quota.inheriting}
        onInheritingChange={(v) => setField('daily_quota', { inheriting: v })}
        canInherit={canInherit}
      >
        <InputNumber size="small" min={1} max={100000} precision={0} value={draft.daily_quota.value} aria-label={t('export.reader.fieldQuota')} onChange={(v) => setField('daily_quota', { value: typeof v === 'number' ? v : null })} />
      </InheritField>
      {quotaBelowMax(effectiveMax, effectiveQuota) && <Alert type="info" showIcon title={t('export.reader.quotaBelowMax', { quota: effectiveQuota, max: effectiveMax })} />}
      <div>
        <Button type="primary" disabled={!saveable} loading={busy} onClick={save}>
          {t('common.save')}
        </Button>
      </div>
    </Space>
  )
}
