import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from '@testing-library/react'
import ReadQuotaNotice from './ReadQuotaNotice'
import { noteReadQuota } from '../lib/readQuota'
import { getNotifications, resetNotifications } from '../lib/notify'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, o?: unknown) => (o ? `${k}:${JSON.stringify(o)}` : k) }) }))

afterEach(() => {
  resetNotifications()
  localStorage.clear()
})

describe('ReadQuotaNotice', () => {
  it('raises one notification a day however many responses carry the header', () => {
    render(<ReadQuotaNotice user="alice" />)
    noteReadQuota('240/300')
    expect(getNotifications().map((n) => n.title)).toEqual(['readQuota.near:{"used":240,"limit":300}'])
    resetNotifications()
    noteReadQuota('241/300')
    expect(getNotifications()).toHaveLength(0)
  })

  it('stops listening when unmounted', () => {
    render(<ReadQuotaNotice user="bob" />).unmount()
    noteReadQuota('240/300')
    expect(getNotifications()).toHaveLength(0)
  })
})
