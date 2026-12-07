import { describe, expect, it } from 'vitest'
import { LAUNCHER_MAX_COLUMNS, launcherColumns } from './launcherGrid'

describe('launcherColumns', () => {
  it('never exceeds the row limit, whatever the tile count', () => {
    for (const n of [3, 4, 5, 6, 9, 20]) expect(launcherColumns(n)).toBe(LAUNCHER_MAX_COLUMNS)
  })
  it('uses as many columns as there are tiles when there are fewer than the limit', () => {
    expect(launcherColumns(1)).toBe(1)
    expect(launcherColumns(2)).toBe(2)
    expect(launcherColumns(0)).toBe(1)
  })
})
