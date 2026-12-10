import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Button, Skeleton, Tag, Tooltip, Typography, theme } from 'antd'
import { ApartmentOutlined, CloseOutlined, PlusOutlined, UserOutlined, WarningOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import type { DirectoryResolveResp } from '../api/types'
import RecipientPickerModal from './RecipientPickerModal'
import {
  hasChildren,
  isOuPrincipal,
  summarize,
  type InfoMap,
  type RecipientInfo,
  type RecipientMode,
} from './recipientPickerLogic'
import { RESOLVE_CHUNK, useDirectoryOus, useReach } from './useRecipientDirectory'

// A form control that picks who something is addressed to: organisational units and, unless the
// field is OU-only, individual accounts. It reads the directory (/api/directory/*) rather than
// taking lists from its page, so every place that addresses people picks them the same way.
//
// `mode` says what choosing an OU means:
//   union    choosing an OU includes its whole subtree (announcements, reports, notification rules);
//            what it already includes is shown locked, and choosing it drops redundant picks.
//   nearest  choosing an OU implies nothing (a grant resolves at the nearest unit that has one),
//            so every unit and account is chosen on its own.
// The value is the list of principals, `g:<id>` / `u:<name>`, in the form the server stores.

export interface RecipientPickerProps {
  value?: string[]
  onChange?: (value: string[]) => void
  mode: RecipientMode
  /** No accounts anywhere: not in the browser, not in search. */
  ouOnly?: boolean
  /** Offer the Default OU as a root unit. Off, its accounts are listed at the root as unassigned. */
  allowDefaultOU?: boolean
  /** The rule for this field, under it. */
  hint?: ReactNode
  /** The rule shown beside the selected list, replacing the generic one for the mode. */
  modalNote?: ReactNode
  /** Say how many people the selection reaches. Defaults to on in union mode. */
  showReach?: boolean
  disabled?: boolean
  id?: string
}

const NONE: string[] = []

export default function RecipientPicker({
  value = NONE,
  onChange,
  mode,
  ouOnly = false,
  allowDefaultOU = false,
  hint,
  modalNote,
  showReach = mode === 'union',
  disabled = false,
  id,
}: RecipientPickerProps) {
  const { t } = useTranslation()
  const { token } = theme.useToken()
  const dir = useDirectoryOus()
  const [infos, setInfos] = useState<InfoMap>({})
  const [resolveFailed, setResolveFailed] = useState(false)
  const [open, setOpen] = useState(false)
  const [mounted, setMounted] = useState(false)
  const requested = useRef(new Set<string>())

  const learn = useCallback((items: RecipientInfo[]) => {
    if (items.length === 0) return
    setInfos((prev) => {
      const next = { ...prev }
      for (const it of items) next[it.principal] = { ...prev[it.principal], ...it }
      return next
    })
  }, [])

  // A different set of values is a fresh attempt: a failure belongs to the set that failed.
  const valueKey = value.join('\n')
  useEffect(() => {
    setResolveFailed(false)
  }, [valueKey])

  // Labels for the values we were given: batched requests (at most RESOLVE_CHUNK each, the server's
  // cap) for what is not yet known.
  useEffect(() => {
    if (resolveFailed) return
    const need = value.filter((p) => !infos[p] && !requested.current.has(p))
    if (need.length === 0) return
    need.forEach((p) => requested.current.add(p))
    const chunks: string[][] = []
    for (let i = 0; i < need.length; i += RESOLVE_CHUNK) chunks.push(need.slice(i, i + RESOLVE_CHUNK))
    chunks.forEach((chunk) => {
      api
        .post<DirectoryResolveResp>('/api/directory/resolve', { principals: chunk })
        .then((r) => {
          const got = new Map((r.items ?? []).map((i) => [i.principal, i as RecipientInfo]))
          // Anything the server left out is as good as missing: say so rather than wait forever.
          learn(chunk.map((p) => got.get(p) ?? { principal: p, kind: isOuPrincipal(p) ? 'group' : 'user', name: '', display: '', path: [], restricted: false, missing: true }))
        })
        .catch(() => {
          chunk.forEach((p) => requested.current.delete(p))
          setResolveFailed(true)
        })
    })
  }, [value, infos, resolveFailed, learn])

  const resolving = !resolveFailed && value.some((p) => !infos[p])
  const pending = value.length > 0 && (resolving || dir.loading)
  const reach = useReach(value, showReach && !pending)

  const remove = (p: string) => onChange?.(value.filter((x) => x !== p))
  const openModal = () => {
    setMounted(true)
    setOpen(true)
  }

  const counts = summarize(value)
  let summary: string | null = null
  if (value.length > 0 && !pending && !resolveFailed) {
    if (showReach && !reach.failed) {
      const count = reach.count ?? '…'
      summary = ouOnly ? t('recipient.summaryOu', { ous: counts.ous, count }) : t('recipient.summary', { ous: counts.ous, users: counts.users, count })
    } else {
      summary = ouOnly ? t('recipient.summaryOuNoReach', { ous: counts.ous }) : t('recipient.summaryNoReach', { ous: counts.ous, users: counts.users })
    }
  }

  const warn = { background: token.colorWarningBg, borderColor: token.colorWarningBorder, color: token.colorWarningText }

  const chip = (p: string) => {
    const info = infos[p]
    if (!info) {
      // Never hide a submitted value because its label could not be fetched: show it as it is stored.
      if (!resolveFailed) return null
      return (
        <Tag key={p} className="rp-recipient-chip" style={warn} data-testid={`recipient-chip-unresolved-${p}`}>
          <WarningOutlined />
          <span className="rp-recipient-chip-name">{p}</span>
          <Button
            type="text"
            size="small"
            className="rp-recipient-chip-x"
            aria-label={t('recipient.remove', { name: p })}
            icon={<CloseOutlined />}
            disabled={disabled}
            onClick={() => remove(p)}
          />
        </Tag>
      )
    }
    const isOu = isOuPrincipal(p)
    const label = (isOu ? info.name : info.display || info.name) || p
    const removeBtn = (
      <Button
        type="text"
        size="small"
        className="rp-recipient-chip-x"
        aria-label={t('recipient.remove', { name: label })}
        icon={<CloseOutlined />}
        disabled={disabled}
        onClick={() => remove(p)}
      />
    )
    if (info.missing) {
      return (
        <Tooltip key={p} title={t('recipient.missingTip')}>
          <Tag className="rp-recipient-chip" style={warn} data-testid={`recipient-chip-missing-${p}`}>
            <WarningOutlined />
            <span className="rp-recipient-chip-name">{label}</span>
            {removeBtn}
          </Tag>
        </Tooltip>
      )
    }
    const where = info.path.join(' / ')
    const tip = isOu ? [...info.path, info.name].join(' / ') : [p.slice(2), where].filter(Boolean).join(' · ')
    const subUnits = mode === 'union' && isOu && dir.loaded && hasChildren(Number(p.slice(2)), dir.ous)
    return (
      <Tooltip key={p} title={tip}>
        <Tag className="rp-recipient-chip">
          {isOu ? <ApartmentOutlined /> : <UserOutlined />}
          <span className="rp-recipient-chip-name">{label}</span>
          {subUnits && <Typography.Text type="secondary" className="rp-recipient-chip-sub">{t('recipient.includesSub')}</Typography.Text>}
          {info.restricted && <Tag color="volcano" className="rp-recipient-chip-tag">{t('recipient.restricted')}</Tag>}
          {removeBtn}
        </Tag>
      </Tooltip>
    )
  }

  return (
    <div id={id} className="rp-recipient">
      <div className="rp-recipient-field">
        {pending ? (
          <span data-testid="recipient-chips-loading">
            <Skeleton.Input active size="small" style={{ width: 160, minWidth: 160 }} />
          </span>
        ) : (
          <>
            {value.map(chip)}
            {value.length === 0 && <Typography.Text type="secondary">{t('recipient.empty')}</Typography.Text>}
          </>
        )}
        {resolveFailed && (
          <Typography.Text type="secondary">
            {t('recipient.resolveFailed')}{' '}
            <Button type="link" size="small" onClick={() => setResolveFailed(false)}>{t('common.retry')}</Button>
          </Typography.Text>
        )}
        <Button type="dashed" size="small" icon={<PlusOutlined />} onClick={openModal} disabled={disabled || pending}>
          {t('recipient.add')}
        </Button>
      </div>
      {hint && <div className="rp-recipient-hint"><Typography.Text type="secondary">{hint}</Typography.Text></div>}
      {summary && <div className="rp-recipient-summary"><Typography.Text>{summary}</Typography.Text></div>}
      {mounted && (
        <RecipientPickerModal
          open={open}
          value={value}
          mode={mode}
          ouOnly={ouOnly}
          allowDefaultOU={allowDefaultOU}
          showReach={showReach}
          note={modalNote}
          dir={dir}
          infos={infos}
          learn={learn}
          onCancel={() => setOpen(false)}
          onCommit={(next) => {
            setOpen(false)
            onChange?.(next)
          }}
          afterClose={() => setMounted(false)}
        />
      )}
    </div>
  )
}
