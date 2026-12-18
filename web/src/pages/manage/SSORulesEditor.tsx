import OrgUnitTreeSelect from '../../components/OrgUnitTreeSelect'
import { useEffect, useMemo, useState } from 'react'
import { Alert, App, Button, ConfigProvider, Input, Select, Space, Switch, Tooltip, Typography } from 'antd'
import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api, errText } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import type { Role, SSOProviderAdmin, SSORuleRow, SSORulesResp, UserGroupRow } from '../../api/types'
import { DragHandle, SortableWrapper, sortableTableComponents } from './dnd'
import LoadGate from '../../components/LoadGate'
import SettingsSaveBar from './SettingsSaveBar'
import CardTable, { type CardColumn } from '../../components/CardTable'
import { useTableView } from '../../components/TableView'
import { notifyError } from '../../lib/notify'
import StatusTag from '../../components/StatusTag'

// The group-rules editor.
//
// These rules decide the role AND the organizational unit of a federated account, and in this portal
// the OU is what carries report visibility, the run allow-list and the daily quota — so this table is
// where a federated user's real permissions are set. The engine shipped with tests and no UI, which
// meant the rule list was always empty and every SSO login silently fell through to the provider
// defaults.
//
// Order is the contract: first match wins. That is why the whole list is saved as one array (the
// array IS the order) rather than row by row, and why rows drag rather than carry a number field.

const emptyRule = (): SSORuleRow => ({
  id: 0,
  provider_id: 0,
  ord: 0,
  enabled: true,
  attr: 'groups',
  value: '',
  target_role: '',
  target_group: 0,
  keep_on_miss: false,
  ci: true,
  note: '',
})

type RuleTableRow = SSORuleRow & { _rowKey: string }

export default function SSORulesEditor({
  providers,
  groups,
  roles,
}: {
  providers: SSOProviderAdmin[]
  groups: UserGroupRow[]
  roles: Role[]
}) {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const { message } = App.useApp()
  const [rules, setRules] = useState<SSORuleRow[]>([])
  const [shadowed, setShadowed] = useState<number[]>([])
  // true from the start: save() PUTs the whole rule list, so a Save reached before the GET landed
  // — or after it silently failed — would write "no rules" over every mapping this portal has.
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [saving, setSaving] = useState(false)
  const [dirty, setDirty] = useState(false)
  const [savedRules, setSavedRules] = useState<SSORuleRow[]>([])

  const load = (opts?: LoadOpts) => {
    setLoading(true)
    setLoadErr('')
    return api
      .get<SSORulesResp>('/api/admin/sso/rules')
      .then((r) => {
        setRules(r.rules || [])
        setSavedRules(r.rules || [])
        setShadowed(r.shadowed || [])
        setDirty(false)
        setLoaded(true)
      })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  // Row keys are positions, not ids: an unsaved row has no id yet, and the server assigns ids from
  // the array order on save, so a position is the only thing stable across an edit.
  const keys = useMemo(() => rules.map((_, i) => String(i)), [rules])
  const tableRows = useMemo<RuleTableRow[]>(
    () => rules.map((rule, index) => ({ ...rule, _rowKey: String(index) })),
    [rules],
  )

  const patch = (i: number, v: Partial<SSORuleRow>) => {
    setRules((prev) => prev.map((r, j) => (i === j ? { ...r, ...v } : r)))
    setDirty(true)
  }

  const save = async () => {
    setSaving(true)
    try {
      await api.put('/api/admin/sso/rules', { rules })
      setSavedRules(rules)
      setDirty(false)
      message.success(t('common.saved'))
      await load({ quiet: true })
    } catch (e) {
      notifyError(errText(e, t))
    } finally {
      setSaving(false)
    }
  }

  const providerOptions = [
    { value: 0, label: t('sso.rules.anyProvider') },
    ...providers.filter((p) => p.id > 0).map((p) => ({ value: p.id, label: p.name || p.slug || p.kind })),
  ]

  const columns: CardColumn<RuleTableRow>[] = [
    {
      key: 'sort',
      title: '',
      width: 40,
      minWidth: 40,
      render: () => <DragHandle label={t('common.reorder')} />,
    },
    {
      key: 'enabled',
      title: t('sso.rules.enabled'),
      width: 80,
      minWidth: 64,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Switch size="small" checked={rules[i].enabled} onChange={(v) => patch(i, { enabled: v })} />
      ),
    },
    {
      key: 'provider',
      title: t('sso.rules.provider'),
      width: 150,
      minWidth: 110,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Select
          size="small"
          style={{ width: '100%' }}
          value={rules[i].provider_id}
          options={providerOptions}
          onChange={(v) => patch(i, { provider_id: v })}
        />
      ),
    },
    {
      key: 'attr',
      title: t('sso.rules.attr'),
      width: 140,
      minWidth: 100,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Input
          size="small"
          value={rules[i].attr}
          placeholder="groups"
          onChange={(e) => patch(i, { attr: e.target.value })}
        />
      ),
    },
    {
      key: 'value',
      title: t('sso.rules.value'),
      width: 220,
      minWidth: 160,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Space.Compact style={{ width: '100%' }}>
          <Input size="small" value={rules[i].value} onChange={(e) => patch(i, { value: e.target.value })} />
          <Tooltip title={t('sso.rules.ciHint')}>
            <Button
              size="small"
              type={rules[i].ci ? 'primary' : 'default'}
              onClick={() => patch(i, { ci: !rules[i].ci })}
            >
              Aa
            </Button>
          </Tooltip>
        </Space.Compact>
      ),
    },
    {
      key: 'targetRole',
      title: t('sso.rules.targetRole'),
      width: 130,
      minWidth: 110,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Select
          size="small"
          allowClear
          style={{ width: '100%' }}
          placeholder={t('sso.rules.unchanged')}
          value={rules[i].target_role || undefined}
          options={roles.map((r) => ({ value: r.code, label: r.name }))}
          onChange={(v) => patch(i, { target_role: v || '' })}
        />
      ),
    },
    {
      key: 'targetGroup',
      title: t('sso.rules.targetGroup'),
      width: 160,
      minWidth: 120,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <OrgUnitTreeSelect
          groups={groups}
          includeDefault
          defaultLabel={t('users.defaultGroupTag')}
          allowClear
          placeholder={t('sso.rules.unchanged')}
          value={rules[i].target_group || undefined}
          onChange={(v) => patch(i, { target_group: Number(v) || 0 })}
        />
      ),
    },
    {
      key: 'keepOnMiss',
      title: (
        <Tooltip title={t('sso.rules.keepOnMissHint')}>
          <span>{t('sso.rules.keepOnMiss')}</span>
        </Tooltip>
      ),
      phoneLabel: t('sso.rules.keepOnMiss'),
      width: 100,
      minWidth: 80,
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Switch size="small" checked={rules[i].keep_on_miss} onChange={(v) => patch(i, { keep_on_miss: v })} />
      ),
    },
    {
      key: 'actions',
      title: '',
      width: 120,
      minWidth: 96,
      fixed: 'right',
      align: 'right',
      render: (_: unknown, _r: SSORuleRow, i: number) => (
        <Space size={4}>
          {shadowed.includes(rules[i].id) && !dirty && (
            <Tooltip title={t('sso.rules.shadowedHint')}>
              <StatusTag tone="warning">{t('sso.rules.shadowed')}</StatusTag>
            </Tooltip>
          )}
          <Button
            size="small"
            type="text"
            danger
            icon={<DeleteOutlined />}
            onClick={() => {
              setRules((prev) => prev.filter((_, j) => j !== i))
              setDirty(true)
            }}
          />
        </Space>
      ),
    },
  ]

  const view = useTableView('sso-rules', columns, ['sort', 'actions'], { sort: t('common.reorder'), keepOnMiss: t('sso.rules.keepOnMiss') })

  return (
    <div>
      <LoadGate loading={loading && !loaded} error={loaded ? undefined : loadErr} onRetry={load} minHeight={220}>
      <Alert type="info" showIcon title={t('sso.rules.intro')} />
      {providers.filter((p) => p.id > 0).length === 0 && (
        <Alert type="warning" showIcon title={t('sso.rules.noProviders')} />
      )}
      {loaded && loadErr && <Alert type="error" showIcon title={loadErr} />}
      <ConfigProvider componentDisabled={saving}>
      <SortableWrapper
        ids={keys}
        onReorder={(order) => {
          if (saving) return
          setRules(order.map((k) => rules[Number(k)]))
          setDirty(true)
        }}
      >
        <CardTable<RuleTableRow>
          rowKey="_rowKey"
          size="small"
          loading={loading}
          dataSource={tableRows}
          pagination={false}
          components={{ ...sortableTableComponents, ...view.components }}
          columns={view.columns}
          className={view.className}
          tableLayout="fixed"
          // Editable controls need room: the columns' minimum widths set the floor, and below it the
          // table scrolls sideways so each select and input stays usable.
          scroll={{ x: view.scroll.x }}
          locale={{ emptyText: t('sso.rules.empty') }}
        />
      </SortableWrapper>

      <Space style={{ marginTop: 12 }}>
        <Button
          icon={<PlusOutlined />}
          onClick={() => {
            setRules((prev) => [...prev, emptyRule()])
            setDirty(true)
          }}
        >
          {t('sso.rules.add')}
        </Button>
        <Typography.Text type="secondary">{t('sso.rules.orderHint')}</Typography.Text>
      </Space>
      </ConfigProvider>
      <SettingsSaveBar dirty={dirty} saving={saving} onSave={save}
        onDiscard={() => { setRules(savedRules); setDirty(false) }} />
      </LoadGate>
    </div>
  )
}
