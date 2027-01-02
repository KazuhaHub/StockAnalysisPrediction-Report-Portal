import { describe, expect, it } from 'vitest'

const sources = import.meta.glob('./**/*.tsx', {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

const production = Object.entries(sources).filter(([path]) => !/\.test\.tsx$/.test(path))

// antd shows its page-size selector on its own once a table holds more than 50 rows. A
// `pageSize` with no change handler pins the size, so that selector opens, takes a choice and
// changes nothing. A table states its initial size with `defaultPageSize`, or controls the size
// with a handler, or turns the selector off.
describe('table page size', () => {
  it('never pins pageSize without a handler or a hidden size changer', () => {
    const offenders: string[] = []
    for (const [path, source] of production) {
      for (const match of source.matchAll(/pagination=\{\{([\s\S]*?)\}\}/g)) {
        const body = match[1]
        if (!/\bpageSize\s*:/.test(body)) continue
        if (/\bonChange\b|\bonShowSizeChange\b|showSizeChanger\s*:\s*false/.test(body)) continue
        offenders.push(`${path}: ${body.trim().split('\n')[0]}`)
      }
    }
    expect(offenders).toEqual([])
  })
})
