import type { MouseEvent } from 'react'
import { RightOutlined } from '@ant-design/icons'
import { Space, Tag, Typography, theme } from 'antd'
import type { SortOrder } from 'antd/es/table/interface'
import type { ColumnType } from 'antd/es/table'
import { Link, useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import type { Group } from '../api/types'
import { evalCardItem, type PreparedCards, type PreparedItem } from '../lib/cardFields'
import { LIVE } from '../lib/cardFormula'
import { fenToYuan } from '../lib/money'
import type { HomeSort } from '../lib/homeView'
import { quoteKey } from '../lib/homeSort'
import type { CardQuote } from '../lib/useHomeQuotes'
import { useMarketTone } from '../lib/useMarketTone'
import CardTable from './CardTable'
import { toneColour } from './CardItems'
import { FavoriteButton } from './FavoriteButton'
import { useTableView } from './TableView'

// The home view's table and compact list (ADR 0055 section 1). Both show the card items an
// administrator configured (ADR 0052), evaluated exactly as the cards evaluate them: a card item is
// a table column.

export interface HomeRowsProps {
  groups: Group[]
  cards: PreparedCards
  quotes: ReadonlyMap<string, CardQuote>
  quotesAnswered: boolean
  /** Cards outside the live range while a live sort is on: they show no price (ADR 0055 section 3). */
  outsideLive?: ReadonlySet<string>
  kindColors?: Record<string, string>
}

export function openGroupPath(g: Group): string {
  return g.symbol && g.src === 'new'
    ? `/stock/${encodeURIComponent(g.symbol)}?date=${encodeURIComponent(g.date)}`
    : `/run/${encodeURIComponent(g.key)}`
}

export const groupName = (g: Group, fallback: string) => g.name || g.symbol || g.title || fallback

/** One item's value, as a card prints it, without its label. */
export function ItemValue({ p, g, cards, quote, answered, outside = false }: { p: PreparedItem; g: Group; cards: PreparedCards; quote?: CardQuote; answered: boolean; outside?: boolean }) {
  const { t } = useTranslation()
  const { token } = theme.useToken()
  const market = useMarketTone()
  // Outside the live range a live figure is not computed at all, so it cannot be mistaken for one
  // that sorts with the range.
  if (!g.symbol || (outside && p.formula.refs.includes(LIVE))) return <span style={{ color: token.colorTextQuaternary }}>—</span>
  const d = evalCardItem(cards, p, g.fields, quote, answered)
  if (d.state === 'pending') return <span className="rp-home-cell-pending" aria-busy />
  if (d.state === 'none') return <span style={{ color: token.colorTextQuaternary }}>—</span>
  return (
    <span className="rp-home-value" title={d.text} style={{ color: toneColour(d.tone, market, token) }}>
      {d.text}
      {d.fromReport && <span className="rp-home-value__note" style={{ color: token.colorTextTertiary }}>{t('card.asOfReportShort')}</span>}
    </span>
  )
}

/** The price and its move, or why there is none. */
export function PriceValue({ g, quote, outside, part }: { g: Group; quote?: CardQuote; outside: boolean; part: 'price' | 'change' | 'both' }) {
  const { t } = useTranslation()
  const { token } = theme.useToken()
  const tone = useMarketTone()
  if (!g.symbol) return <span style={{ color: token.colorTextQuaternary }}>—</span>
  if (outside) {
    return part === 'change' ? <span style={{ color: token.colorTextQuaternary }}>—</span> : (
      <Typography.Text type="secondary" className="rp-home-noquote" title={t('homeView.noQuoteHint')}>{t('homeView.noQuote')}</Typography.Text>
    )
  }
  if (!quote) return <span style={{ color: token.colorTextQuaternary }}>—</span>
  const colour = tone.of(Math.sign(Math.trunc(quote.change)))
  const price = <span className="rp-home-price" style={{ color: colour }}>{fenToYuan(quote.last)}</span>
  // The vendor's percentage, verbatim (ADR 0028 section 4).
  const change = <span className="rp-home-change" style={{ color: colour }}>{quote.changePct}%</span>
  if (part === 'price') return price
  if (part === 'change') return change
  return <span className="rp-home-quote">{price}{change}</span>
}

/** A click on a control inside a row (a link, the favourite star) is that control's, never the row's. */
function fromControl(e: MouseEvent<HTMLElement>): boolean {
  const hit = (e.target as HTMLElement).closest('a, button, input, [role="button"]')
  return !!hit && hit !== e.currentTarget && e.currentTarget.contains(hit)
}

type Col = ColumnType<Group> & { key: string; minWidth?: number }

const sortOrder = (sort: HomeSort, key: string): SortOrder => (sort.key === key ? (sort.dir === 'asc' ? 'ascend' : 'descend') : null)

/** The table: the shared CardTable template, kept a table on a phone (it scrolls inside itself). */
export function HomeTable({
  groups,
  cards,
  quotes,
  quotesAnswered,
  outsideLive,
  kindColors,
  sort,
  onSort,
  loading,
  filtered,
  onClearFilters,
}: HomeRowsProps & {
  sort: HomeSort
  onSort: (sort: HomeSort) => void
  loading: boolean
  filtered: boolean
  onClearFilters: () => void
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const sorted = (key: string) => ({ sorter: true, sortOrder: sortOrder(sort, key), sortDirections: ['ascend', 'descend'] as SortOrder[] })
  const quoteOf = (g: Group) => quotes.get(quoteKey(g))
  const outside = (g: Group) => !!outsideLive?.has(g.key)
  const cols: Col[] = [
    {
      key: 'name',
      title: t('homeView.col.name'),
      fixed: 'left',
      width: 180,
      minWidth: 140,
      ...sorted('name'),
      render: (_, g) => (
        <span className="rp-home-name">
          <Link to={openGroupPath(g)} className="rp-home-name__link" title={groupName(g, t('home.reports'))}>{groupName(g, t('home.reports'))}</Link>
          {g.symbol && <Typography.Text type="secondary" className="rp-home-code">{g.symbol}</Typography.Text>}
        </span>
      ),
    },
  ]
  if (cards.quote) {
    const price: Col = { key: 'price', title: t('homeView.col.price'), width: 110, minWidth: 96, align: 'right', ...sorted('price'), render: (_, g) => <PriceValue g={g} quote={quoteOf(g)} outside={outside(g)} part="price" /> }
    const change: Col = { key: 'change', title: t('homeView.col.change'), width: 100, minWidth: 88, align: 'right', ...sorted('change'), render: (_, g) => <PriceValue g={g} quote={quoteOf(g)} outside={outside(g)} part="change" /> }
    if (cards.quoteFirst) cols.push(price, change)
    cards.items.forEach((p) => cols.push(itemCol(p)))
    if (!cards.quoteFirst) cols.push(price, change)
  } else {
    cards.items.forEach((p) => cols.push(itemCol(p)))
  }
  function itemCol(p: PreparedItem): Col {
    const key = `item:${p.item.id}`
    const numeric = !p.formula.text
    return {
      key,
      title: p.item.label ?? '',
      width: 130,
      minWidth: 96,
      align: numeric ? 'right' : undefined,
      // A long text value (a catalyst) is cut at the column's edge, whole in its title.
      ellipsis: true,
      ...sorted(key),
      render: (_, g) => <ItemValue p={p} g={g} cards={cards} quote={quoteOf(g)} answered={quotesAnswered} outside={outside(g)} />,
    }
  }
  cols.push(
    { key: 'date', title: t('homeView.col.date'), width: 120, minWidth: 104, ...sorted('date'), render: (_, g) => <span className="rp-home-date">{g.date}</span> },
    {
      key: 'kinds',
      title: t('homeView.col.kinds'),
      width: 200,
      minWidth: 120,
      render: (_, g) => (
        <Space size={[4, 4]} wrap>
          {(g.kinds?.length ? g.kinds : [g.kind]).filter(Boolean).map((k) => <Tag key={k} color={kindColors?.[k] || 'default'} style={{ marginInlineEnd: 0 }}>{k}</Tag>)}
        </Space>
      ),
    },
    {
      key: 'actions',
      title: t('table.actions'),
      fixed: 'right',
      // Room for its title beside the table's column-settings button.
      width: 84,
      minWidth: 84,
      align: 'center',
      render: (_, g) => (g.symbol && g.market ? <FavoriteButton market={g.market} symbol={g.symbol} /> : null),
    },
  )
  const view = useTableView<Group>('home', cols, ['name', 'actions'], {}, ['kinds'])
  return (
    <CardTable<Group>
      phoneLayout="table"
      rowKey="key"
      size="middle"
      dataSource={groups}
      columns={view.columns}
      components={view.components}
      className={`${view.className} rp-home-table`}
      tableLayout="fixed"
      scroll={{ x: view.scroll.x }}
      pagination={false}
      loading={loading}
      filtered={filtered}
      onClearFilters={onClearFilters}
      onRow={(g) => ({ className: 'rp-home-row', onClick: (e) => { if (!fromControl(e)) navigate(openGroupPath(g)) } })}
      onChange={(_p, _f, s, extra) => {
        if (extra.action !== 'sort') return
        const one = Array.isArray(s) ? s[0] : s
        const key = one?.columnKey ? String(one.columnKey) : ''
        if (!key || !one.order) onSort({ key: 'date', dir: 'desc' })
        else onSort({ key, dir: one.order === 'ascend' ? 'asc' : 'desc' })
      }}
    />
  )
}

/** The compact list: one line a stock, the first two items, the price at the end. */
export function HomeList({ groups, cards, quotes, quotesAnswered, outsideLive }: HomeRowsProps) {
  const { t } = useTranslation()
  const items = cards.items.slice(0, 2)
  return (
    <div className="rp-home-list" role="list">
      {groups.map((g) => {
        const quote = quotes.get(quoteKey(g))
        const outside = !!outsideLive?.has(g.key)
        const name = groupName(g, t('home.reports'))
        return (
          // The name's link stretches over the whole row (CSS), so the row opens the stock by mouse,
          // touch and keyboard alike without a click handler of its own; the star sits above it.
          <div key={g.key} role="listitem" className="rp-home-list__row">
            <span className="rp-home-list__fav">{g.symbol && g.market ? <FavoriteButton market={g.market} symbol={g.symbol} /> : null}</span>
            <span className="rp-home-list__name">
              <Link to={openGroupPath(g)} className="rp-home-name__link rp-home-list__link" title={name}>{name}</Link>
              {g.symbol && <Typography.Text type="secondary" className="rp-home-code">{g.symbol}</Typography.Text>}
            </span>
            {items.length > 0 && (
              <span className="rp-home-list__items">
                {items.map((p) => (
                  <span key={p.item.id} className="rp-home-list__item">
                    <span className="rp-home-list__label">{p.item.label}</span>
                    <ItemValue p={p} g={g} cards={cards} quote={quote} answered={quotesAnswered} outside={outside} />
                  </span>
                ))}
              </span>
            )}
            {cards.quote && (
              <span className="rp-home-list__quote">
                <PriceValue g={g} quote={quote} outside={outside} part="both" />
              </span>
            )}
            <RightOutlined className="rp-home-list__go" aria-hidden />
          </div>
        )
      })}
    </div>
  )
}
