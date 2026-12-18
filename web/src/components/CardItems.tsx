import { theme } from 'antd'
import type { GlobalToken } from 'antd'
import { useTranslation } from 'react-i18next'
import type { CardFieldValue, FieldTone } from '../api/types'
import { evalCardItem, type CardItemDisplay, type PreparedCards, type PreparedItem } from '../lib/cardFields'
import type { CardQuote } from '../lib/useHomeQuotes'
import type { MarketTone } from '../lib/marketTone'
import { useMarketTone } from '../lib/useMarketTone'

// The items of a home card (ADR 0052 section 5), as compact one-line "label value" pairs in a grid
// whose columns follow the width the grid is given, not the viewport: the same component sits in a
// narrow home card, its hover expansion and the wide report page.
//
// Every item renders, with "—" when it has no value, so a card's height depends on the layout and
// its width alone and the cards in a row line up. Values never truncate; labels do, with the full
// label in the cell's title.

/**
 * A tone's colour in the reader's up/down convention (lib/marketTone), matching the price line above
 * the items. A neutral tone keeps the body text colour, not the muted "no move" grey.
 */
export function toneColour(tone: FieldTone, market: MarketTone, token: GlobalToken): string {
  if (tone === 'up') return market.up
  if (tone === 'down') return market.down
  return token.colorText
}

export interface EvaluatedItem {
  p: PreparedItem
  d: CardItemDisplay
  /** Free text, or a label too long to share a row, takes a whole row. */
  wide: boolean
}

// A label wider than this many units (a CJK character counts two, anything else one) cannot share
// a row with a neighbour and still be read beside its value, so its item takes the whole row. The
// decision reads the configuration only, never a value, so every card of a row lays out alike.
const SHARED_LABEL_UNITS = 8

export function labelUnits(label: string): number {
  let n = 0
  for (const ch of label) n += /[\u2e80-\u9fff\uf900-\ufaff\uff00-\uffef]/.test(ch) ? 2 : 1
  return n
}

/** Evaluates every item of a card once, for the grid and the hover expansion to share. */
export function evaluateItems(
  cards: PreparedCards,
  fields: Record<string, CardFieldValue> | undefined,
  quote: CardQuote | undefined,
  quotesAnswered: boolean,
): EvaluatedItem[] {
  return cards.items.map((p) => ({
    p,
    d: evalCardItem(cards, p, fields, quote, quotesAnswered),
    wide: (p.formula.text && cards.keys[p.formula.refs[0]]?.type === 'text') || labelUnits(p.item.label ?? '') > SHARED_LABEL_UNITS,
  }))
}

/** One "label value" item, as a card's grid and the omnibox's suggestion rows show it. */
export function CardItemCell({ e }: { e: EvaluatedItem }) {
  const { t } = useTranslation()
  const { token } = theme.useToken()
  const market = useMarketTone()
  const { d, p, wide } = e
  const label = p.item.label ?? ''
  return (
    <div
      className={`rp-card-kv${wide ? ' rp-card-kv--wide' : ''}`}
      data-testid={`card-item-${p.item.id}`}
      title={d.state === 'shown' ? `${label} ${d.text}` : label}
    >
      <span className="rp-card-kv__label">{label}</span>
      <span
        className="rp-card-kv__value"
        style={{ color: d.state === 'shown' ? toneColour(d.tone, market, token) : token.colorTextQuaternary }}
      >
        {/* A live figure waiting for its quote keeps its place without text that will change. */}
        {d.state === 'shown' ? d.text : d.state === 'pending' ? ' ' : '—'}
      </span>
      {d.state === 'shown' && d.fromReport && (
        <span className="rp-card-kv__note" style={{ color: token.colorTextTertiary }}>
          {t('card.asOfReportShort')}
        </span>
      )}
    </div>
  )
}

/**
 * A card's item grid: the first `visible` items, then "+N" for the rest. On a phone the rest are
 * one tap away on the stock page; with a mouse they show in the hover expansion.
 */
export function CardItemGrid({
  items,
  visible,
  phone,
}: {
  items: EvaluatedItem[]
  visible: number
  phone?: boolean
}) {
  const { t } = useTranslation()
  if (items.length === 0) return null
  const hidden = items.length - visible
  return (
    <div className="rp-card-kvs" data-testid="card-items">
      {items.slice(0, visible).map((e) => (
        <CardItemCell key={e.p.item.id} e={e} />
      ))}
      {hidden > 0 && (
        <div className="rp-card-kv rp-card-kv--more" data-testid="card-items-more">
          <span className="rp-card-kv__label">{phone ? t('card.moreItemsPhone', { count: hidden }) : `+${hidden}`}</span>
        </div>
      )}
    </div>
  )
}

/** Which reports the values came from, as "12-15 Decision report", once each, newest first. */
export function itemSources(items: EvaluatedItem[], rtypeOf: (reportID: number) => string | undefined): string[] {
  const seen = new Map<number, string>()
  for (const { d } of items) {
    if (d.state !== 'shown') continue
    for (const s of d.sources) seen.set(s.r, s.d)
  }
  return [...seen.entries()]
    .sort((a, b) => (a[1] === b[1] ? b[0] - a[0] : a[1] < b[1] ? 1 : -1))
    .map(([r, d]) => `${d.slice(5)} ${rtypeOf(r) ?? ''}`.trim())
}
