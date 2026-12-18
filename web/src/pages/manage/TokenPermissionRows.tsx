import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Button, Flex, Select, Typography } from 'antd'
import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import Expand from '../../components/Expand'
import type { ScopesInfo } from '../../lib/scopes'
import { levelChoices, resourceChoices, type PermRow, type RowLevel } from './tokenDraft'

const reducedMotion = () => typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
const FOLD_MS = 200

// One line folds open when it is added and folds shut before it is removed. A line that was there when the page
// opened is simply there.
function FoldRow({ fresh, leaving, children }: { fresh: boolean; leaving: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(!fresh)
  useEffect(() => { setOpen(true) }, [])
  return <Expand open={open && !leaving}>{children}</Expand>
}

interface Option { value: string; label: string; disabled: boolean; why?: string }

const renderOption = (t: (key: string) => string) => (option: { data: object }) => {
  const data = option.data as Option
  return (
    <Flex justify="space-between" align="baseline" gap={8} wrap>
      <span>{data.label}</span>
      {data.why && <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t(data.why)}</Typography.Text>}
    </Flex>
  )
}

/**
 * The permission list of an API token, as Cloudflare lays it out: a line per permission, a resource and a level and a
 * remove button, with "Add more" under them. A resource can be on one line only. Which resources and levels this kind of
 * token can hold comes from GET /api/scopes (the backend's registry); a choice that is off says why in the list itself,
 * so a touch screen, which has no hover, reads it too. On a phone the resource takes a line of its own.
 */
export default function TokenPermissionRows({ info, rows, onResource, onLevel, onAdd, onRemove, disabled }: {
  info: ScopesInfo
  rows: PermRow[]
  onResource: (id: string, resource: string) => void
  onLevel: (id: string, level: RowLevel) => void
  onAdd: () => void
  onRemove: (id: string) => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const seen = useRef(new Set(rows.map((r) => r.id)))
  const fresh = (id: string) => !seen.current.has(id)
  useEffect(() => { rows.forEach((r) => seen.current.add(r.id)) }, [rows])
  const [leaving, setLeaving] = useState<string[]>([])
  const remove = (id: string) => {
    if (reducedMotion()) return onRemove(id)
    setLeaving((cur) => [...cur, id])
    setTimeout(() => { onRemove(id); setLeaving((cur) => cur.filter((x) => x !== id)) }, FOLD_MS)
  }
  const option = (c: { value: string; disabled: boolean; why?: string }, label: string): Option => ({ ...c, label })
  return (
    <div className="rp-token-rows">
      {rows.map((row) => {
        const resources = resourceChoices(info, rows, row.id).map((c) => option(c, t(`scopes.resource.${c.value}`)))
        const levels = levelChoices(info, row.resource).map((c) => option(c, t(`scopes.level.${c.value}`)))
        return (
          <FoldRow key={row.id} fresh={fresh(row.id)} leaving={leaving.includes(row.id)}>
            <div className="rp-token-row">
              <Select<string>
                className="rp-token-row__resource"
                aria-label={t('tokens.perm.resource')}
                placeholder={t('tokens.perm.choose')}
                value={row.resource || undefined}
                options={resources}
                optionRender={renderOption(t)}
                virtual={false}
                disabled={disabled}
                onChange={(v) => onResource(row.id, v)}
              />
              <Select<string>
                className="rp-token-row__level"
                aria-label={t('tokens.perm.level')}
                value={row.resource ? row.level : undefined}
                options={levels}
                optionRender={renderOption(t)}
                virtual={false}
                disabled={disabled || !row.resource}
                onChange={(v) => onLevel(row.id, v as RowLevel)}
              />
              <Button className="rp-token-row__remove" type="text" icon={<DeleteOutlined />} aria-label={t('tokens.perm.remove')} disabled={disabled} onClick={() => remove(row.id)} />
              {row.resource && (
                <Typography.Text className="rp-token-row__hint" type="secondary">{t(`scopes.resourceHint.${row.resource}`)}</Typography.Text>
              )}
            </div>
          </FoldRow>
        )
      })}
      <Button type="dashed" icon={<PlusOutlined />} disabled={disabled} onClick={onAdd}>{t('tokens.perm.add')}</Button>
    </div>
  )
}
