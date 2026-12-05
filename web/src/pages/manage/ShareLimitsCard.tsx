import { useEffect, useState } from 'react'
import { Alert, App, Checkbox, Collapse, Space, Typography } from 'antd'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import { NO_LIMIT, SHARE_LIMIT_KEYS, type ShareLimitKey, type ShareLimitsResp, type ShareLimitValues } from '../../api/shares'
import LoadGate from '../../components/LoadGate'
import CompactNumberInput from '../../components/CompactNumberInput'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { shareErrText } from '../../lib/shareErrors'
import { notifyError } from '../../lib/notify'
import SettingsField from './SettingsField'
import SettingsSaveBar from './SettingsSaveBar'
import useSettingsDraft from './useSettingsDraft'

// The eight portal-wide limits of report share links (ADR 0049), in a disclosure that is closed by
// default: they are tuned rarely, and the list below is what an administrator came for. Every rate and
// count has a floor and a ceiling, so it can be tuned but not switched off; the longest lifetime alone may
// be lifted. Each row shows its default and its allowed range; the values are the portal's resolved ones,
// so a portal that never saved any shows the defaults it is running on.
const UNIT: Record<ShareLimitKey, string> = {
  share_open_per_ip_min: 'security.perMin',
  share_open_per_link_min: 'security.perMin',
  share_passcode_fail_max: 'security.times',
  share_passcode_lock_min: 'security.minutes',
  share_create_per_hour: 'share.unit.perHour',
  share_live_cap: 'share.unit.links',
  share_retention_days: 'share.unit.days',
  share_max_lifetime_days: 'share.unit.days',
}

/** The longest lifetime: a number of days, or no limit (-1). */
export function LifetimeLimitInput({ id, 'aria-label': label, value, range, fallback, onChange }: {
  id?: string
  'aria-label'?: string
  value: number
  range: [number, number]
  fallback: number
  onChange: (value: number) => void
}) {
  const { t } = useTranslation()
  const unlimited = value === NO_LIMIT
  return (
    <Space wrap size={12}>
      <CompactNumberInput id={id} aria-label={label} min={range[0]} max={range[1]} precision={0} disabled={unlimited}
        value={unlimited ? undefined : value} onChange={(v) => onChange(typeof v === 'number' ? v : fallback)} after={t('share.unit.days')} />
      <Checkbox checked={unlimited} onChange={(e) => onChange(e.target.checked ? NO_LIMIT : fallback)}>{t('share.limits.noLimit')}</Checkbox>
    </Space>
  )
}

export default function ShareLimitsCard({ ignoreQuery }: { ignoreQuery?: readonly string[] }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const draft = useSettingsDraft<{ limits: ShareLimitValues }>({ limits: {} as ShareLimitValues })
  const [meta, setMeta] = useState<Pick<ShareLimitsResp, 'defaults' | 'ranges'> | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [exceeding, setExceeding] = useState<{ count: number; ceiling: number } | null>(null)

  const load = (opts?: LoadOpts) => {
    setError('')
    return api.get<ShareLimitsResp>('/api/admin/shares/limits')
      .then((r) => { setMeta({ defaults: r.defaults, ranges: r.ranges }); draft.accept({ limits: r.limits }) })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const save = async () => {
    setSaving(true)
    try {
      const r = await api.put<ShareLimitsResp>('/api/admin/shares/limits', { limits: draft.value.limits })
      draft.accept({ limits: r.limits })
      // Lowering the longest lifetime leaves the links that already exist as they are: say how many now
      // run past it, so they can be edited or revoked.
      setExceeding(r.exceeding ? { count: r.exceeding, ceiling: r.limits.share_max_lifetime_days } : null)
      message.success(t('common.saved'))
    } catch (e) {
      notifyError(shareErrText(e, t))
    } finally {
      setSaving(false)
    }
  }
  const set = (key: ShareLimitKey, value: number) => draft.patch({ limits: { ...draft.value.limits, [key]: value } })

  return (
    <>
      <Collapse
        className="rp-share-limits"
        items={[{
          key: 'limits',
          label: t('share.limits.title'),
          children: (
            <LoadGate loading={loading} error={error} onRetry={load} minHeight={120}>
              <Typography.Paragraph type="secondary">{t('share.limits.intro')}</Typography.Paragraph>
              {meta && (
                <div className="rp-share-limits-grid">
                  {SHARE_LIMIT_KEYS.map((key) => {
                    const [lo, hi] = meta.ranges[key]
                    const label = t(`share.limit.${key}`)
                    const hint = `${t(`share.limit.${key}.hint`)} ${t('share.limits.range', { def: meta.defaults[key], lo, hi })}`
                    return (
                      <SettingsField key={key} label={label} hint={hint}>
                        {key === 'share_max_lifetime_days'
                          ? <LifetimeLimitInput value={draft.value.limits[key]} range={[lo, hi]} fallback={meta.defaults[key]} onChange={(v) => set(key, v)} />
                          : <CompactNumberInput min={lo} max={hi} precision={0} value={draft.value.limits[key]}
                              onChange={(v) => set(key, typeof v === 'number' ? v : meta.defaults[key])} after={t(UNIT[key])} />}
                      </SettingsField>
                    )
                  })}
                </div>
              )}
            </LoadGate>
          ),
        }]}
      />
      {exceeding && (
        <Alert
          type="info"
          showIcon
          title={t('share.limits.exceeding', { count: exceeding.count, days: exceeding.ceiling })}
          description={<Space wrap size={16}>
            <Link to={`/manage/shares?scope=global&expires_from=${laterThan(exceeding.ceiling)}`}>{t('share.limits.exceedingDated')}</Link>
            <Link to="/manage/shares?scope=global&no_expiry=1">{t('share.limits.exceedingNever')}</Link>
          </Space>}
        />
      )}
      <SettingsSaveBar ignoreQuery={ignoreQuery} dirty={draft.dirty} saving={saving} onSave={save} onDiscard={draft.discard} />
    </>
  )
}

/** The first civil day on which a link made now with the longest lifetime would already have ended. */
function laterThan(days: number): string {
  const d = new Date(Date.now() + days * 24 * 60 * 60 * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}
