import { describe, expect, it } from 'vitest'

// An import names a module without its extension, and a case-insensitive file system (macOS, Windows)
// matches it whatever the case. So `./OperationSteps` beside `operationSteps.ts` and `OperationSteps.tsx`
// resolved to the .ts file there and to the .tsx file on Linux: CI passed while the type check, the
// manage-page tests and the dev server broke on a developer's Mac. Two modules in one folder must not
// share a name that differs only in case, and neither may a module and a folder's index, which
// `./foo` reaches as well.

const files = Object.keys(import.meta.glob('./**/*.{ts,tsx,js,jsx}'))

describe('module names', () => {
  it('never differ only in case within a folder', () => {
    const byKey = new Map<string, Set<string>>()
    for (const file of files) {
      const stem = file.replace(/\.(ts|tsx|js|jsx)$/, '').replace(/\/index$/, '')
      const key = stem.toLowerCase()
      byKey.set(key, (byKey.get(key) ?? new Set()).add(stem))
    }
    const clashes = [...byKey.values()].filter((stems) => stems.size > 1).map((stems) => [...stems].sort().join(' / '))
    expect(clashes).toEqual([])
  })
})
