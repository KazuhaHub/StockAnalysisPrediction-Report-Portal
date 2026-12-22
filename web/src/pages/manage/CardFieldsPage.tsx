import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Alert, App, Button, Card, Checkbox, Dropdown, Empty, Flex, Input, InputNumber, Segmented, Select, Space, Switch, Tag, Typography, theme, type InputRef } from 'antd'
import { DeleteOutlined, DownOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api, ApiError, errText } from '../../api/client'
import type {
  AdminFieldKey,
  CardColor,
  CardFieldsAdminResp,
  CardFormat,
  CardLayoutItem,
  CardSampleResp,
  CardsPayload,
  FieldSource,
  Group,
} from '../../api/types'
import SideDrawer from '../../components/SideDrawer'
import CardTable from '../../components/CardTable'
import Confirm from '../../components/Confirm'
import LoadGate from '../../components/LoadGate'
import StatusTag from '../../components/StatusTag'
import ReportCard from '../../components/ReportCard'
import { toneColour } from '../../components/CardItems'
import { evalCardItem, prepareCards } from '../../lib/cardFields'
import { LIVE, parseFormula, type FormulaError } from '../../lib/cardFormula'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { notifyError } from '../../lib/notify'
import { useHomeQuoteBatch } from '../../lib/useHomeQuotes'
import type { Translate } from '../../lib/translate'
import { useMarketTone } from '../../lib/useMarketTone'
import { useNarrow } from '../../lib/useNarrow'
import { useLoadFailure } from '../../lib/useOnReconnect'
import { DragHandle, SortableItem, SortableWrapper } from './dnd'
import SettingsSaveBar from './SettingsSaveBar'
import useSettingsDraft from './useSettingsDraft'

// Home cards (ADR 0052): which lines every home card shows, in what order, computed how. The whole
// layout is one draft saved as one document with the revision it was read at; the server validates
// it again on save and names the item at fault.

const REPORT_PRICE = 'report_price'
const MAX_VISIBLE_CEILING = 8
const FORMATS: CardFormat[] = ['percent', 'price', 'number']
const SOURCES: FieldSource[] = ['system', 'ingest', 'extract']

type Layout = { maxVisible: number; phoneMax: number; items: CardLayoutItem[] }
type Meta = Pick<CardFieldsAdminResp, 'keys' | 'broken' | 'limits' | 'today'>
type EditItem = CardLayoutItem & { label: string; formula: string }
type Editing = { isNew: boolean; item: EditItem }

const textual = (type: string | undefined) => type === 'text' || type === 'enum' || type === 'date'

function keyName(k: Pick<AdminFieldKey, 'key' | 'label' | 'source'>, t: (key: string) => string): string {
  if (k.label) return k.label
  return k.source === 'system' ? t(`reportFields.system.${k.key}`) : k.key
}

function newItemID(taken: string[]): string {
  for (let n = 1; ; n++) {
    const id = `item_${n}`
    if (!taken.includes(id)) return id
  }
}

/**
 * Keeps format and colour consistent with what the formula is when it changes: a lone text, enum or
 * date field is shown as text and nothing else is, and a colour only applies to what can carry it.
 */
export function reconcileItem<T extends CardLayoutItem>(item: T, formula: string, keys: AdminFieldKey[]): T {
  const types: Record<string, string> = {}
  for (const k of keys) types[k.key] = k.type
  const r = parseFormula(formula, types)
  const next: T = { ...item, formula }
  if (!r.ok) return next
  if (r.formula.text) {
    next.format = 'text'
    delete next.digits
    next.color = types[r.formula.refs[0]] === 'enum' && item.color !== 'none' ? 'enum' : 'none'
  } else {
    if (next.format === 'text' || !next.format) next.format = 'number'
    if (next.color === 'enum' || !next.color) next.color = 'sign'
  }
  return next
}

function formulaErrorText(e: FormulaError, t: Translate): string {
  return t(`cardFields.formulaError.${e.code}`, { pos: e.pos + 1, subject: e.subject ?? '' })
}

export default function CardFieldsPage() {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const { token } = theme.useToken()
  const market = useMarketTone()
  const narrow = useNarrow()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const draft = useSettingsDraft<Layout>({ maxVisible: 4, phoneMax: 2, items: [] })
  const [meta, setMeta] = useState<Meta | null>(null)
  const revision = useRef(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  // Why the server refused an item on the last save, by item id.
  const [itemErrors, setItemErrors] = useState<Record<string, string>>({})
  const [editing, setEditing] = useState<Editing | null>(null)
  const [symbolInput, setSymbolInput] = useState('')
  const [symbol, setSymbol] = useState('')
  const [sample, setSample] = useState<CardSampleResp | null>(null)
  const [sampleDone, setSampleDone] = useState(false)
  const [phonePreview, setPhonePreview] = useState(false)
  const formulaRef = useRef<InputRef>(null)
  const caret = useRef<number | null>(null)

  const load = (opts?: LoadOpts) => {
    setError('')
    return api
      .get<CardFieldsAdminResp>('/api/admin/card-fields')
      .then((r) => {
        revision.current = r.layout.revision
        setMeta({ keys: r.keys, broken: r.broken ?? {}, limits: r.limits, today: r.today })
        draft.accept({ maxVisible: r.layout.maxVisible, phoneMax: r.layout.phoneMax, items: r.layout.items })
      })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  // The preview card's data. It is additive: the page does not wait for it.
  useEffect(() => {
    let cancelled = false
    setSampleDone(false)
    api
      .get<CardSampleResp>(`/api/admin/card-fields/sample${symbol ? `?symbol=${encodeURIComponent(symbol)}` : ''}`)
      .then((r) => { if (!cancelled) setSample(r) })
      .catch(() => { if (!cancelled) setSample(null) })
      .finally(() => { if (!cancelled) setSampleDone(true) })
    return () => { cancelled = true }
  }, [symbol])

  const keys = meta?.keys ?? []
  const limits = meta?.limits ?? { items: 8, label: 24, formula: 200, maxAgeDays: 3650 }
  const { maxVisible, phoneMax, items } = draft.value
  const setItems = (next: CardLayoutItem[]) => draft.patch({ items: next })
  const enabledCount = items.filter((i) => !i.builtin && i.enabled).length
  const types = useMemo(() => Object.fromEntries(keys.map((k) => [k.key, k.type])), [keys])

  const toPayload = (list: CardLayoutItem[]): CardsPayload => ({
    items: list
      .filter((i) => i.enabled)
      .map((i) => ({
        id: i.id,
        builtin: i.builtin,
        label: i.label,
        formula: i.formula,
        format: i.format,
        digits: i.digits,
        color: i.color,
        hide: i.hide ?? {},
      })),
    keys: Object.fromEntries(keys.map((k) => [k.key, { type: k.type, label: keyName(k, t), source: k.source, enumValues: k.enumValues }])),
    maxVisible,
    phoneMax,
    // The panel date, as the home feed uses; the browser's own clock may sit on another day.
    today: meta?.today ?? '',
  })
  const prepared = useMemo(() => prepareCards(toPayload(items)), [items, keys, maxVisible, phoneMax]) // eslint-disable-line react-hooks/exhaustive-deps
  // Asked and looked up as the home page does: "<market>:<symbol>" in, "<market><symbol>" out.
  const quoteKey = sample?.market && sample.symbol ? `${sample.market}:${sample.symbol}` : ''
  const { quotes, answered } = useHomeQuoteBatch(useMemo(() => (quoteKey ? [quoteKey] : []), [quoteKey]), prepared.needsQuotes && !!quoteKey)
  const quote = sample?.market ? quotes.get(`${sample.market}${sample.symbol}`) : undefined

  const group: Group | null = sample
    ? { key: sample.symbol, symbol: sample.symbol, market: sample.market, name: sample.name ?? sample.symbol, date: sample.date ?? '', kind: '', kinds: [], src: 'new', n: 0, members: [], fields: sample.values }
    : null

  const save = async () => {
    setSaving(true)
    try {
      const r = await api.post<{ ok: boolean; revision: number }>('/api/admin/card-fields', { revision: revision.current, ...draft.value })
      revision.current = r.revision
      draft.accept(draft.value)
      setItemErrors({})
      message.success(t('common.saved'))
      void api
        .get<CardFieldsAdminResp>('/api/admin/card-fields')
        .then((fresh) => setMeta({ keys: fresh.keys, broken: fresh.broken ?? {}, limits: fresh.limits, today: fresh.today }))
        .catch(() => undefined)
    } catch (e) {
      if (e instanceof ApiError && e.code === 'stale_revision') notifyError(t('cardFields.stale'))
      else if (e instanceof ApiError && e.code === 'card_fields_invalid') {
        const d = (e.data ?? {}) as { item?: string; reason?: string; error?: string; formula?: { code: string; pos: number } }
        const id = d.item ?? ''
        const why = d.formula
          ? formulaErrorText({ code: d.formula.code as FormulaError['code'], pos: d.formula.pos }, t)
          : d.reason
            ? t(`cardFields.reason.${d.reason}`)
            : d.error ?? e.message
        setItemErrors({ [id]: why })
        const named = items.find((i) => i.id === id)
        notifyError(t('cardFields.invalid', { item: named?.label || id }))
      } else notifyError(errText(e, t))
    } finally {
      setSaving(false)
    }
  }

  const toggle = (id: string, on: boolean) => setItems(items.map((i) => (i.id === id ? { ...i, enabled: on } : i)))

  const openEditor = (item: CardLayoutItem | null) => {
    caret.current = null
    setEditing(
      item
        ? { isNew: false, item: { ...structuredClone(item), label: item.label ?? '', formula: item.formula ?? '' } }
        : {
            isNew: true,
            item: { id: newItemID(items.map((i) => i.id)), enabled: enabledCount < limits.items, label: '', formula: '', format: 'percent', color: 'sign', hide: { afterHorizon: true } },
          },
    )
  }

  // ---- the editor's live check ----
  const it = editing?.item
  const parsed = it ? parseFormula(it.formula, types) : null
  const labelLen = it ? [...it.label.trim()].length : 0
  const labelOK = labelLen >= 1 && labelLen <= limits.label
  const formulaOK = !!parsed && parsed.ok
  const isText = !!parsed && parsed.ok && parsed.formula.text
  const loneKey = isText && parsed && parsed.ok ? keys.find((k) => k.key === parsed.formula.refs[0]) : undefined

  const patchItem = (p: Partial<CardLayoutItem>) => setEditing((e) => (e ? { ...e, item: { ...e.item, ...p } } : e))
  const setFormula = (formula: string) => setEditing((e) => (e ? { ...e, item: reconcileItem(e.item, formula, keys) } : e))

  const insert = (key: string) => {
    if (!it) return
    const cur = it.formula
    const pos = Math.min(caret.current ?? cur.length, cur.length)
    const before = cur.slice(0, pos)
    const sep = before && !/[\s(,]$/.test(before) ? ' ' : ''
    const at = (before + sep + key).length
    caret.current = at
    setFormula(before + sep + key + cur.slice(pos))
    window.requestAnimationFrame(() => {
      formulaRef.current?.focus()
      formulaRef.current?.input?.setSelectionRange(at, at)
    })
  }
  const remember = (el: HTMLInputElement) => { caret.current = el.selectionStart }

  const priceKey = (): string => {
    const own = parsed && parsed.ok ? parsed.formula.refs.find((r) => types[r] === 'price' && r !== REPORT_PRICE) : undefined
    return own ?? (types.expected_price ? 'expected_price' : keys.find((k) => k.type === 'price' && k.key !== REPORT_PRICE)?.key ?? '')
  }
  const applyTemplate = (kind: 'live' | 'report' | 'raw') => {
    if (!it) return
    const k = priceKey()
    const formula = kind === 'live' ? `${k} / live - 1` : kind === 'report' ? `${k} / ${REPORT_PRICE} - 1` : parsed && parsed.ok && parsed.formula.refs.find((r) => r !== LIVE) || k
    const seed: EditItem = { ...it, format: kind === 'raw' ? 'number' : 'percent', color: 'sign' }
    const base: EditItem = reconcileItem(seed, formula, keys)
    if (kind === 'raw' && base.format !== 'text') {
      const ty = types[formula]
      base.format = ty === 'price' ? 'price' : ty === 'ratio' ? 'percent' : 'number'
      base.color = 'none'
    }
    caret.current = formula.length
    setEditing((e) => (e ? { ...e, item: base } : e))
  }

  const commit = () => {
    if (!editing || !labelOK || !formulaOK) return
    const hide = { afterHorizon: !!editing.item.hide?.afterHorizon, ...(editing.item.hide?.maxAgeDays ? { maxAgeDays: editing.item.hide.maxAgeDays } : {}) }
    const clean: CardLayoutItem = { ...editing.item, label: editing.item.label.trim(), hide }
    if (clean.format === 'text' || clean.digits == null) delete clean.digits
    setItems(editing.isNew ? [...items, clean] : items.map((i) => (i.id === clean.id ? clean : i)))
    setItemErrors((m) => { const n = { ...m }; delete n[clean.id]; return n })
    setEditing(null)
  }

  // What the editor shows for the formula against the preview card's values.
  const check = useMemo(() => {
    if (!it || !parsed || !parsed.ok) return null
    const p = prepareCards(toPayload([{ ...it, enabled: true }]))
    if (p.items.length === 0) return null
    const d = evalCardItem(p, p.items[0], sample?.values, quote, answered)
    return { d, tone: d.state === 'shown' ? d.tone : 'neutral' as const }
  }, [it, parsed, sample, quote, answered]) // eslint-disable-line react-hooks/exhaustive-deps

  const valueOf = (key: string): { text: string; note?: string } => {
    if (key === LIVE) {
      if (quote && quote.last > 0) return { text: String(quote.last / 100) }
      const rp = sample?.values[REPORT_PRICE]
      return rp ? { text: rp.v, note: t('cardFields.check.atReport') } : { text: '' }
    }
    return { text: sample?.values[key]?.v ?? '' }
  }

  const menuItems = [
    {
      type: 'group' as const,
      key: 'quote',
      label: t('cardFields.group.quote'),
      children: [{ key: LIVE, label: <FieldOption name={t('cardFields.livePrice')} sub={`${LIVE} · ${t('cardFields.liveHint')}`} /> }],
    },
    ...SOURCES.map((s) => ({
      type: 'group' as const,
      key: `src-${s}`,
      label: t(`reportFields.source.${s}`),
      children: keys.filter((k) => k.source === s).map((k) => ({ key: k.key, label: <FieldOption name={keyName(k, t)} sub={`${k.key} · ${t(`reportFields.type.${k.type}`)}`} /> })),
    })).filter((g) => g.children.length > 0),
  ]

  const describe = (i: CardLayoutItem): ReactNode =>
    i.builtin ? (
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('cardFields.builtinHint')}</Typography.Text>
    ) : (
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        <Typography.Text code style={{ fontSize: 12 }}>{i.formula}</Typography.Text>
        {i.format ? ` ${t(`cardFields.format.${i.format}`)}` : ''}
        {i.hide?.afterHorizon ? ` · ${t('cardFields.hideAfterHorizonShort')}` : ''}
      </Typography.Text>
    )

  const checkBody = (): ReactNode => {
    if (!it || !it.formula.trim()) return <Typography.Text type="secondary">{t('cardFields.check.empty')}</Typography.Text>
    if (!parsed) return null
    if (!parsed.ok) {
      return <Alert type="error" showIcon role="alert" title={formulaErrorText(parsed.error, t)} />
    }
    const d = check?.d
    return (
      <Flex vertical gap={8}>
        <CardTable<{ key: string }>
          size="small"
          pagination={false}
          rowKey="key"
          dataSource={parsed.formula.refs.map((k) => ({ key: k }))}
          columns={[
            { title: t('cardFields.check.name'), key: 'n', render: (_: unknown, r) => (r.key === LIVE ? t('cardFields.livePrice') : keyName(keys.find((k) => k.key === r.key) ?? { key: r.key, label: '', source: 'ingest' }, t)) },
            { title: t('cardFields.check.key'), key: 'k', render: (_: unknown, r) => <Typography.Text code>{r.key}</Typography.Text> },
            {
              title: t('cardFields.check.value'),
              key: 'v',
              render: (_: unknown, r) => {
                const v = valueOf(r.key)
                return v.text ? <span>{v.text}{v.note && <Typography.Text type="secondary"> ({v.note})</Typography.Text>}</span> : <Typography.Text type="secondary">{t('cardFields.check.noValue')}</Typography.Text>
              },
            },
          ]}
        />
        <div data-testid="formula-result">
          {t('cardFields.check.result')}{' '}
          {d?.state === 'shown' ? (
            <Typography.Text strong style={{ color: toneColour(d.tone, market, token) }}>{d.text}</Typography.Text>
          ) : d?.state === 'pending' ? (
            <Typography.Text type="secondary">…</Typography.Text>
          ) : d?.state === 'none' ? (
            <Typography.Text type="secondary">{t(d.reason === 'hidden' ? 'cardFields.check.hidden' : 'cardFields.check.missing', { symbol: sample?.name || sample?.symbol || '' })}</Typography.Text>
          ) : null}
        </div>
      </Flex>
    )
  }

  const colorOptions = (): { value: CardColor; label: string }[] => {
    if (isText) return loneKey?.type === 'enum' ? [{ value: 'enum', label: t('cardFields.color.enum') }, { value: 'none', label: t('cardFields.color.none') }] : [{ value: 'none', label: t('cardFields.color.none') }]
    return [{ value: 'sign', label: t('cardFields.color.sign') }, { value: 'none', label: t('cardFields.color.none') }]
  }

  const ready = !!labelOK && formulaOK

  return (
    <LoadGate loading={loading} error={error} onRetry={load}>
      <Flex gap={16} wrap align="flex-start">
        <Card
          size="small"
          style={{ flex: '1 1 460px', minWidth: 0 }}
          title={t('cardFields.listTitle')}
          extra={<Button icon={<PlusOutlined />} onClick={() => openEditor(null)}>{t('cardFields.add')}</Button>}
        >
          <Typography.Paragraph type="secondary">{t('cardFields.intro', { max: limits.items, enabled: enabledCount })}</Typography.Paragraph>
          <Flex gap={16} wrap align="center" style={{ marginBottom: 12 }}>
            <Space size={6}>
              <Typography.Text>{t('cardFields.maxVisible')}</Typography.Text>
              <Select
                aria-label={t('cardFields.maxVisible')}
                style={{ width: 72 }}
                value={maxVisible}
                options={Array.from({ length: MAX_VISIBLE_CEILING }, (_, n) => ({ value: n + 1, label: n + 1 }))}
                onChange={(v: number) => draft.patch({ maxVisible: v, phoneMax: Math.min(phoneMax, v) })}
              />
            </Space>
            <Space size={6}>
              <Typography.Text>{t('cardFields.phoneMax')}</Typography.Text>
              <Select
                aria-label={t('cardFields.phoneMax')}
                style={{ width: 72 }}
                value={Math.min(phoneMax, maxVisible)}
                options={Array.from({ length: maxVisible }, (_, n) => ({ value: n + 1, label: n + 1 }))}
                onChange={(v: number) => draft.patch({ phoneMax: v })}
              />
            </Space>
          </Flex>
          <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>{t('cardFields.layoutHint')}</Typography.Paragraph>
          <SortableWrapper ids={items.map((i) => i.id)} onReorder={(ids) => setItems(ids.map((id) => items.find((i) => i.id === id)!))}>
            {items.map((i) => {
              const blocked = !i.builtin && !i.enabled && enabledCount >= limits.items
              const broken = meta?.broken[i.id]
              const refused = itemErrors[i.id]
              return (
                <SortableItem key={i.id} id={i.id}>
                  <Flex
                    data-testid={`card-item-row-${i.id}`}
                    align="center"
                    gap={10}
                    wrap
                    style={{
                      padding: '6px 10px',
                      borderRadius: token.borderRadius,
                      border: `1px solid ${refused ? token.colorError : token.colorBorderSecondary}`,
                      background: token.colorBgContainer,
                      opacity: i.enabled ? 1 : 0.55,
                    }}
                  >
                    <DragHandle label={t('common.reorder')} />
                    <Flex vertical style={{ flex: 1, minWidth: 160 }}>
                      <Flex gap={6} align="center" wrap>
                        <Typography.Text strong>{i.builtin ? t('cardFields.quote') : i.label}</Typography.Text>
                        {i.builtin && <Tag style={{ marginInlineEnd: 0 }}>{t('cardFields.builtinTag')}</Tag>}
                        {broken && <StatusTag tone="error" title={broken.error} style={{ marginInlineEnd: 0 }}>{t('cardFields.broken')}</StatusTag>}
                      </Flex>
                      {describe(i)}
                      {broken && <Typography.Text type="danger" style={{ fontSize: 12 }}>{broken.formula ? formulaErrorText({ code: broken.formula.code as FormulaError['code'], pos: broken.formula.pos }, t) : broken.error}</Typography.Text>}
                      {refused && <Typography.Text type="danger" role="alert" style={{ fontSize: 12 }}>{refused}</Typography.Text>}
                    </Flex>
                    <Switch
                      checked={i.enabled}
                      disabled={blocked}
                      aria-label={t('cardFields.show', { name: i.builtin ? t('cardFields.quote') : i.label })}
                      title={blocked ? t('cardFields.limitReached', { max: limits.items }) : undefined}
                      onChange={(on) => toggle(i.id, on)}
                    />
                    {!i.builtin && (
                      <>
                        <Button type="text" size="small" icon={<EditOutlined />} aria-label={`${t('common.edit')} ${i.label}`} onClick={() => openEditor(i)} />
                        <Confirm
                          title={t('cardFields.deleteTitle', { name: i.label })}
                          okText={t('cardFields.deleteOk')}
                          onConfirm={() => setItems(items.filter((x) => x.id !== i.id))}
                        >
                          <Button type="text" size="small" danger icon={<DeleteOutlined />} aria-label={`${t('common.delete')} ${i.label}`} />
                        </Confirm>
                      </>
                    )}
                  </Flex>
                </SortableItem>
              )
            })}
          </SortableWrapper>
        </Card>

        <Card
          size="small"
          style={{ flex: '1 1 340px', minWidth: 0, maxWidth: 520, ...(narrow ? {} : { position: 'sticky', top: 0 }) }}
          title={t('cardFields.preview.title')}
          extra={
            <Segmented
              size="small"
              value={phonePreview ? 'phone' : 'desktop'}
              options={[{ value: 'desktop', label: t('cardFields.preview.desktop') }, { value: 'phone', label: t('cardFields.preview.phone') }]}
              onChange={(v) => setPhonePreview(v === 'phone')}
            />
          }
        >
          <Input.Search
            allowClear
            aria-label={t('cardFields.preview.symbol')}
            placeholder={t('cardFields.preview.symbolPlaceholder')}
            value={symbolInput}
            onChange={(e) => setSymbolInput(e.target.value)}
            onSearch={(v) => setSymbol(v.trim())}
            style={{ marginBottom: 12 }}
          />
          {group ? (
            <div style={{ maxWidth: phonePreview ? 360 : undefined }} data-testid="card-preview">
              <ReportCard g={group} cards={prepared} quote={quote} quotesAnswered={answered} phone={phonePreview} />
            </div>
          ) : sampleDone ? (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('cardFields.preview.none')} />
          ) : null}
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 8, marginBottom: 0 }}>{t('cardFields.preview.hint')}</Typography.Paragraph>
        </Card>
      </Flex>

      <SideDrawer
        open={editing !== null}
        title={editing?.isNew ? t('cardFields.addTitle') : t('cardFields.editTitle', { name: it?.label ?? '' })}
        size={560}
        className="rp-admin-editor-drawer"
        destroyOnHidden
        onClose={() => setEditing(null)}
        footer={
          <Flex justify="flex-end" gap={8}>
            <Button onClick={() => setEditing(null)}>{t('common.cancel')}</Button>
            <Button type="primary" disabled={!ready} onClick={commit}>{t('common.ok')}</Button>
          </Flex>
        }
      >
        {it && (
          <Flex vertical gap={16}>
            <div>
              <label htmlFor="cf-label"><Typography.Text strong>{t('cardFields.label')}</Typography.Text></label>
              <Input id="cf-label" value={it.label} status={it.label && !labelOK ? 'error' : undefined} onChange={(e) => patchItem({ label: e.target.value })} />
              <Typography.Text type={it.label && !labelOK ? 'danger' : 'secondary'} style={{ fontSize: 12 }}>
                {t('cardFields.labelHint', { max: limits.label })}
              </Typography.Text>
            </div>
            <div>
              <label htmlFor="cf-formula"><Typography.Text strong>{t('cardFields.formula')}</Typography.Text></label>
              <Flex gap={8}>
                <Input
                  id="cf-formula"
                  ref={formulaRef}
                  value={it.formula}
                  status={parsed && !parsed.ok && it.formula.trim() ? 'error' : undefined}
                  style={{ fontFamily: 'var(--ant-font-family-code, monospace)' }}
                  placeholder="expected_price / live - 1"
                  onChange={(e) => { remember(e.target); setFormula(e.target.value) }}
                  onBlur={(e) => remember(e.currentTarget)}
                  onKeyUp={(e) => remember(e.currentTarget)}
                  onClick={(e) => remember(e.currentTarget)}
                />
                <Dropdown trigger={['click']} menu={{ items: menuItems, onClick: ({ key }) => insert(key), style: { maxHeight: 360, overflowY: 'auto' } }}>
                  <Button>{t('cardFields.insertField')} <DownOutlined /></Button>
                </Dropdown>
              </Flex>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('cardFields.formulaHint')}</Typography.Text>
              <Flex gap={6} wrap align="center" style={{ marginTop: 8 }}>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('cardFields.templates')}</Typography.Text>
                <Button size="small" disabled={!priceKey()} onClick={() => applyTemplate('live')}>{t('cardFields.template.live')}</Button>
                <Button size="small" disabled={!priceKey()} onClick={() => applyTemplate('report')}>{t('cardFields.template.report')}</Button>
                <Button size="small" disabled={!priceKey()} onClick={() => applyTemplate('raw')}>{t('cardFields.template.raw')}</Button>
              </Flex>
            </div>
            <div>
              <Typography.Text strong>{t('cardFields.check.title', { symbol: sample?.name || sample?.symbol || '' })}</Typography.Text>
              <div style={{ marginTop: 6 }}>{checkBody()}</div>
            </div>
            <Flex gap={16} wrap>
              <div style={{ flex: '1 1 160px' }}>
                <label htmlFor="cf-format"><Typography.Text strong>{t('cardFields.formatLabel')}</Typography.Text></label>
                <Select
                  id="cf-format"
                  style={{ width: '100%' }}
                  value={it.format}
                  disabled={isText}
                  options={(isText ? (['text'] as CardFormat[]) : FORMATS).map((f) => ({ value: f, label: t(`cardFields.format.${f}`) }))}
                  onChange={(v: CardFormat) => patchItem({ format: v })}
                />
              </div>
              <div style={{ flex: '1 1 120px' }}>
                <label htmlFor="cf-digits"><Typography.Text strong>{t('cardFields.digits')}</Typography.Text></label>
                <InputNumber
                  id="cf-digits"
                  style={{ width: '100%' }}
                  min={0}
                  max={6}
                  precision={0}
                  disabled={isText}
                  placeholder={t('cardFields.digitsAuto')}
                  value={it.digits ?? null}
                  onChange={(v) => patchItem({ digits: v == null ? undefined : v })}
                />
              </div>
              <div style={{ flex: '1 1 200px' }}>
                <label htmlFor="cf-color"><Typography.Text strong>{t('cardFields.colorLabel')}</Typography.Text></label>
                <Select id="cf-color" style={{ width: '100%' }} value={it.color} options={colorOptions()} onChange={(v: CardColor) => patchItem({ color: v })} />
              </div>
            </Flex>
            <div>
              <Typography.Text strong>{t('cardFields.hide.title')}</Typography.Text>
              <div>
                <Checkbox checked={!!it.hide?.afterHorizon} onChange={(e) => patchItem({ hide: { ...it.hide, afterHorizon: e.target.checked } })}>{t('cardFields.hide.afterHorizon')}</Checkbox>
              </div>
              <Flex gap={8} align="center" wrap style={{ marginTop: 6 }}>
                <Typography.Text>{t('cardFields.hide.olderThan')}</Typography.Text>
                <InputNumber
                  aria-label={t('cardFields.hide.olderThan')}
                  min={0}
                  max={limits.maxAgeDays}
                  precision={0}
                  style={{ width: 96 }}
                  placeholder={t('cardFields.hide.never')}
                  value={it.hide?.maxAgeDays || null}
                  onChange={(v) => patchItem({ hide: { ...it.hide, maxAgeDays: v ?? 0 } })}
                />
                <Typography.Text>{t('cardFields.hide.days')}</Typography.Text>
              </Flex>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('cardFields.hide.hint')}</Typography.Text>
            </div>
          </Flex>
        )}
      </SideDrawer>

      <SettingsSaveBar dirty={draft.dirty} saving={saving} onSave={save} onDiscard={draft.discard} />
    </LoadGate>
  )
}

function FieldOption({ name, sub }: { name: string; sub: string }) {
  return (
    <div style={{ lineHeight: 1.3, padding: '2px 0' }}>
      <div>{name}</div>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>{sub}</Typography.Text>
    </div>
  )
}
