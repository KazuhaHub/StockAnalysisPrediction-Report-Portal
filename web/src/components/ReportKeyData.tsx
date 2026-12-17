import { useMemo } from 'react'
import { Collapse, Table, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import type { CardFieldValue, CardsPayload, FieldType, ReportFieldValue } from '../api/types'
import { formatCardNumber, prepareCards } from '../lib/cardFields'
import { CardItemGrid, evaluateItems } from './CardItems'

// A report's key data (ADR 0052 section 7): the home card's items, evaluated on this report's
// own fields, every one of them (the report page has room the card does not), then all of the
// report's fields with where each came from. A report page is history, so nothing is hidden for
// being old, and a formula over the live price reads the report-date price and says so.

interface Props {
  reportID: number
  date: string
  cards?: CardsPayload
  fields?: Record<string, ReportFieldValue>
  horizon?: string
}

function formatValue(v: string, type: FieldType): string {
  const n = Number(v)
  if (type === 'price' && Number.isFinite(n)) return formatCardNumber(n, 'price')
  if (type === 'ratio' && Number.isFinite(n)) return formatCardNumber(n, 'percent')
  return v
}

export default function ReportKeyData({ reportID, date, cards, fields, horizon }: Props) {
  const { t } = useTranslation()
  const prepared = useMemo(() => {
    const c = prepareCards(cards)
    return { ...c, today: '' }
  }, [cards])
  const values = useMemo(() => {
    const out: Record<string, CardFieldValue> = {}
    for (const [k, f] of Object.entries(fields ?? {})) out[k] = { v: f.v, r: reportID, d: date, h: horizon }
    return out
  }, [fields, reportID, date, horizon])
  const items = useMemo(() => evaluateItems(prepared, values, undefined, true), [prepared, values])

  const rows = Object.entries(fields ?? {}).map(([key, f]) => ({ key, ...f }))
  const anyShown = items.some((e) => e.d.state === 'shown')
  if (!anyShown && rows.length === 0) return null

  return (
    <div className="rp-report-keydata" data-testid="report-key-data">
      {anyShown && <CardItemGrid items={items} visible={items.length} />}
      {rows.length > 0 && (
        <Collapse
          ghost
          size="small"
          items={[
            {
              key: 'all',
              label: (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {t('run.allFields')} · {rows.length}
                </Typography.Text>
              ),
              children: (
                <Table
                  size="small"
                  pagination={false}
                  rowKey="key"
                  dataSource={rows}
                  scroll={{ x: 'max-content' }}
                  columns={[
                    {
                      title: t('run.fieldName'),
                      key: 'name',
                      render: (_, r) => r.label || t(`reportFields.system.${r.key}`, { defaultValue: r.key }),
                    },
                    {
                      title: t('run.fieldValue'),
                      key: 'value',
                      render: (_, r) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatValue(r.v, r.type)}</span>,
                    },
                    {
                      title: t('run.fieldFrom'),
                      key: 'src',
                      render: (_, r) => (
                        <span>
                          {t(`run.fieldSource.${r.src}`)}
                          {r.q && (
                            <Typography.Text
                              type="secondary"
                              title={r.at}
                              style={{ display: 'block', fontSize: 12, maxWidth: 360 }}
                              ellipsis
                            >
                              {r.q}
                            </Typography.Text>
                          )}
                        </span>
                      ),
                    },
                  ]}
                />
              ),
            },
          ]}
        />
      )}
    </div>
  )
}
