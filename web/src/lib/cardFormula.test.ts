import { describe, expect, it } from 'vitest'
import cases from './cardFormulaCases.json'
import { evalFormula, parseFormula, type FormulaEnv } from './cardFormula'

// The same table internal/cardformula runs: a formula the server accepts must mean the same thing
// here, where it is evaluated (ADR 0052 section 4).
describe('card formulas: shared cases', () => {
  const types = cases.types as Record<string, string>
  it('loads the shared table', () => {
    expect(cases.cases.length).toBeGreaterThanOrEqual(40)
  })
  for (const c of cases.cases as Array<{
    formula: string
    refs?: string[]
    text?: boolean
    env?: Record<string, number | string>
    value?: number | string | null
    error?: string
    pos?: number
  }>) {
    it(JSON.stringify(c.formula), () => {
      const r = parseFormula(c.formula, types)
      if (c.error) {
        expect(r.ok).toBe(false)
        if (!r.ok) expect([r.error.code, r.error.pos]).toEqual([c.error, c.pos])
        return
      }
      expect(r.ok).toBe(true)
      if (!r.ok) return
      expect(r.formula.refs).toEqual(c.refs ?? [])
      expect(r.formula.text).toBe(!!c.text)
      const got = evalFormula(r.formula, (c.env ?? {}) as FormulaEnv)
      if (c.value === null) expect(got).toBeNull()
      else if (typeof c.value === 'string') expect(got).toBe(c.value)
      else {
        expect(typeof got).toBe('number')
        expect(Math.abs((got as number) - (c.value as number))).toBeLessThan(1e-12)
      }
    })
  }
})
