import { useEffect, useRef, useState } from 'react'
import { Select } from 'antd'
import { useTranslation } from 'react-i18next'
import { api, qs } from '../api/client'
import type { DirectorySearchResp } from '../api/types'

// A single-principal select for "act as / preview as" controls. The directory can be far larger
// than any list a page could hold, so it searches the server as the person types instead of
// offering every OU and account up front.

export interface PrincipalSearchSelectProps {
  /** The chosen principal, `g:<id>` / `u:<name>`; undefined when cleared. */
  value?: string
  onChange: (principal: string | undefined) => void
  placeholder?: string
  /** Offer the Default OU too. */
  allowDefaultOU?: boolean
  style?: React.CSSProperties
}

interface Opt {
  value: string
  label: string
}

const DEBOUNCE_MS = 250

export default function PrincipalSearchSelect({ value, onChange, placeholder, allowDefaultOU = false, style }: PrincipalSearchSelectProps) {
  const { t } = useTranslation()
  const [options, setOptions] = useState<Opt[]>([])
  const [picked, setPicked] = useState<Opt | undefined>()
  const [busy, setBusy] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const seq = useRef(0)
  useEffect(() => () => clearTimeout(timer.current), [])

  const search = (q: string) => {
    clearTimeout(timer.current)
    const text = q.trim()
    const mine = ++seq.current
    if (!text) {
      setOptions([])
      setBusy(false)
      return
    }
    setBusy(true)
    timer.current = setTimeout(() => {
      api
        .get<DirectorySearchResp>(`/api/directory/search${qs({ q: text, users: 1 })}`)
        .then((r) => {
          if (mine !== seq.current) return
          const ous = r.ous
            .filter((o) => allowDefaultOU || !o.isDefault)
            .map((o) => ({ value: o.principal, label: [...o.path.filter((n) => n !== o.name), o.name].join(' / ') }))
          const users = r.users.map((m) => ({
            value: m.principal,
            label: m.display && m.display !== m.username ? `${m.display} (${m.username})` : m.username,
          }))
          setOptions([...ous, ...users])
          setBusy(false)
        })
        .catch(() => {
          if (mine === seq.current) setBusy(false)
        })
    }, DEBOUNCE_MS)
  }

  return (
    <Select<string, Opt>
      showSearch={{ filterOption: false, onSearch: search }}
      allowClear
      labelInValue={false}
      loading={busy}
      style={style}
      placeholder={placeholder}
      notFoundContent={busy ? t('common.loading') : t('recipient.noMatches')}
      value={value && picked?.value === value ? picked.value : value}
      options={picked && !options.some((o) => o.value === picked.value) ? [picked, ...options] : options}
      onChange={(v, opt) => {
        setPicked(v ? (opt as Opt) : undefined)
        onChange(v || undefined)
      }}
    />
  )
}
