import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { App, Card, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import { useLoadFailure } from '../../lib/useOnReconnect'
import type { LoadOpts } from '../../lib/loadFailure'
import type { UserGroupRow } from '../../api/types'
import LoadGate from '../../components/LoadGate'
import ScopeFold from './ScopeFold'
import OrgUnitPicker from './OrgUnitPicker'
import { confirmLeave } from './useLeaveGuard'

type Entry = { id: number; name: string; is_default: boolean; parent_id: number }

export interface OUPolicyEditorProps<E extends Entry> {
  entry: E
  entries: Map<number, E>
  defaultId: number
  onSaved: () => void
  onDirtyChange: (dirty: boolean) => void
}

// A per-OU policy as a section of its own: the OU tree on the left, the chosen OU's editor on the
// right, a confirmation before an unsaved draft is dropped. `url` answers {groups: E[]}; `draftKey`
// names the values an editor's draft was made from, so a changed answer starts a fresh one.
export default function OUPolicyConsole<E extends Entry>({ title, hint, url, draftKey, editor }: {
  title: string
  hint: string
  url: string
  draftKey: (entry: E) => unknown
  editor: (props: OUPolicyEditorProps<E> & { key: string }) => ReactNode
}) {
  const { t } = useTranslation()
  const { failure, retryKey } = useLoadFailure()
  const { message, modal } = App.useApp()
  const [groups, setGroups] = useState<UserGroupRow[]>([])
  const [entries, setEntries] = useState<E[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [selectedId, setSelectedId] = useState<number | null>(null)

  const load = useCallback(async (opts?: LoadOpts) => {
    setError('')
    let settled = true
    try {
      const [g, p] = await Promise.all([
        api.get<{ groups: UserGroupRow[] }>('/api/admin/groups'),
        api.get<{ groups: E[] }>(url),
      ])
      setGroups(g?.groups ?? [])
      setEntries(p?.groups ?? [])
    } catch (e) {
      const text = failure(e, opts)
      if (text === null) settled = !!opts?.quiet
      else setError(text)
    } finally {
      if (settled) setLoading(false)
    }
  }, [failure, url])
  useEffect(() => {
    void load()
  }, [load, retryKey])

  // Whether the open editor holds an unsaved draft; switching to another OU would drop it.
  const editorDirty = useRef(false)
  const setEditorDirty = useCallback((d: boolean) => {
    editorDirty.current = d
  }, [])
  const requestSelect = (id: number) => {
    if (!editorDirty.current) {
      setSelectedId(id)
      return
    }
    confirmLeave(modal, t, () => setSelectedId(id))
  }

  const byId = useMemo(() => new Map(entries.map((e) => [e.id, e])), [entries])
  const selected = (selectedId !== null ? byId.get(selectedId) : undefined) ?? entries.find((e) => e.is_default) ?? entries[0]

  return (
    <Card title={title} extra={<Typography.Text type="secondary">{hint}</Typography.Text>}>
      <LoadGate loading={loading} error={error} onRetry={load}>
        <div className="rp-reader-export-policy">
          <ScopeFold label={selected?.name ?? t('ou.title')}>
            {(fold) => <OrgUnitPicker
              collapsible={false}
              mode="manage"
              groups={groups}
              unassigned={0}
              scoped
              onScopedChange={() => {}}
              selected={selected ? [selected.id] : []}
              onManage={() => {}}
              onSelect={(ids) => {
                if (ids[0] && ids[0] !== selected?.id) requestSelect(ids[0])
              }}
              onPick={fold}
            />}
          </ScopeFold>
          {selected && editor({
            // A fresh draft for each OU, and again whenever the server's answer for it changes.
            key: `${selected.id}:${JSON.stringify(draftKey(selected))}`,
            entry: selected,
            entries: byId,
            defaultId: entries.find((e) => e.is_default)?.id ?? 0,
            onDirtyChange: setEditorDirty,
            onSaved: () => {
              message.success(t('common.saved'))
              void load({ quiet: true })
            },
          })}
        </div>
      </LoadGate>
    </Card>
  )
}
