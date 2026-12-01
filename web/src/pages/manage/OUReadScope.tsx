import { useEffect, useState } from 'react'
import { Space, Tag, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'

// Read-only line under an OU's read-scope switch: what its members can read once the switch is in
// force. The grants themselves are edited on the version list (the Global scope of the same page);
// this only shows their effect here, resolved by the server nearest-wins (ou_effective).

const VISIBILITY = { owner: 'versions.visOwner', group: 'versions.visGroup', all: 'versions.visAll' } as const

interface Listing {
  versions: { name: string; label: string; visibility: keyof typeof VISIBILITY }[] | null
  groups: { principal: string; name: string }[] | null
  ou_effective?: Record<string, { versions: string[] | null; source_ou: number }>
}

export default function OUReadScope({ ouId, restricted }: { ouId: number; restricted: boolean }) {
  const { t } = useTranslation()
  const [listing, setListing] = useState<Listing | null>(null)
  useEffect(() => {
    let live = true
    api.get<Listing>('/api/admin/versions').then((v) => { if (live) setListing(v) }).catch(() => {})
    return () => { live = false }
  }, [ouId])

  const secondary = { fontSize: 12 } as const
  if (!restricted) return <Typography.Text type="secondary" style={secondary}>{t('ou.readAllNow')}</Typography.Text>
  if (!listing) return null
  const effective = listing.ou_effective?.[String(ouId)]
  const names = effective?.versions ?? []
  const versions = (listing.versions ?? []).filter((v) => names.includes(v.name))
  if (versions.length === 0) return <Typography.Text type="warning" style={secondary}>{t('ou.readVersionsNone')}</Typography.Text>
  const source = (listing.groups ?? []).find((g) => g.principal === `g:${effective?.source_ou}`)?.name ?? ''
  return (
    <Space orientation="vertical" size={4}>
      <Typography.Text>{t('ou.readVersions')}</Typography.Text>
      <Space size={[4, 4]} wrap>
        {versions.map((v) => (
          <Tag key={v.name}>{v.label || v.name}<span style={{ opacity: 0.65 }}> · {t(VISIBILITY[v.visibility] ?? v.visibility)}</span></Tag>
        ))}
      </Space>
      <Typography.Text type="secondary" style={secondary}>
        {effective?.source_ou === ouId ? t('ou.readVersionsOwn') : t('ou.readVersionsFrom', { ou: source })}
        {' '}{t('ou.editGrantsHint')}
      </Typography.Text>
    </Space>
  )
}
