import { useEffect, useState } from 'react'
import { Button, InputNumber, Space, Switch, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api, errText } from '../../../api/client'
import type { ReadQuotaPolicyEntry } from '../../../api/types'
import InheritField from '../InheritField'
import OUPolicyConsole, { type OUPolicyEditorProps } from '../OUPolicyConsole'
import { notifyError } from '../../../lib/notify'
import { usePendingSettings } from '../AdminDraftBoundary'

// Bounds and default of the server's policy (ADR 0056).
const MIN = 10
const MAX = 100000
const DEFAULT = 300

// The daily read quota per OU (ADR 0056), beside the reader-export policy: one value, where 0 is
// "no limit" and an OU other than the Default one may inherit.
export default function ReadLimitPolicy() {
  const { t } = useTranslation()
  return (
    <OUPolicyConsole<ReadQuotaPolicyEntry>
      title={t('readLimit.title')}
      hint={t('readLimit.hint')}
      url="/api/admin/read-quota/policy"
      draftKey={(e) => e.daily_quota}
      editor={({ key, ...props }) => <Editor key={key} {...props} />}
    />
  )
}

type Draft = { inheriting: boolean; unlimited: boolean; value: number | null }

function draftOf(e: ReadQuotaPolicyEntry): Draft {
  const { own, effective } = e.daily_quota
  const start = own ?? effective
  // A unit with no limit offers the default number once the switch is turned off.
  return { inheriting: own === null, unlimited: start === 0, value: start === 0 ? DEFAULT : start }
}

function Editor({ entry, entries, defaultId, onSaved, onDirtyChange }: OUPolicyEditorProps<ReadQuotaPolicyEntry>) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<Draft>(() => draftOf(entry))
  const [busy, setBusy] = useState(false)
  const [baseline, setBaseline] = useState(() => JSON.stringify(draftOf(entry)))
  const inheriting = !entry.is_default && draft.inheriting
  const next = inheriting ? null : draft.unlimited ? 0 : draft.value
  const valid = inheriting || draft.unlimited || (draft.value !== null && Number.isInteger(draft.value) && draft.value >= MIN && draft.value <= MAX)
  const changed = next !== entry.daily_quota.own
  const dirty = JSON.stringify(draft) !== baseline && (changed || !valid)
  usePendingSettings(dirty, busy)
  useEffect(() => {
    onDirtyChange(dirty)
    return () => onDirtyChange(false)
  }, [dirty, onDirtyChange])
  const set = (patch: Partial<Draft>) => setDraft((d) => ({ ...d, ...patch }))

  // What the unit would get if it inherited: its parent's answer, or its own while it does already.
  const own = entry.daily_quota
  const parent = entries.get(entry.parent_id || defaultId)
  const inherited = own.own === null || !parent ? own : parent.daily_quota
  const from = inherited.source_ou === 0 ? t('ou.systemDefault') : (entries.get(inherited.source_ou)?.name ?? String(inherited.source_ou))

  const save = async () => {
    setBusy(true)
    try {
      await api.put(`/api/admin/read-quota/policy/${entry.id}`, { daily_quota: next })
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
        label={t('readLimit.field')}
        hint={t('readLimit.fieldHint')}
        from={from}
        inherited={inherited.effective === 0 ? t('readLimit.noLimit') : String(inherited.effective)}
        inheriting={draft.inheriting}
        onInheritingChange={(v) => set({ inheriting: v })}
        canInherit={!entry.is_default}
      >
        <Space size={12} wrap>
          <Space size={8}>
            <Switch checked={draft.unlimited} onChange={(v) => set({ unlimited: v })} aria-label={t('readLimit.noLimit')} />
            <Typography.Text>{t('readLimit.noLimit')}</Typography.Text>
          </Space>
          <InputNumber
            size="small"
            min={MIN}
            max={MAX}
            precision={0}
            disabled={draft.unlimited}
            value={draft.value}
            aria-label={t('readLimit.field')}
            onChange={(v) => set({ value: typeof v === 'number' ? v : null })}
          />
        </Space>
      </InheritField>
      <div>
        <Button type="primary" disabled={!(dirty && changed && valid)} loading={busy} onClick={save}>
          {t('common.save')}
        </Button>
      </div>
    </Space>
  )
}
