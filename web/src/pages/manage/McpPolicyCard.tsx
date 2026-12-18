import { useEffect, useState } from 'react'
import { Alert, App, Card, Checkbox, Select, Space, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import { MCP_AUTH_METHODS, MCP_DAYS_CEILING, MCP_LEVELS, MCP_NO_LIMIT, mcpRank, methodAllows, type McpAuthMethods, type McpAuthMethodsChoice, type McpLevel, type McpPolicyEntry, type McpPolicyList, type McpPolicyPatch, type McpPolicyResult, type McpPolicySaved } from '../../api/mcp'
import CompactNumberInput from '../../components/CompactNumberInput'
import LoadGate from '../../components/LoadGate'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { mcpErrText } from '../../lib/mcp'
import { notifyError } from '../../lib/notify'
import { useLoadFailure } from '../../lib/useOnReconnect'
import InheritField from './InheritField'
import SettingsSaveBar from './SettingsSaveBar'

// One unit's access policy (ADR 0050, "OU policy"; ADR 0054, "Separate switches"): at what level its members'
// account tokens may use MCP and, separately, the REST API; the longest lifetime they may give a token; and which
// sign-in methods assistants may use (personal tokens, OAuth or both). The lifetime and the methods describe a
// credential, so they apply to both. Each setting inherits from the parent unit or is set here, as in every other
// unit policy; the Default unit is the root and sets all of them. A save changes nothing about existing tokens: a
// narrower level applies to them on their next call, and raising it again restores them.

interface Draft {
  accessInherit: boolean
  access: McpLevel
  apiInherit: boolean
  apiAccess: McpLevel
  daysInherit: boolean
  days: number
  methodsInherit: boolean
  /** '' is an unreadable stored value the admin has not replaced: nothing is sent for it. */
  methods: McpAuthMethodsChoice | ''
}

/** A stored value that is not one of the three choices (the server reads it as none) stays unchosen until the admin picks one. */
const choiceOf = (m: McpAuthMethods): McpAuthMethodsChoice | '' => (m === 'none' ? '' : m)

const draftOf = (e: McpPolicyEntry): Draft => ({
  // The Default unit is the root of inheritance: whatever the server sent, it has nothing to inherit from.
  accessInherit: !e.is_default && e.access.own === null,
  access: e.access.effective,
  apiInherit: !e.is_default && e.api_access.own === null,
  apiAccess: e.api_access.effective,
  daysInherit: !e.is_default && e.token_max_days.own === null,
  days: e.token_max_days.effective,
  methodsInherit: !e.is_default && e.auth_methods.own === null,
  methods: choiceOf(e.auth_methods.effective),
})

/** What the draft changes, in the tri-state body the server takes: absent = unchanged, null = inherit. */
export function mcpPolicyPatch(e: McpPolicyEntry, d: Draft): McpPolicyPatch {
  const patch: McpPolicyPatch = {}
  const access = d.accessInherit ? null : d.access
  if (access !== e.access.own) patch.access = access
  const apiAccess = d.apiInherit ? null : d.apiAccess
  if (apiAccess !== e.api_access.own) patch.api_access = apiAccess
  const days = d.daysInherit ? null : d.days
  if (days !== e.token_max_days.own) patch.token_max_days = days
  // Only a field the admin changed is sent: an unreadable value left alone is not replaced by a choice they never made.
  const methods = d.methodsInherit ? null : d.methods
  if (methods !== '' && methods !== e.auth_methods.own) patch.auth_methods = methods
  return patch
}

/** The value a field resolves to if this unit stopped overriding it: the parent's answer. */
function inheritedOf<T>(own: McpPolicyResult<T>, parent: McpPolicyResult<T> | undefined): { value: T; source: number } {
  if (own.own === null || !parent) return { value: own.effective, source: own.source_ou }
  return { value: parent.effective, source: parent.source_ou }
}

export default function McpPolicyCard({ ou }: { ou: number }) {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const [data, setData] = useState<McpPolicyList | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const load = (opts?: LoadOpts) => {
    setError('')
    return api.get<McpPolicyList>('/api/admin/mcp/policy')
      .then((r) => setData(r))
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const entry = data?.groups.find((g) => g.id === ou)
  // A unit the server could not resolve comes with zero values and available:false. Editing those would save a
  // guess over a real policy, so the card says it cannot show it and offers to try again.
  const usable = !!entry && entry.access.available && entry.api_access.available && entry.token_max_days.available && entry.auth_methods.available
  return (
    <Card size="small" title={t('mcp.policy.title')}>
      <LoadGate loading={loading} error={error || (data && !usable ? t('mcp.policy.unavailable') : '')} onRetry={load} minHeight={120}>
        {entry && data && usable && (
          // A fresh draft whenever the server's answer for this unit changes.
          <Editor key={`${entry.id}:${JSON.stringify([entry.access.own, entry.api_access.own, entry.token_max_days.own, entry.auth_methods.own, entry.access.effective, entry.api_access.effective, entry.token_max_days.effective, entry.auth_methods.effective])}`}
            entry={entry} entries={data.groups} ceiling={data.ceiling_days || MCP_DAYS_CEILING}
            onSaved={() => { void load({ quiet: true }) }} />
        )}
      </LoadGate>
    </Card>
  )
}

function Editor({ entry, entries, ceiling, onSaved }: {
  entry: McpPolicyEntry
  entries: McpPolicyEntry[]
  ceiling: number
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [draft, setDraft] = useState<Draft>(() => draftOf(entry))
  const [baseline, setBaseline] = useState(() => JSON.stringify(draftOf(entry)))
  const [busy, setBusy] = useState(false)
  const patch = mcpPolicyPatch(entry, draft)
  const dirty = JSON.stringify(draft) !== baseline && Object.keys(patch).length > 0
  const parent = entries.find((g) => g.id === (entry.parent_id || entries.find((x) => x.is_default)?.id))
  const from = (id: number) => (id === 0 ? t('ou.systemDefault') : (entries.find((g) => g.id === id)?.name ?? String(id)))
  const inAccess = inheritedOf(entry.access, parent?.access)
  const inApi = inheritedOf(entry.api_access, parent?.api_access)
  const inDays = inheritedOf(entry.token_max_days, parent?.token_max_days)
  const inMethods = inheritedOf(entry.auth_methods, parent?.auth_methods)
  const effectiveMethods: McpAuthMethods = draft.methodsInherit ? inMethods.value : (draft.methods || entry.auth_methods.effective)
  // A method this save turns off suspends the credentials that use it, which is worth saying while some are live.
  const methodDropped = (['token', 'oauth'] as const).some((w) => methodAllows(entry.auth_methods.effective, w) && !methodAllows(effectiveMethods, w))
  const effectiveAccess = draft.accessInherit ? inAccess.value : draft.access
  const effectiveDays = draft.daysInherit ? inDays.value : draft.days
  const effectiveApi = draft.apiInherit ? inApi.value : draft.apiAccess
  const narrowing = entry.live_tokens > 0 && (mcpRank(effectiveAccess) < mcpRank(entry.access.effective) || mcpRank(effectiveApi) < mcpRank(entry.api_access.effective))

  const save = async () => {
    setBusy(true)
    try {
      await api.put<McpPolicySaved>(`/api/admin/mcp/policy/${entry.id}`, patch)
      setBaseline(JSON.stringify(draft))
      message.success(t('common.saved'))
      onSaved()
    } catch (e) {
      notifyError(mcpErrText(e, t))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      <Typography.Text type="secondary">{t('mcp.policy.live', { count: entry.live_tokens })}</Typography.Text>
      <InheritField
        label={t('mcp.policy.mcpAccess')}
        hint={t('mcp.policy.mcpAccessHint')}
        from={from(inAccess.source)}
        inherited={t(`mcp.level.${inAccess.value}`)}
        inheriting={draft.accessInherit}
        onInheritingChange={(v) => setDraft((d) => ({ ...d, accessInherit: v }))}
        canInherit={!entry.is_default}
      >
        <Select
          aria-label={t('mcp.policy.mcpAccess')}
          style={{ minWidth: 160 }}
          value={draft.access}
          onChange={(v: McpLevel) => setDraft((d) => ({ ...d, access: v }))}
          options={MCP_LEVELS.map((level) => ({ value: level, label: t(`mcp.level.${level}`) }))}
        />
      </InheritField>
      <InheritField
        label={t('mcp.policy.apiAccess')}
        hint={t('mcp.policy.apiAccessHint')}
        from={from(inApi.source)}
        inherited={t(`mcp.level.${inApi.value}`)}
        inheriting={draft.apiInherit}
        onInheritingChange={(v) => setDraft((d) => ({ ...d, apiInherit: v }))}
        canInherit={!entry.is_default}
      >
        <Select
          aria-label={t('mcp.policy.apiAccess')}
          style={{ minWidth: 160 }}
          value={draft.apiAccess}
          onChange={(v: McpLevel) => setDraft((d) => ({ ...d, apiAccess: v }))}
          options={MCP_LEVELS.map((level) => ({ value: level, label: t(`mcp.level.${level}`) }))}
        />
      </InheritField>
      <Typography.Text type="secondary">{t('mcp.policy.sharedNote')}</Typography.Text>
      <InheritField
        label={t('mcp.policy.maxDays')}
        hint={`${t('mcp.policy.maxDaysHint')} ${t('mcp.policy.ceiling', { count: ceiling })}`}
        from={from(inDays.source)}
        inherited={inDays.value === MCP_NO_LIMIT ? t('mcp.policy.noLimit') : t('mcp.policy.days', { count: inDays.value })}
        inheriting={draft.daysInherit}
        onInheritingChange={(v) => setDraft((d) => ({ ...d, daysInherit: v }))}
        canInherit={!entry.is_default}
      >
        <Space wrap size={12}>
          <CompactNumberInput aria-label={t('mcp.policy.maxDays')} min={1} max={ceiling} precision={0} value={draft.days === MCP_NO_LIMIT ? null : draft.days}
            disabled={draft.days === MCP_NO_LIMIT}
            onChange={(v) => setDraft((d) => ({ ...d, days: typeof v === 'number' ? v : d.days }))} after={t('share.unit.days')} />
          <Checkbox checked={draft.days === MCP_NO_LIMIT}
            onChange={(e) => setDraft((d) => ({ ...d, days: e.target.checked ? MCP_NO_LIMIT : Math.min(entry.token_max_days.effective || 90, ceiling) }))}>
            {t('mcp.policy.noLimit')}
          </Checkbox>
        </Space>
      </InheritField>
      <InheritField
        label={t('mcp.policy.authMethods')}
        hint={t('mcp.policy.authMethodsHint')}
        from={from(inMethods.source)}
        inherited={t(`mcp.authMethods.${inMethods.value}`)}
        inheriting={draft.methodsInherit}
        onInheritingChange={(v) => setDraft((d) => ({ ...d, methodsInherit: v }))}
        canInherit={!entry.is_default}
      >
        <Select
          aria-label={t('mcp.policy.authMethods')}
          style={{ minWidth: 200 }}
          value={draft.methods || undefined}
          placeholder={t('mcp.policy.authMethodsUnreadable')}
          onChange={(v: McpAuthMethodsChoice) => setDraft((d) => ({ ...d, methods: v }))}
          options={MCP_AUTH_METHODS.map((m) => ({ value: m, label: t(`mcp.authMethods.${m}`) }))}
        />
      </InheritField>
      {entry.auth_methods.effective === 'none' && <Alert type="warning" showIcon title={t('mcp.policy.authMethodsUnreadableWarn')} />}
      {effectiveDays === MCP_NO_LIMIT && <Alert type="warning" showIcon title={t('mcp.policy.noLimitWarn')} />}
      {narrowing && <Alert type="info" showIcon title={t('mcp.policy.narrowing')} />}
      {methodDropped && entry.live_tokens > 0 && <Alert type="info" showIcon title={t('mcp.policy.methodsNarrowing')} />}
      <SettingsSaveBar dirty={dirty} saving={busy} onSave={() => void save()} onDiscard={() => setDraft(JSON.parse(baseline))} />
    </Space>
  )
}
