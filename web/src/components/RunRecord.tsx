import { useState } from 'react'
import { Button, Collapse, Descriptions, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import type { BatchItem } from '../api/types'
import { inputPairs } from '../lib/batchUi'
import LongId from './LongId'

// A value shows its first lines and unfolds in place past this much text.
const CLAMP_LINES = 4
const CLAMP_CHARS = 320

const needsClamp = (v: string) => v.split('\n').length > CLAMP_LINES || v.length > CLAMP_CHARS

function InputValue({ value }: { value: string }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const clampable = needsClamp(value)
  const clamped = clampable && !open
  return (
    <div className="rp-run-inputs__cell">
      <div className={`rp-run-inputs__value${clamped ? ' rp-run-inputs__value--clamped' : ''}`}>{value}</div>
      {clampable && (
        <Button type="link" size="small" className="rp-run-inputs__toggle" onClick={() => setOpen(!open)} aria-expanded={open}>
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
          <InputValue value={v} />
        </div>
      ))}
    </div>
  )
}

/** Attempt count and the three Dify handles of one run; identifiers shortened, copyable in full. */
export function RunTechnical({ item }: { item: BatchItem }) {
  const { t } = useTranslation()
  const id = (v: string) => (v ? <LongId value={v} /> : <Typography.Text type="secondary">—</Typography.Text>)
  return (
    <Descriptions bordered size="small" column={1} styles={{ label: { width: 140 } }}>
      <Descriptions.Item label={t('queue.attempts')}>{item.attempts}</Descriptions.Item>
      <Descriptions.Item label="run_id">{id(item.run_id)}</Descriptions.Item>
      <Descriptions.Item label="conversation_id">{id(item.conversation_id)}</Descriptions.Item>
      <Descriptions.Item label="task_id">{id(item.task_id)}</Descriptions.Item>
    </Descriptions>
  )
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

/** What a batch row's expanded line shows: its inputs, error, and technical details. */
export function RunRowDetails({ item }: { item: BatchItem }) {
  const { t } = useTranslation()
  return (
    <Descriptions bordered size="small" column={1} styles={{ label: { width: 140 } }}>
      <Descriptions.Item label={t('batch.col.inputs')}>
        <RunInputs inputs={item.inputs} />
      </Descriptions.Item>
      {item.error ? (
        <Descriptions.Item label={t('batch.col.error')}>
          <Typography.Text type="danger" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
            {item.error}
          </Typography.Text>
        </Descriptions.Item>
      ) : null}
      <Descriptions.Item label={t('queue.attempts')}>{item.attempts}</Descriptions.Item>
      <Descriptions.Item label="run_id">{item.run_id ? <LongId value={item.run_id} /> : '—'}</Descriptions.Item>
      <Descriptions.Item label="conversation_id">{item.conversation_id ? <LongId value={item.conversation_id} /> : '—'}</Descriptions.Item>
      <Descriptions.Item label="task_id">{item.task_id ? <LongId value={item.task_id} /> : '—'}</Descriptions.Item>
    </Descriptions>
  )
}
