// The conditions of a filter panel (components/FilterPanel.tsx), apart from any one page: one
// condition per field, each typed as text, a choice, or a date range.

export type FilterOp = 'is' | 'is_not'

export interface FilterCondition<F extends string = string> {
  field: F
  op: FilterOp
  /** Text as typed, the option's value for a choice, `from..to` (civil dates, either end may be empty) for a range. */
  value: string
}

const RANGE_SEPARATOR = '..'

/** A range condition's two ends as civil dates ('' for an open end). */
export function parseDateRange(value: string): [string, string] {
  const at = value.indexOf(RANGE_SEPARATOR)
  if (at < 0) return [value, '']
  return [value.slice(0, at), value.slice(at + RANGE_SEPARATOR.length)]
}

export const formatDateRange = (from: string, to: string) => (from || to ? `${from}${RANGE_SEPARATOR}${to}` : '')
