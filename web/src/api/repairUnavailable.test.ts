import { describe, it, expect } from 'vitest'
import { ApiError, errText } from './client'
import en from '../locales/en-US.json'
import zhCN from '../locales/zh-CN.json'
import zhTW from '../locales/zh-TW.json'

// A repair the server refuses because a roll back is the way back answers 409 app_platform_repair_unavailable. The
// notice is the locale's own text, not the server's generic wording, in every language.
describe('the repair-unavailable notice', () => {
  const refusal = new ApiError(409, 'application management request could not be completed', 'app_platform_repair_unavailable')
  for (const [name, dict] of Object.entries({ 'en-US': en, 'zh-CN': zhCN, 'zh-TW': zhTW }) as [string, Record<string, string>][]) {
    it(`is shown from ${name}`, () => {
      const t = (k: string) => dict[k] ?? k
      const text = errText(refusal, t)
      expect(text).toBe(dict['err.app_platform_repair_unavailable'])
      expect(text).not.toBe('application management request could not be completed')
    })
  }
})
