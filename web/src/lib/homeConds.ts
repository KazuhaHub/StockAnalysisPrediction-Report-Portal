import type { Group } from '../api/types'
import type { PreparedCards } from './cardFields'
import { LIVE } from './cardFormula'
import { liveSortValue, quoteKey } from './homeSort'
import type { CardQuote } from './useHomeQuotes'

// Field conditions of a home view (ADR 0055 section 2): a card item compared with a number, or an
// enum item checked against a list. A condition on a stored item runs on the server over the whole
// feed; one on a live-derived item (the price, the change, or a formula reading `live`) runs here,
// over the live range.

export type NumberOp = 'gt' | 'gte' | 'lt' | 'lte' | 'eq'
export type ListOp = 'in' | 'nin'
export type CondOp = NumberOp | ListOp
export const NUMBER_OPS: NumberOp[] = ['gt', 'gte', 'lt', 'lte', 'eq']
export const LIST_OPS: ListOp[] = ['in', 'nin']
export const OP_SIGN: Record<CondOp, string> = { gt: '>', gte: '≥', lt: '<', lte: '≤', eq: '=', in: '∈', nin: '∉' }

export interface HomeCond {
  /** A card item id, or `price` / `change` (the price item's two columns). */
  item: string
  op: CondOp
  /** A decimal number for the number operators (a percent item in percent), a list for in / nin. */
  v: string | string[]
}

export const MAX_CONDS = 20
const MAX_VALUES = 50
const ITEM = /^[a-z0-9_-]{1,32}$/
const NUMBER = /^-?\d+(\.\d+)?$/
const isListOp = (op: string): op is ListOp => (LIST_OPS as string[]).includes(op)
const isNumberOp = (op: string): op is NumberOp => (NUMBER_OPS as string[]).includes(op)

/** A condition as stored, or null when the value is not one. */
/** An entered number as a condition value: plain decimals (String() would give 1e-7), or null. */
export function condNumber(n: number): string | null {
  if (!Number.isFinite(n)) return null
  const s = n.toLocaleString('en-US', { useGrouping: false, maximumFractionDigits: 20 })
  return NUMBER.test(s) ? s : null
}

export function readCond(raw: unknown): HomeCond | null {
  if (!raw || typeof raw !== 'object') return null
  const c = raw as Record<string, unknown>
  if (typeof c.item !== 'string' || !ITEM.test(c.item) || typeof c.op !== 'string') return null
  if (isNumberOp(c.op)) return typeof c.v === 'string' && NUMBER.test(c.v) ? { item: c.item, op: c.op, v: c.v } : null
  if (!isListOp(c.op) || !Array.isArray(c.v)) return null
  const v = c.v.filter((x): x is string => typeof x === 'string' && x !== '').slice(0, MAX_VALUES)
  return v.length ? { item: c.item, op: c.op, v } : null
}

/** The address-bar form: `item:op:value`, a list written as JSON. */
export function condToParam(c: HomeCond): string {
  return `${c.item}:${c.op}:${Array.isArray(c.v) ? JSON.stringify(c.v) : c.v}`
}

export function condFromParam(s: string): HomeCond | null {
  const a = s.indexOf(':')
  const b = a < 0 ? -1 : s.indexOf(':', a + 1)
  if (b < 0) return null
  const item = s.slice(0, a)
  const op = s.slice(a + 1, b)
  const raw = s.slice(b + 1)
  if (isListOp(op)) {
    try {
      return readCond({ item, op, v: JSON.parse(raw) })
    } catch {
      return null
    }
  }
  return readCond({ item, op, v: raw })
}

export type CondKind =
  | { kind: 'number'; percent: boolean; digits: number; live: boolean }
  | { kind: 'enum'; values: string[]; live: boolean }

/** What a condition on an item compares, or null when the item cannot carry one here. */
export function condKind(item: string, cards: PreparedCards): CondKind | null {
  if (item === 'price') return cards.quote ? { kind: 'number', percent: false, digits: 2, live: true } : null
  if (item === 'change') return cards.quote ? { kind: 'number', percent: true, digits: 2, live: true } : null
  const p = cards.items.find((x) => x.item.id === item)
  if (!p) return null
  const live = p.formula.refs.includes(LIVE)
  if (p.item.text) {
    const values = p.formula.refs.length === 1 ? cards.keys[p.formula.refs[0]]?.enumValues : undefined
    return values?.length ? { kind: 'enum', values: values.map((e) => e.v), live } : null
  }
  const format = p.item.format ?? 'number'
  if (format === 'text') return null
  const digits = p.item.digits ?? (format === 'percent' ? 1 : 2)
  return { kind: 'number', percent: format === 'percent', digits, live }
}

export const condIsLive = (c: HomeCond, cards: PreparedCards) => !!condKind(c.item, cards)?.live

function roundHalfAway(x: number, digits: number): number {
  const f = 10 ** digits
  return (x < 0 ? -1 : 1) * (Math.floor(Math.abs(x) * f + 0.5) / f)
}

/**
 * Whether one value passes a condition. A number is compared as the card prints it (a percent item
 * in percent, rounded to its digits). A missing value fails every test but "not one of".
 */
export function testCond(c: HomeCond, value: number | string | null, cards: PreparedCards): boolean {
  if (Array.isArray(c.v)) {
    const has = value !== null && c.v.includes(String(value))
    return c.op === 'nin' ? !has : has
  }
  if (value === null || typeof value !== 'number') return false
  const k = condKind(c.item, cards)
  // The change arrives as the vendor's percentage already; a percent item is a ratio.
  const scaled = k?.kind === 'number' && k.percent && c.item !== 'change' ? value * 100 : value
  const shown = k?.kind === 'number' ? roundHalfAway(scaled, k.digits) : scaled
  const want = Number(c.v)
  switch (c.op) {
    case 'gt':
      return shown > want
    case 'gte':
      return shown >= want
    case 'lt':
      return shown < want
    case 'lte':
      return shown <= want
    default:
      return shown === want
  }
}

/** The live range narrowed by the view's live conditions, in its own order. */
export function filterGroupsLive(
  groups: Group[],
  conds: HomeCond[],
  cards: PreparedCards,
  quotes: ReadonlyMap<string, CardQuote>,
  answered: boolean,
): Group[] {
  const live = conds.filter((c) => condIsLive(c, cards))
  if (!live.length) return groups
  return groups.filter((g) => {
    const quote = quotes.get(quoteKey(g))
    return live.every((c) => {
      const key = c.item === 'price' || c.item === 'change' ? c.item : `item:${c.item}`
      let v = liveSortValue(g, key, cards, quote, answered)
      // The price compares in yuan, as printed; the quote carries 分.
      if (c.item === 'price' && typeof v === 'number') v = v / 100
      return testCond(c, v, cards)
    })
  })
}
