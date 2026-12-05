import { markDraft } from '../../lib/pendingDrafts'
import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { Modal } from 'antd'
import { useBlocker } from 'react-router'
import { useTranslation } from 'react-i18next'

type DraftState = { dirty: boolean; saving: boolean; ignoreQuery?: string }
export interface PendingOptions {
  /** Query keys that belong to something beside the draft (a list's search, sort, page). Changing only these is not leaving the draft. */
  ignoreQuery?: readonly string[]
}

/** Whether going from one address to another leaves a draft that ignores the given query keys. */
function leaves(draft: DraftState, from: { pathname: string; search: string }, to: { pathname: string; search: string }) {
  if (from.pathname !== to.pathname) return true
  if (!draft.ignoreQuery) return from.search !== to.search
  const ignored = draft.ignoreQuery.split(',')
  const rest = (search: string) => {
    const params = new URLSearchParams(search)
    ignored.forEach((key) => params.delete(key))
    params.sort()
    return params.toString()
  }
  return rest(from.search) !== rest(to.search)
}
const DraftRegistry = createContext<((id: string, state: DraftState | null) => void) | null>(null)

/** Register only pending state; credentials and draft values never leave the editor. */
export function usePendingSettings(dirty: boolean, saving = false, options?: PendingOptions) {
  const register = useContext(DraftRegistry)
  const id = useId()
  const ignoreQuery = options?.ignoreQuery?.length ? [...options.ignoreQuery].join(',') : undefined
  useEffect(() => {
    register?.(id, { dirty, saving, ignoreQuery })
    return () => register?.(id, null)
  }, [register, id, dirty, saving, ignoreQuery])
  useEffect(() => {
    markDraft(id, dirty)
    return () => markDraft(id, false)
  }, [id, dirty])
  useEffect(() => {
    if (!dirty && !saving) return
    const preventUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload', preventUnload)
    return () => window.removeEventListener('beforeunload', preventUnload)
  }, [dirty, saving])
}

export default function AdminDraftBoundary({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const [drafts, setDrafts] = useState<Record<string, DraftState>>({})
  // The same registry, kept where the navigation blocker can read it at once. A page that saves and
  // then leaves clears its draft and navigates in one commit; state would not have been rendered into
  // the blocker yet, and the blocker would ask about a draft that no longer exists.
  const latest = useRef<Record<string, DraftState>>({})
  const register = useCallback((id: string, state: DraftState | null) => {
    const current = latest.current
    if (!state) {
      if (!(id in current)) return
      const next = { ...current }
      delete next[id]
      latest.current = next
    } else {
      if (current[id]?.dirty === state.dirty && current[id]?.saving === state.saving && current[id]?.ignoreQuery === state.ignoreQuery) return
      latest.current = { ...current, [id]: state }
    }
    setDrafts(latest.current)
  }, [])
  const states = useMemo(() => Object.values(drafts), [drafts])
  const saving = states.some((draft) => draft.saving)
  const blocker = useBlocker(({ currentLocation, nextLocation }) =>
    Object.values(latest.current).some((draft) => (draft.dirty || draft.saving) && leaves(draft, currentLocation, nextLocation)))
  return (
    <DraftRegistry value={register}>
      {children}
      <Modal open={blocker.state === 'blocked'} title={t('manage.leaveTitle')}
        okText={t('manage.leave')} cancelText={t('manage.stay')}
        okButtonProps={{ danger: true, disabled: saving }}
        onCancel={() => { if (blocker.state === 'blocked') blocker.reset() }}
        onOk={() => { if (!saving && blocker.state === 'blocked') blocker.proceed() }}>
        {t(saving ? 'manage.saveInProgress' : 'manage.leaveDescription')}
      </Modal>
    </DraftRegistry>
  )
}
