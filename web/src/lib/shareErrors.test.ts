import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/client'
import { shareErrCode, shareErrText } from './shareErrors'

const t = ((key: string, values?: Record<string, unknown>) => (key === 'err.share_days' ? `max ${values?.limit}` : key)) as never

describe('shareErrText', () => {
  it('speaks the code with the numbers the refusal carried', () => {
    const e = new ApiError(400, 'x', 'share_days', { limit: 30 })
    expect(shareErrText(e, t)).toBe('max 30')
    expect(shareErrCode(e)).toBe('share_days')
  })
  it('says nothing special for an error without a code', () => {
    expect(shareErrCode(new Error('boom'))).toBe('')
  })
})
