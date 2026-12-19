import type { Group } from '../api/types'
import { cardItemValue, type PreparedCards } from './cardFields'
import { LIVE } from './cardFormula'
import type { HomeSort } from './homeView'
import type { CardQuote } from './useHomeQuotes'

// Live columns are sorted here, over the live range the server sends whole (ADR 0055 section 3):
// the price, the change, and any item whose formula reads the live price. A card with no value
// sorts last in both directions; equal values keep the range's own order (favourites, then newest).

type Key = number | string | null

export const quoteKey = (g: Group) => `${g.market ?? ''}${g.symbol}`

export function liveSortValue(g: Group, key: string, cards: PreparedCards, quote: CardQuote | undefined, answered: boolean): Key {
  if (key === 'price') return quote && quote.last > 0 ? quote.last : null
  if (key === 'change') {
    // The vendor's own percentage, read only to order the rows; it is still printed verbatim.
    const n = quote ? Number.parseFloat(quote.changePct) : NaN
    return Number.isFinite(n) ? n : null
  }
  if (!key.startsWith('item:')) return null
  const p = cards.items.find((x) => x.item.id === key.slice(5))
  if (!p) return null
  // Without a live price a live item has only the report-price stand-in, which is not the live order:
  // the card sorts with those that have no value.
  if (!quote && p.formula.refs.includes(LIVE)) return null
  return cardItemValue(cards, p, g.fields, quote, answered)
}

export function sortGroupsLive(
  groups: Group[],
  sort: HomeSort,
  cards: PreparedCards,
  quotes: ReadonlyMap<string, CardQuote>,
  answered: boolean,
): Group[] {
  const keyed = groups.map((g, i) => ({ g, i, k: liveSortValue(g, sort.key, cards, quotes.get(quoteKey(g)), answered) }))
  const sign = sort.dir === 'asc' ? 1 : -1
  keyed.sort((a, b) => {
    if (a.k === null || b.k === null) return a.k === b.k ? a.i - b.i : a.k === null ? 1 : -1
    if (a.k === b.k) return a.i - b.i
    const less = typeof a.k === 'number' && typeof b.k === 'number' ? a.k < b.k : String(a.k) < String(b.k)
    return (less ? -1 : 1) * sign
  })
  return keyed.map((x) => x.g)
}
