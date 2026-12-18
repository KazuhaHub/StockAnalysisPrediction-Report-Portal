import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const read = (p: string) => readFileSync(new URL(p, import.meta.url), 'utf8')

// The create and edit pages are routes of their own under the tokens page (they replaced a dialog), so the
// console's rail keeps Tokens selected and the draft guard of the console shell applies to them.
describe('token pages are routed', () => {
  const app = read('../../App.tsx')
  it('registers the create and edit routes inside the manage layout', () => {
    expect(app).toMatch(/<Route path="tokens" element=\{<TokensPage \/>\} \/>/)
    expect(app).toMatch(/<Route path="tokens\/new" element=\{<TokenEditorPage \/>\} \/>/)
    expect(app).toMatch(/<Route path="tokens\/:id\/edit" element=\{<TokenEditorPage \/>\} \/>/)
    expect(app).toMatch(/const TokenEditorPage = lazyRetry\(\(\) => import\('\.\/pages\/manage\/TokenEditorPage'\)\)/)
  })
  it('sends the list page to them rather than opening a dialog', () => {
    const list = read('./TokensPage.tsx')
    expect(list).toContain('/manage/tokens/new')
    expect(list).toMatch(/\/manage\/tokens\/\$\{[^}]+\}\/edit/)
    expect(list).not.toContain('<Modal')
  })
  it('registers its unsaved form with the console draft guard', () => {
    expect(read('./TokenEditorPage.tsx')).toContain('usePendingSettings(')
  })
})
