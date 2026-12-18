import { useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { AutoComplete, Button, Grid, Input, Tag, Typography } from 'antd'
import { SearchOutlined } from '@ant-design/icons'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, qs } from '../api/client'
import type { CardsPayload, SymbolInfo } from '../api/types'
import { prepareCards, type PreparedCards, type PreparedItem } from '../lib/cardFields'
import { LIVE } from '../lib/cardFormula'
import { fenToYuan } from '../lib/money'
import { useHomeQuoteBatch, type CardQuote } from '../lib/useHomeQuotes'
import { useMarketTone } from '../lib/useMarketTone'
import { CardItemCell, evaluateItems } from './CardItems'

// Main search (search-engine style): type a code or name → /api/symbols suggests
// matching stocks (code + name + report count + latest date, across new AND legacy
// reports). Clicking a suggestion opens that stock's reports; pressing Enter runs a
// full search over every report. Both land on the home list (?q=…), which renders
// new and legacy reports alike.
//
// Each suggestion also shows the first entries of its home card (ADR 0052): the administrator's
// layout, in its order, so the dropdown and the cards are configured in one place. The server sends
// the values for a signed-in reader; the live price is asked for once the list has settled.

/**
 * How many suggestions one page shows: as many as the server attaches card values to. One more is
 * asked for, only to learn whether "show more" has anything to show.
 */
const SUGGESTIONS = 10
/** The most suggestions "show more" grows the list to: the most prices one quote batch carries. */
const SUGGESTIONS_MAX = 50
/** How long the list must stay unchanged before its prices are asked for. */
const QUOTE_SETTLE_MS = 300

/** One entry of a suggestion row: the price line, or a formula item. */
export type OmniboxEntry = 'quote' | PreparedItem

/** The first `slots` entries of the card layout, in layout order, the price line included. */
export function omniboxEntries(cards: PreparedCards, slots: number): OmniboxEntry[] {
  if (!cards.quote) return cards.items.slice(0, slots)
  const ordered: OmniboxEntry[] = cards.quoteFirst ? ['quote', ...cards.items] : [...cards.items, 'quote']
  return ordered.slice(0, slots)
}

/** The live price and its percentage, in the reader's colours, in a slot sized before it arrives. */
function QuoteSlot({ quote }: { quote?: CardQuote }) {
  const tone = useMarketTone()
  const colour = tone.of(quote ? Math.sign(Math.trunc(quote.change)) : 0)
  return (
    <span className="rp-omni-slot rp-omni-slot--quote" data-testid="omni-quote">
      {quote && (
        <>
          <span className="rp-omni-price" style={{ color: colour }}>
            {fenToYuan(quote.last)}
          </span>
          {/* The vendor's own percentage, verbatim, as on the card (ADR 0028 section 4). */}
          <span className="rp-omni-pct" style={{ color: colour }}>
            {quote.changePct}%
          </span>
        </>
      )}
    </span>
  )
}

function SuggestionRow({
  s,
  cards,
  entries,
  quote,
  quotesAnswered,
  stacked,
}: {
  s: SymbolInfo
  cards: PreparedCards | null
  entries: OmniboxEntry[]
  quote?: CardQuote
  quotesAnswered: boolean
  stacked: boolean
}) {
  const items = useMemo(() => {
    if (!cards) return []
    const formulas = entries.filter((e): e is PreparedItem => e !== 'quote')
    return evaluateItems({ ...cards, items: formulas }, s.fields, quote, quotesAnswered)
  }, [cards, entries, s.fields, quote, quotesAnswered])
  // Only the suggestions the server priced carry a market; the rest are listed as they always were.
  const shown = !!cards && !!s.market && entries.length > 0
  return (
    <div className={`rp-omni-row${shown && stacked ? ' rp-omni-row--stacked' : ''}`} data-testid={`omni-row-${s.symbol}`}>
      <span className="rp-omni-name">
        <Typography.Text strong>{s.symbol}</Typography.Text> <Typography.Text>{s.name}</Typography.Text>
      </span>
      {shown && (
        <span className="rp-omni-cards">
          {entries.map((e) => {
            if (e === 'quote') return <QuoteSlot key="quote" quote={quote} />
            const evaluated = items.find((it) => it.p === e)
            return (
              evaluated && (
                <span key={e.item.id} className="rp-omni-slot">
                  <CardItemCell e={{ ...evaluated, wide: false }} />
                </span>
              )
            )
          })}
        </span>
      )}
      <span className="rp-omni-meta">
        <Tag color="blue" style={{ marginInlineEnd: 4 }}>
          {s.count}
        </Tag>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {s.latest}
        </Typography.Text>
      </span>
    </div>
  )
}

export default function Omnibox({
  size = 'large',
  initial = '',
  suffix,
}: {
  size?: 'large' | 'middle'
  initial?: string
  suffix?: ReactNode
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const mobile = !Grid.useBreakpoint().md
  const [value, setValue] = useState(initial)
  const [suggestions, setSuggestions] = useState<SymbolInfo[]>([])
  const [cardsPayload, setCardsPayload] = useState<CardsPayload | undefined>(undefined)
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const timer = useRef<number | undefined>(undefined)
  // Each lookup's number: an answer to an older query that lands late is dropped, not shown.
  const lookup = useRef(0)

  // A server that sends no layout (a build before ADR 0052) keeps the plain row.
  const cards = useMemo(() => (cardsPayload ? prepareCards(cardsPayload) : null), [cardsPayload])
  // A phone has room for one entry; a wider screen for the price line and one item.
  const entries = useMemo(() => (cards ? omniboxEntries(cards, mobile ? 1 : 2) : []), [cards, mobile])
  const wantsQuotes = entries.some((e) => e === 'quote' || e.formula.refs.includes(LIVE))

  // The prices of the listed suggestions, asked for once the list has stopped changing and only
  // while it is open: a closed dropdown keeps no refresh running.
  const listKey = suggestions
    .filter((s) => s.market)
    .map((s) => `${s.market}:${s.symbol}`)
    .join(',')
  const [settledKey, setSettledKey] = useState('')
  useEffect(() => {
    const next = open && wantsQuotes ? listKey : ''
    if (!next) {
      setSettledKey('')
      return
    }
    const id = window.setTimeout(() => setSettledKey(next), QUOTE_SETTLE_MS)
    return () => window.clearTimeout(id)
  }, [listKey, open, wantsQuotes])
  const settledSymbols = useMemo(() => (settledKey ? settledKey.split(',') : []), [settledKey])
  const batch = useHomeQuoteBatch(settledSymbols, wantsQuotes)
  // An answer for an older list says nothing about this one.
  const quotesAnswered = batch.answered && settledKey === listKey && settledKey !== ''

  // One page of suggestions from `offset` on: the first SUGGESTIONS, and whether there are more.
  const fetchPage = async (q: string, offset: number) => {
    const res = await api.get<{ symbols: SymbolInfo[]; cards?: CardsPayload }>(
      `/api/symbols${qs({ q, limit: SUGGESTIONS + 1, offset: offset || undefined })}`,
    )
    const list = res.symbols || []
    return { list: list.slice(0, SUGGESTIONS), more: list.length > SUGGESTIONS, cards: res.cards }
  }

  const fetchOptions = (q: string) => {
    window.clearTimeout(timer.current)
    const id = ++lookup.current
    setLoadingMore(false)
    // The list on screen belongs to the previous query until the new one answers: offer no more of it.
    setHasMore(false)
    if (!q.trim()) {
      setSuggestions([])
      setHasMore(false)
      return
    }
    timer.current = window.setTimeout(async () => {
      try {
        const page = await fetchPage(q, 0)
        if (id !== lookup.current) return
        setQuery(q)
        setSuggestions(page.list)
        setHasMore(page.more)
        setCardsPayload(page.cards)
      } catch {
        if (id === lookup.current) {
          setSuggestions([])
          setHasMore(false)
        }
      }
    }, 200)
  }

  // "Show more": the next page, appended in place, each with its own card values.
  const loadMore = async () => {
    const id = lookup.current
    setLoadingMore(true)
    try {
      const page = await fetchPage(query, suggestions.length)
      if (id !== lookup.current) return
      setSuggestions((prev) => [...prev, ...page.list.filter((s) => !prev.some((p) => p.symbol === s.symbol))])
      setHasMore(page.more)
    } catch {
      // The list already shown stays; the button stays for another try.
    } finally {
      if (id === lookup.current) setLoadingMore(false)
    }
  }

  const options = suggestions.map((s) => ({
    value: `${s.symbol} ${s.name}`,
    sym: s.symbol,
    label: (
      <SuggestionRow
        s={s}
        cards={cards}
        entries={entries}
        quote={s.market ? batch.quotes.get(`${s.market}${s.symbol}`) : undefined}
        quotesAnswered={quotesAnswered}
        stacked={mobile}
      />
    ),
  }))

  // Full search: filter the home list by a query (name / code / title, new + legacy).
  const search = (raw: string) => {
    const q = raw.trim()
    navigate(q ? `/?q=${encodeURIComponent(q)}` : '/')
  }
  // Open one stock's dedicated page (its full report timeline).
  const openStock = (sym: string) => {
    if (sym) navigate(`/stock/${encodeURIComponent(sym)}`)
  }

  return (
    <AutoComplete
      value={value}
      options={options}
      onChange={setValue}
      onSearch={fetchOptions}
      onOpenChange={setOpen}
      // A button under the list, not an option: arrow keys and Enter behave as before.
      popupRender={(menu) => (
        <>
          {menu}
          {hasMore && suggestions.length < SUGGESTIONS_MAX && (
            <div className="rp-omni-more">
              <Button
                type="link"
                size="small"
                loading={loadingMore}
                // Keep focus in the input, so the list stays open.
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => void loadMore()}
              >
                {t('home.searchMore')}
              </Button>
            </div>
          )}
        </>
      )}
      // Click a suggestion → go straight into that stock's page.
      onSelect={(_v, opt) => openStock((opt as { sym: string }).sym)}
      // Don't auto-select the first option on Enter — Enter should run a full search.
      defaultActiveFirstOption={false}
      // A short list that grows only by "show more", with rows of two heights on phones: render it
      // whole rather than virtualised.
      virtual={false}
      style={{ width: '100%' }}
      // A fixed popup overflows a phone and pushes the names off-screen; match the input width on
      // mobile so suggestions stay fully visible. Wider screens get room for the card entries.
      popupMatchSelectWidth={mobile ? true : entries.length > 0 ? 600 : 480}
    >
      <Input
        size={size}
        allowClear
        prefix={<SearchOutlined />}
        suffix={suffix}
        placeholder={t('home.searchPlaceholder')}
        onPressEnter={(e) => search((e.target as HTMLInputElement).value)}
      />
    </AutoComplete>
  )
}
