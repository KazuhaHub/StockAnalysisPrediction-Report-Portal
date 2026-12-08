import { Fragment, useCallback, useId, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { Button, Collapse, Descriptions, Grid, Typography, type DescriptionsProps } from 'antd'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import type { BatchItem } from '../api/types'
import { inputPairs } from '../lib/batchUi'
import LongId from './LongId'

// A value shows its first CLAMP_LINES lines and unfolds in place when it really is taller than that.
const CLAMP_LINES = 4

const reducedMotion = () =>
  typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

function InputValue({ field, value }: { field: string; value: string }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  // Whether the text is taller than its clamped box. Measured while clamped; kept while open, when
  // the box shows everything and cannot tell any more.
  const [overflowing, setOverflowing] = useState(false)
  const [full, setFull] = useState(0)
  const id = useId()
  const cell = useRef<HTMLDivElement>(null)
  const box = useRef<HTMLDivElement>(null)
  const openRef = useRef(open)
  openRef.current = open
  const measure = useCallback(() => {
    const node = box.current
    if (!node) return
    setFull(node.scrollHeight)
    if (!openRef.current) setOverflowing(node.scrollHeight > node.clientHeight)
  }, [])
  useLayoutEffect(() => {
    measure()
    const watched = cell.current
    if (!watched || typeof ResizeObserver === 'undefined') return
    // The cell's width is what re-wraps the text; the clamped box's own size would hide it.
    const ro = new ResizeObserver(measure)
    ro.observe(watched)
    return () => ro.disconnect()
  }, [measure, value])
  const toggle = () => {
    if (!open) setFull(box.current?.scrollHeight ?? 0)
    setOpen(!open)
  }
  const label = field ? t(open ? 'queue.detail.showLessFor' : 'queue.detail.showAllFor', { field }) : undefined
  // The open height is explicit so the fold between it and the clamp is a transition; without
  // motion there is nothing to play, so the box is simply unbounded.
  const style: CSSProperties | undefined = open && !reducedMotion() ? { maxHeight: full } : open ? { maxHeight: 'none' } : undefined
  return (
    <div className="rp-run-inputs__cell" ref={cell}>
      <div
        id={id}
        ref={box}
        className={`rp-run-inputs__value${open ? '' : ' rp-run-inputs__value--clamped'}${overflowing && !open ? ' rp-run-inputs__value--overflowing' : ''}`}
        style={{ ...style, ['--rp-clamp-lines' as string]: CLAMP_LINES }}
      >
        {value}
      </div>
      {(overflowing || open) && (
        <Button
          type="link"
          size="small"
          className="rp-run-inputs__toggle"
          onClick={toggle}
          aria-expanded={open}
          aria-controls={id}
          aria-label={label}
        >
          {open ? t('queue.detail.showLess') : t('queue.detail.showAll')}
        </Button>
      )}
    </div>
  )
}

/** A run's inputs, one labelled value per field; a long value shows its first lines and expands in place. */
export function RunInputs({ inputs }: { inputs: string }) {
  const pairs = inputPairs(inputs)
  if (pairs.length === 0) return <Typography.Text type="secondary">—</Typography.Text>
  return (
    <div className="rp-run-inputs">
      {pairs.map(([k, v], i) => (
        <div key={`${k}-${i}`} className="rp-run-inputs__row">
          <Typography.Text type="secondary">{k}</Typography.Text>
          <InputValue field={k} value={v} />
        </div>
      ))}
    </div>
  )
}

const dash = <Typography.Text type="secondary">—</Typography.Text>

/** Descriptions layout: label beside value where there is room, stacked on a phone (a fixed label column is cramped there). */
function useRecordLayout() {
  const wide = Grid.useBreakpoint().sm
  return wide
    ? ({ layout: 'horizontal', styles: { label: { width: 140 } } } as const)
    : ({ layout: 'vertical', styles: undefined } as const)
}

/** The rows both the single run's technical section and a batch row's expansion show: attempts and the three Dify handles. */
function technicalItems(t: TFunction, item: BatchItem): DescriptionsProps['items'] {
  const id = (v: string) => (v ? <LongId value={v} /> : dash)
  return [
    { key: 'attempts', label: t('queue.attempts'), children: item.attempts },
    { key: 'run_id', label: 'run_id', children: id(item.run_id) },
    { key: 'conversation_id', label: 'conversation_id', children: id(item.conversation_id) },
    { key: 'task_id', label: 'task_id', children: id(item.task_id) },
  ]
}

/** Attempt count and the three Dify handles of one run; identifiers shortened, copyable in full. */
export function RunTechnical({ item }: { item: BatchItem }) {
  const { t } = useTranslation()
  const layout = useRecordLayout()
  return <Descriptions bordered size="small" column={1} {...layout} items={technicalItems(t, item)} />
}

/** The collapsed-by-default technical section of a single run (antd Collapse: animated, reduced-motion aware). */
export function RunTechnicalSection({ item }: { item: BatchItem }) {
  const { t } = useTranslation()
  return (
    <Collapse
      size="small"
      style={{ marginTop: 12 }}
      items={[{ key: 'technical', label: t('queue.detail.technical'), children: <RunTechnical item={item} /> }]}
    />
  )
}

/** What a batch row's expanded line shows: its inputs, times, error, and the technical rows. It uses
 *  the audit log's record template (a plain label/value list on the row's surface, as in Cloudflare's
 *  log) rather than a bordered table, which read as a second panel of another shade under the row. */
export function RunRowDetails({ item }: { item: BatchItem }) {
  const { t } = useTranslation()
  const compact = !Grid.useBreakpoint().sm
  const items: DescriptionsProps['items'] = [
    { key: 'inputs', label: t('batch.col.inputs'), children: <RunInputs inputs={item.inputs} /> },
    { key: 'started', label: t('queue.startedAt'), children: item.started_at || dash },
    { key: 'finished', label: t('queue.finishedAt'), children: item.finished_at || dash },
    ...(item.error
      ? [{
          key: 'error',
          label: t('batch.col.error'),
          children: (
            <Typography.Text type="danger" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
              {item.error}
            </Typography.Text>
          ),
        }]
      : []),
    ...(technicalItems(t, item) ?? []),
  ]
  return (
    <div className={`rp-audit-record${compact ? ' rp-audit-record--compact' : ''}`}>
      <dl className="rp-audit-record__fields">
        {items.map((it) => (
          <Fragment key={it.key}>
            <dt>{it.label}</dt>
            <dd>{it.children}</dd>
          </Fragment>
        ))}
      </dl>
    </div>
  )
}
