import { useEffect, useState } from 'react'
import { Alert, App, Button, ConfigProvider, Form, Input, Select, Space, Tag, Typography } from 'antd'
import { DeleteOutlined, EditOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import SideDrawer from '../../components/SideDrawer'
import Confirm from '../../components/Confirm'
import { api, errText } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import LoadGate from '../../components/LoadGate'
import SettingsSaveBar from './SettingsSaveBar'
import { usePendingSettings } from './AdminDraftBoundary'
import { PolicyPage } from './OUPolicyWorkspace'
import CardTable from '../../components/CardTable'
import { useTableView } from '../../components/TableView'
import type { ColumnsType } from 'antd/es/table'
import { notifyError } from '../../lib/notify'
import { confirmLeave } from './useLeaveGuard'
import { grantInheritance, type GrantOU } from './versionGrantTree'
import RecipientPicker from '../../components/RecipientPicker'
import { usePrincipalNames } from '../../components/useRecipientDirectory'

interface VersionRow {
  name: string
  label: string
  ord: number
  visibility: 'owner' | 'group' | 'all'
  grants: string[]
  is_default: boolean
  reports: number
}
interface Principal { principal: string; name: string; restricted?: boolean; display?: string; parent_id?: number }
const VISIBILITY = { owner: 'versions.visOwner', group: 'versions.visGroup', all: 'versions.visAll' } as const

// Grants decide who may read an edition; visibility decides whose reports those readers see.
// Both are edited as one explicit draft so moving focus cannot publish an access change.
export default function VersionsPage() {
  return <PolicyPage section="access"><VersionRegistry /></PolicyPage>
}

function VersionRegistry() {
  const { t } = useTranslation()
  const { catchLoad, retryKey } = useLoadFailure()
  const { message, modal } = App.useApp()
  const [versions, setVersions] = useState<VersionRow[]>([])
  const [groups, setGroups] = useState<Principal[]>([])
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [query, setQuery] = useState('')
  const [original, setOriginal] = useState<VersionRow | null>(null)
  const [draft, setDraft] = useState<VersionRow | null>(null)
  const [adding, setAdding] = useState(false)
  const [saving, setSaving] = useState(false)
  const [nameError, setNameError] = useState('')
  const dirty = draft !== null && JSON.stringify(draft) !== JSON.stringify(original)
  usePendingSettings(dirty, saving)

  const load = (opts?: LoadOpts) => {
    setLoading(true)
    setLoadErr('')
    return api.get<{ versions: (Omit<VersionRow, 'grants'> & { grants: string[] | null })[]; groups: Principal[] }>('/api/admin/versions')
      .then((result) => {
        setVersions((result.versions ?? []).map((version) => ({ ...version, grants: version.grants ?? [] })))
        setGroups(result.groups ?? [])
        setLoaded(true)
      })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setLoadErr, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const open = (version?: VersionRow) => {
    const value: VersionRow = version ? { ...version, grants: [...version.grants] } : {
      name: '', label: '', ord: versions.length, visibility: 'owner', grants: [], is_default: false, reports: 0,
    }
    setOriginal(value)
    setDraft(value)
    setAdding(!version)
    setNameError('')
  }
  const close = () => {
    if (saving) return
    if (!dirty) { setDraft(null); return }
    confirmLeave(modal, t, () => setDraft(null))
  }
  const save = async () => {
    if (!draft) return
    const name = draft.name.trim()
    if (!name) { setNameError(t('versions.nameRequired')); return }
    if (adding && versions.some((version) => version.name === name)) {
      setNameError(t('versions.nameExists'))
      return
    }
    setSaving(true)
    try {
      await api.post('/api/admin/versions', { name, label: draft.label, ord: draft.ord,
        visibility: draft.visibility, grants: draft.grants })
      message.success(t('versions.saved'))
      setDraft(null)
      await load({ quiet: true })
    } catch (error) { notifyError(errText(error, t)) }
    finally { setSaving(false) }
  }
  const remove = async (name: string) => {
    try { await api.del(`/api/admin/versions/${encodeURIComponent(name)}`); await load({ quiet: true }) }
    catch (error) { notifyError(errText(error, t)) }
  }
  const patch = (changes: Partial<VersionRow>) => setDraft((value) => value ? { ...value, ...changes } : value)
  // The OU tree below is only for saying what a grant reaches; picking goes through the directory.
  const ous: GrantOU[] = groups.map((group) => ({ ...group, parent_id: group.parent_id ?? 0 }))
  const draftOUs = draft ? draft.grants.filter((principal) => principal.startsWith('g:')) : []
  const otherGrants: Record<string, string[]> = {}
  for (const version of versions) {
    if (!adding && version.name === original?.name) continue
    for (const principal of version.grants) (otherGrants[principal] ??= []).push(version.label || version.name)
  }
  const reach = grantInheritance(draftOUs, ous, otherGrants)
  const groupNames = new Map(groups.map((group) => [group.principal, group.name]))
  const userName = usePrincipalNames(versions.flatMap((version) => version.grants).filter((principal) => !principal.startsWith('g:')))
  const nameOf = (principal: string) => groupNames.get(principal) ?? userName(principal)
  const filtered = versions.filter((version) => [version.name, version.label].join(' ').toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()))

  const cols: ColumnsType<VersionRow> = [
    { key: 'name', title: t('versions.name'), width: 240, minWidth: 160, render: (_, version) => <Space orientation="vertical" size={2}>
      <Space wrap size={4}><Typography.Text strong>{version.label || version.name}</Typography.Text>
        {version.is_default && <Tag>{t('versions.default')}</Tag>}</Space>
      <Typography.Text type="secondary" code>{version.name}</Typography.Text>
    </Space> },
    { key: 'visibility', title: t('versions.visibility'), dataIndex: 'visibility', width: 140, minWidth: 100, render: (value: VersionRow['visibility']) => t(VISIBILITY[value] ?? value) },
    { key: 'grants', title: t('versions.grants'), width: 260, minWidth: 140, render: (_, version) => <Typography.Text type={version.grants.length ? undefined : 'secondary'}>
      {version.grants.map(nameOf).join(', ') || t('versions.noGrants')}
    </Typography.Text> },
    { key: 'reports', title: t('versions.reportCount'), dataIndex: 'reports', width: 90, minWidth: 70 },
    { key: 'actions', title: '', width: 100, minWidth: 84, fixed: 'right', align: 'right', render: (_, version) => <Space size={4}>
      <Button size="small" icon={<EditOutlined />} aria-label={t('common.edit')} onClick={() => open(version)} />
      {!version.is_default && <Confirm title={t('versions.deleteConfirm')} onConfirm={() => remove(version.name)} okText={t('versions.deleteAction')}>
        <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} />
      </Confirm>}
    </Space> },
  ]
  const view = useTableView('versions', cols, ['name', 'actions'])

  return (
    <LoadGate loading={loading && !loaded} error={!loaded ? loadErr : undefined} onRetry={load}>
      <div className="rp-admin-list-page">
        {loaded && loadErr && <Alert type="error" title={loadErr} showIcon />}
        <Typography.Paragraph type="secondary">{t('versions.desc')}</Typography.Paragraph>
        <div className="rp-admin-list-toolbar">
          <Input allowClear prefix={<SearchOutlined />} aria-label={t('versions.search')} placeholder={t('versions.search')}
            value={query} onChange={(event) => setQuery(event.target.value)} style={{ maxWidth: 360 }} />
          <Button type="primary" icon={<PlusOutlined />} aria-label={t('versions.add')} onClick={() => open()}>{t('versions.add')}</Button>
        </div>
        <CardTable<VersionRow> rowKey="name" dataSource={filtered} loading={loading} columns={view.columns} components={view.components}
          className={view.className} tableLayout="fixed" scroll={{ x: view.scroll.x }}
          filtered={!!query.trim()} onClearFilters={() => setQuery('')}
          pagination={{ pageSize: 12, hideOnSinglePage: true, showSizeChanger: false }} />
      </div>
      <SideDrawer open={draft !== null} title={t(adding ? 'versions.add' : 'versions.title')} onClose={close} size={560}
        className="rp-admin-editor-drawer" destroyOnHidden maskClosable={!saving} closable={!saving}
        footer={<SettingsSaveBar dirty={dirty} saving={saving} onSave={save}
          onDiscard={() => { setDraft(original); setNameError('') }} />}>
        {draft && <ConfigProvider componentDisabled={saving}>
          <Form layout="vertical">
            {draft.is_default && <Alert type="info" showIcon title={t('versions.defaultHint')} />}
            <Form.Item label={t('versions.name')} validateStatus={nameError ? 'error' : undefined} help={nameError || undefined} required>
              <Input aria-label={t('versions.name')} value={draft.name} disabled={!adding || saving}
                onChange={(event) => { patch({ name: event.target.value }); setNameError('') }} />
            </Form.Item>
            <Form.Item label={t('versions.label')}>
              <Input aria-label={t('versions.label')} value={draft.label} onChange={(event) => patch({ label: event.target.value })} />
            </Form.Item>
            <Form.Item label={t('versions.visibility')}>
              <Select aria-label={t('versions.visibility')} value={draft.visibility} onChange={(value) => patch({ visibility: value })}
                options={Object.entries(VISIBILITY).map(([value, label]) => ({ value, label: t(label) }))} />
            </Form.Item>
            <Typography.Paragraph type="secondary">{t('versions.grantsHint')}</Typography.Paragraph>
            <Form.Item label={t('versions.grants')}>
              {/* Nearest: a grant resolves at the nearest unit that has one, so choosing an OU implies
                  nothing about the units beneath it; the summary under the field says what it reaches. */}
              <RecipientPicker
                mode="nearest"
                allowDefaultOU
                value={draft.grants}
                onChange={(grants) => patch({ grants })}
                hint={<Space orientation="vertical" size={2}>
                  <span>{t('versions.grantOUsHint')}</span>
                  {reach.inherits.length > 0 && <span>{t('versions.inheritsTo', { list: reach.inherits.join('、') })}</span>}
                  {reach.stopped.length > 0 && <Typography.Text type="warning" style={{ fontSize: 'inherit' }}>{t('versions.ownGrantStops', { list: reach.stopped.join('、') })}</Typography.Text>}
                  <span>{t('versions.grantUsersHint')}</span>
                </Space>}
                modalNote={<Space orientation="vertical" size={2}>
                  <span>{t('versions.grantOUsHint')}</span>
                  <span>{t('versions.grantUsersHint')}</span>
                </Space>}
              />
            </Form.Item>
          </Form>
        </ConfigProvider>}
      </SideDrawer>
    </LoadGate>
  )
}
