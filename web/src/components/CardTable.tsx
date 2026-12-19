import { useRef, type Key, type MouseEvent } from 'react'
import { Button, Empty, Grid, Skeleton, Table, type TableProps } from 'antd'
import { useTranslation } from 'react-i18next'
import type { ColumnType } from 'antd/es/table'

/** A column may name itself for the phone card when its title is not plain text. */
export type CardColumn<T> = ColumnType<T> & { phoneLabel?: string }

// antd's Table, which on a phone lays each row out as a card of label and value instead of a row of
// columns: a phone cannot show six columns, and a sideways scroll hides most of them. Everything else
// is antd's own (sorting, selection, expansion, pagination); this only labels the cells and drops the
// horizontal scroll where the cards make it unnecessary (.rp-card-table--cards in index.css).
export default function CardTable<T>({
  filtered,
  onClearFilters,
  openRowKeys,
  phoneLayout = 'cards',
  ...props
}: TableProps<T> & {
  /** 'table' keeps a phone on the table, scrolling sideways inside itself with its pinned columns,
   *  for a table whose rows are compared against each other (the home view's table, ADR 0055). */
  phoneLayout?: 'cards' | 'table'
  /** With a controlled expandable whose rows fold shut over time: the rows the reader has open now.
   *  Defaults to expandedRowKeys. */
  openRowKeys?: Key[]
  /** Filters or a search are narrowing the rows; an empty result then says so and offers to clear them. */
  filtered?: boolean
  onClearFilters?: () => void
}) {
  const { t } = useTranslation()
  const phone = !Grid.useBreakpoint().sm && phoneLayout === 'cards'
  // A controlled expandable row unfolds INSIDE its card on a phone: one box that grows, rather than
  // a second box under the card that has to be joined to it (two boxes moving never read as one).
  // The detail becomes a last, unlabelled cell of the row; antd's own expanded row stays empty and hidden.
  const ex = props.expandable
  const inCard = phone && !!ex?.expandedRowRender && !!ex.expandedRowKeys
  const keyOf = (record: T, index: number): Key =>
    typeof props.rowKey === 'function'
      ? props.rowKey(record, index)
      : ((record as Record<string, unknown>)[(props.rowKey as string) ?? 'key'] as Key)
  // A click on a control inside a row is that control's, never the row's toggle.
  // Only a control INSIDE the row or cell counts: the search stops there, or an ancestor such as a
  // drawer (which carries tabindex) would swallow every click.
  // The selection cell counts as a control too, and so does a click that ends a text selection in the
  // row (copying a run id must not fold the row).
  const onControl = (e: MouseEvent<HTMLElement>) => {
    const hit = (e.target as HTMLElement).closest('a, button, input, select, textarea, label, [role="button"], [tabindex], .ant-table-selection-column')
    if (hit && hit !== e.currentTarget && e.currentTarget.contains(hit)) return true
    const sel = typeof window !== 'undefined' ? window.getSelection() : null
    return !!sel && !sel.isCollapsed && sel.toString().trim() !== '' && !!sel.anchorNode && e.currentTarget.contains(sel.anchorNode)
  }
  // On a wide screen the whole row toggles a controlled expandable (the chevron stays the keyboard's
  // way in); on a phone the card's title strip does, below.
  const rowToggles = !phone && !!ex?.expandedRowRender && !!ex.expandedRowKeys && !ex.expandRowByClick
  const onRow: TableProps<T>['onRow'] = rowToggles
    ? (record, index) => {
        const own = props.onRow?.(record, index) ?? {}
        if (ex!.rowExpandable?.(record) === false) return own
        const open = (openRowKeys ?? ex!.expandedRowKeys!).includes(keyOf(record, index ?? 0))
        return {
          ...own,
          className: [own.className, 'rp-row-toggle', open && 'rp-row-open'].filter(Boolean).join(' '),
          onClick: (e: MouseEvent<HTMLElement>) => {
            own.onClick?.(e as never)
            if (onControl(e)) return
            ex!.onExpand?.(!open, record)
          },
        }
      }
    : props.onRow
  // The first column names the row (the item); on a card it is the title rather than a labelled field.
  const columns = props.columns?.map((column, i) => {
    const c = column as CardColumn<T>
    const label = c.phoneLabel ?? (typeof c.title === 'string' ? c.title : '')
    const card = i === 0 ? { 'data-label': label, 'data-primary': '' } : { 'data-label': label }
    // On a card, the title strip toggles an expandable row, as the chevron in its corner does; the
    // chevron stays the keyboard's way in.
    const toggle = (own: Record<string, unknown>, record: T, index?: number) => {
      // antd's own row click already toggles under expandRowByClick; a second handler would undo it.
      if (i !== 0 || !inCard || ex?.expandRowByClick || ex?.rowExpandable?.(record) === false) return {}
      // What the reader last asked for, not what is still mounted while a fold plays out (a row
      // folding shut stays in expandedRowKeys until its motion ends, and must reopen on a tap).
      const open = (openRowKeys ?? ex!.expandedRowKeys!).includes(keyOf(record, index ?? 0))
      const ownClick = own.onClick as ((e: MouseEvent<HTMLElement>) => void) | undefined
      return {
        className: [own.className, 'rp-card-toggle'].filter(Boolean).join(' '),
        onClick: (e: MouseEvent<HTMLElement>) => {
          ownClick?.(e)
          if (onControl(e)) return
          e.stopPropagation()
          ex!.onExpand?.(!open, record)
        },
      }
    }
    return {
      ...c,
      // Cards do not scroll sideways, so nothing needs pinning; antd's pin shadow would overhang the card.
      fixed: phone ? undefined : c.fixed,
      onCell: (record: T, index?: number) => {
        const own = (c.onCell?.(record, index) ?? {}) as Record<string, unknown>
        return { ...own, ...card, ...toggle(own, record, index) } as ReturnType<NonNullable<ColumnType<T>['onCell']>>
      },
    }
  })
  if (inCard && columns) {
    const render = ex.expandedRowRender!
    const keys = ex.expandedRowKeys!
    columns.push({
      key: 'rp-card-detail',
      className: 'rp-card-detail',
      render: (_: unknown, record: T, index: number) =>
        keys.includes(keyOf(record, index)) ? render(record, index, 0, true) : null,
    } as (typeof columns)[number])
  }
  const expandable = inCard
    ? {
        ...ex,
        expandedRowRender: () => null,
        expandedRowClassName: (record: T, index: number, indent: number) => {
          const own = typeof ex.expandedRowClassName === 'function' ? ex.expandedRowClassName(record, index, indent) : ex.expandedRowClassName
          return [own, 'rp-card-detail-host'].filter(Boolean).join(' ')
        },
      }
    : ex
  const className = [props.className, 'rp-card-table', phone && 'rp-card-table--cards'].filter(Boolean).join(' ')
  // A vertical scroll still bounds a long list; only the sideways one goes.
  const scroll = phone ? (props.scroll?.y ? { y: props.scroll.y } : undefined) : props.scroll
  // Nothing matching is not nothing there [Carbon search / empty states].
  // A first load has no rows to dim under a spinner, so it shows skeleton rows in the shape of the
  // list, from the first frame and fading in (a delay left a blank table); a refresh keeps its rows
  // under antd's own spinner, which waits 300 ms because the rows are already there to read.
  const loadingFlag = typeof props.loading === 'object' ? props.loading.spinning !== false : !!props.loading
  // Only before the first answer: a reload of a list that is genuinely empty (or filtered to
  // nothing) keeps its empty state under the spinner. A different list (another scope) remounts.
  const answered = useRef(false)
  if (!loadingFlag) answered.current = true
  const firstLoad = loadingFlag && !props.dataSource?.length && !answered.current
  const loading = firstLoad
    ? false
    : typeof props.loading === 'object'
      ? { delay: 300, ...props.loading }
      : props.loading && { spinning: true, delay: 300 }
  const locale = firstLoad
    ? {
        ...props.locale,
        emptyText: (
          <div aria-busy>
            <span role="status" className="rp-sr-only">{t('common.loading')}</span>
            <Skeleton active title={false} paragraph={{ rows: 5 }} className="rp-fade-in" />
          </div>
        ),
      }
    : filtered
    ? {
        ...props.locale,
        emptyText: <NoMatches onClear={onClearFilters} />,
      }
    : props.locale
  return <Table<T> {...props} onRow={onRow} expandable={expandable} loading={loading} locale={locale} columns={columns} className={className} scroll={scroll} />
}

/**
 * Nothing matching is not nothing there: the empty state for a list narrowed by a search or filters,
 * with the way back [Carbon search / empty states]. CardTable shows it itself when `filtered`; a view
 * that hides whole sections on a filter shows it where the sections would be.
 */
export function NoMatches({ onClear }: { onClear?: () => void }) {
  const { t } = useTranslation()
  return (
    <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('table.noMatches')}>
      {onClear && <Button size="small" onClick={onClear}>{t('table.clearFilters')}</Button>}
    </Empty>
  )
}
