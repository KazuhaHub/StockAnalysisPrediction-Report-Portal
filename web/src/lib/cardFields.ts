import type { CardFieldValue, CardFormat, CardItem, CardsPayload, FieldTone } from '../api/types'
import { evalFormula, LIVE, parseFormula, type Formula, type FormulaEnv } from './cardFormula'
import type { CardQuote } from './useHomeQuotes'

// Configurable home cards (ADR 0052): what each item of a card shows. The server picks which report
// each value comes from; the formula is evaluated here, because only the page has the live price.

const REPORT_PRICE = 'report_price'

export interface PreparedItem {
  item: CardItem
  formula: Formula
}

export interface PreparedCards {
  /** Whether the price line is shown. */
  quote: boolean
  /** Whether the price line sits above the items (it can be moved below them). */
  quoteFirst: boolean
  /** The formula items, in order. */
  items: PreparedItem[]
  /** Whether the page must ask for prices at all: the price line, or a formula that reads `live`. */
  needsQuotes: boolean
  keys: CardsPayload['keys']
  maxVisible: number
  phoneMax: number
  today: string
}

/**
 * Parses a payload's items once per page. A server that sends none predates the feature and shows
 * what every card always showed: the price line and nothing else. An item whose formula no longer
 * parses against the keys sent is dropped rather than shown broken.
 */
export function prepareCards(p: CardsPayload | undefined): PreparedCards {
  if (!p) return { quote: true, quoteFirst: true, items: [], needsQuotes: true, keys: {}, maxVisible: 4, phoneMax: 2, today: '' }
  const types: Record<string, string> = {}
  for (const [k, v] of Object.entries(p.keys)) types[k] = v.type
  let quote = false
  let quoteFirst = true
  const items: PreparedItem[] = []
  for (const item of p.items) {
    if (item.builtin === 'quote') {
      quote = true
      quoteFirst = items.length === 0
      continue
    }
    const r = parseFormula(item.formula ?? '', types)
    if (r.ok) items.push({ item, formula: r.formula })
  }
  const needsQuotes = quote || items.some((p) => p.formula.refs.includes(LIVE))
  return { quote, quoteFirst, items, needsQuotes, keys: p.keys, maxVisible: p.maxVisible, phoneMax: p.phoneMax, today: p.today }
}

/** How many items a card shows before folding the rest into "+N". */
export function visibleCount(c: PreparedCards, phone: boolean): number {
  return Math.min(c.items.length, phone ? c.phoneMax : c.maxVisible)
}

export type CardItemDisplay =
  | { state: 'pending' }
  | { state: 'none'; reason: 'missing' | 'hidden' }
  | {
      state: 'shown'
      text: string
      tone: FieldTone
      /** `live` was stood in for by the report-date price. */
      fromReport: boolean
      /** The reports the values came from, once each. */
      sources: { r: number; d: string }[]
    }

const DAY_MS = 86_400_000
const dayNumber = (iso: string) => Date.parse(`${iso}T00:00:00Z`) / DAY_MS

type Resolved =
  | { state: 'pending' }
  | { state: 'none'; reason: 'missing' | 'hidden' }
  | { state: 'value'; value: number | string; used: CardFieldValue[]; fromReport: boolean }

function resolveItem(
  c: PreparedCards,
  p: PreparedItem,
  fields: Record<string, CardFieldValue> | undefined,
  quote: CardQuote | undefined,
  quotesAnswered: boolean,
): Resolved {
  const env: FormulaEnv = {}
  const used: CardFieldValue[] = []
  let fromReport = false
  for (const key of p.formula.refs) {
    if (key === LIVE) {
      if (quote && quote.last > 0) {
        // Quotes carry integer fen; formulas, like report fields, speak yuan.
        env[LIVE] = quote.last / 100
        continue
      }
      if (!quotesAnswered) return { state: 'pending' }
      const rp = fields?.[REPORT_PRICE]
      if (!rp) return { state: 'none', reason: 'missing' }
      env[LIVE] = Number(rp.v)
      used.push(rp)
      fromReport = true
      continue
    }
    const v = fields?.[key]
    if (!v) return { state: 'none', reason: 'missing' }
    const type = c.keys[key]?.type
    env[key] = type === 'text' || type === 'enum' || type === 'date' ? v.v : Number(v.v)
    used.push(v)
  }
  const { hide } = p.item
  if (c.today) {
    const today = dayNumber(c.today)
    for (const v of used) {
      if (hide.afterHorizon && v.h && v.h < c.today) return { state: 'none', reason: 'hidden' }
      if (hide.maxAgeDays && today - dayNumber(v.d) > hide.maxAgeDays) return { state: 'none', reason: 'hidden' }
    }
  }
  const value = evalFormula(p.formula, env)
  if (value === null) return { state: 'none', reason: 'missing' }
  return { state: 'value', value, used, fromReport }
}

/**
 * An item's raw value on one card, for sorting: a number, the text of a text-like field, or null when
 * the card shows no value (missing, hidden or still waiting for its quote).
 */
export function cardItemValue(
  c: PreparedCards,
  p: PreparedItem,
  fields: Record<string, CardFieldValue> | undefined,
  quote: CardQuote | undefined,
  quotesAnswered: boolean,
): number | string | null {
  const r = resolveItem(c, p, fields, quote, quotesAnswered)
  return r.state === 'value' ? r.value : null
}

/**
 * What one item prints on one card.
 *
 * A formula that reads `live` waits for the quote batch rather than printing the report-date figure
 * first and swapping it: text that changes under a reader is worse than a line that fills once.
 * When the batch has answered without a usable price, the report-date price stands in, marked.
 */
export function evalCardItem(
  c: PreparedCards,
  p: PreparedItem,
  fields: Record<string, CardFieldValue> | undefined,
  quote: CardQuote | undefined,
  quotesAnswered: boolean,
): CardItemDisplay {
  const r = resolveItem(c, p, fields, quote, quotesAnswered)
  if (r.state !== 'value') return r
  const { value, used, fromReport } = r
  const sources: { r: number; d: string }[] = []
  for (const v of used) if (!sources.some((s) => s.r === v.r)) sources.push({ r: v.r, d: v.d })
  if (typeof value === 'string') {
    let tone: FieldTone = 'neutral'
    if (p.item.color === 'enum') tone = c.keys[p.formula.refs[0]]?.enumValues?.find((e) => e.v === value)?.tone ?? 'neutral'
    return { state: 'shown', text: value, tone, fromReport, sources }
  }
  const format = p.item.format ?? 'number'
  const text = formatCardNumber(value, format, p.item.digits)
  let tone: FieldTone = 'neutral'
  if (p.item.color === 'sign') {
    // Judged on what is printed: a value that rounds to zero is neither up nor down.
    const shown = roundHalfAway(format === 'percent' ? value * 100 : value, digitsFor(format, p.item.digits))
    tone = shown > 0 ? 'up' : shown < 0 ? 'down' : 'neutral'
  }
  return { state: 'shown', text, tone, fromReport, sources }
}

function roundHalfAway(x: number, digits: number): number {
  const f = 10 ** digits
  return (x < 0 ? -1 : 1) * (Math.floor(Math.abs(x) * f + 0.5) / f)
}

function digitsFor(format: CardFormat, digits: number | undefined): number {
  if (digits != null) return digits
  if (format === 'percent') return 1
  if (format === 'price') return 2
  // A plain number shows what it has, up to two decimals (formatCardNumber drops trailing zeros).
  return 2
}

/** A number as a card prints it. Percent carries an explicit sign; a rounded zero carries none. */
export function formatCardNumber(value: number, format: CardFormat, digits?: number): string {
  const d = digitsFor(format, digits)
  if (format === 'percent') {
    const r = roundHalfAway(value * 100, d)
    if (r === 0) return `${(0).toFixed(d)}%`
    return `${r > 0 ? '+' : '-'}${Math.abs(r).toFixed(d)}%`
  }
  const r = roundHalfAway(value, d)
  let text = (r === 0 ? 0 : r).toFixed(d)
  // A plain number without set decimals drops trailing zeros: 23.40 reads 23.4.
  if (format === 'number' && digits == null && text.includes('.')) text = text.replace(/0+$/, '').replace(/\.$/, '')
  return text
}
