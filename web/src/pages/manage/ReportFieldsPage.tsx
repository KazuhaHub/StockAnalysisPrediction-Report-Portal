import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Alert, App, Button, Card, Checkbox, Drawer, Flex, Input, Segmented, Select, Space, Tabs, Tag, Typography, theme } from 'antd'
import { DeleteOutlined, EditOutlined, PlayCircleOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { api, ApiError, errText } from '../../api/client'
import type {
  DryRunResp,
  DryRunRow,
  EnumValue,
  ExtractRule,
  FieldSource,
  FieldTone,
  FieldType,
  ReextractStatus,
  ReportField,
  ReportFieldsAdminResp,
} from '../../api/types'
import type { ColumnsType } from 'antd/es/table'
import CardTable from '../../components/CardTable'
import { useTableView } from '../../components/TableView'
import Confirm from '../../components/Confirm'
import StatusTag from '../../components/StatusTag'
import LoadGate from '../../components/LoadGate'
import { settleOnAnswer, type LoadOpts } from '../../lib/loadFailure'
import { notifyError } from '../../lib/notify'
import { useNarrow } from '../../lib/useNarrow'
import { useLoadFailure } from '../../lib/useOnReconnect'
import SettingsSaveBar from './SettingsSaveBar'
import useSettingsDraft from './useSettingsDraft'

// Report fields (ADR 0052): the dictionary of structured data a report may carry. The whole list is
// one draft, saved as one document with the revision it was read at; the server validates it again.

const KEY_RE = /^[a-z][a-z0-9_]{1,31}$/
const RESERVED_KEY = 'live'
const FIELD_TYPES: FieldType[] = ['price', 'ratio', 'number', 'text', 'enum', 'date']
const TONES: FieldTone[] = ['up', 'down', 'neutral']
const POLL_MS = 2000
// Below this share of reports carrying a field, its coverage is flagged.
const LOW_COVERAGE = 0.9

type Meta = Pick<ReportFieldsAdminResp, 'rtypes' | 'coverage' | 'usedBy' | 'reextract'>
type Edit = { isNew: boolean; field: ReportField }

type KeyProblem = 'format' | 'reserved' | 'taken' | null
function keyProblem(key: string, taken: string[]): KeyProblem {
  if (key === RESERVED_KEY) return 'reserved'
  if (!KEY_RE.test(key)) return 'format'
  return taken.includes(key) ? 'taken' : null
}

const blankField = (): ReportField => ({
  key: '',
  label: '',
  type: 'price',
  rtypes: [],
  source: 'ingest',
  internalOnly: false,
})

/** What a field is called: its label, or the translated name of a system field that has none. */
function fieldName(f: Pick<ReportField, 'key' | 'label' | 'source'>, t: (k: string) => string): string {
  if (f.label) return f.label
  return f.source === 'system' ? t(`reportFields.system.${f.key}`) : f.key
}

/** Drops what the field's type and source do not use, so the saved document carries no leftovers. */
function normalise(f: ReportField): ReportField {
  const out: ReportField = { ...f, label: f.label.trim() }
  if (f.type === 'enum') out.enumValues = (f.enumValues ?? []).filter((e) => e.v.trim() !== '').map((e) => ({ v: e.v.trim(), tone: e.tone }))
  else delete out.enumValues
  if (f.source !== 'extract') delete out.rule
  else if (f.rule) out.rule = f.rule.kind === 'regex' ? { kind: 'regex', pattern: f.rule.pattern ?? '' } : { kind: 'label', section: f.rule.section ?? '', contains: f.rule.contains ?? '' }
  if (!out.desc) delete out.desc
  return out
}

const ruleOf = (f: ReportField) => JSON.stringify(f.source === 'extract' ? normalise(f).rule ?? null : null) + `|${f.type}|${f.rtypes.join(',')}|${JSON.stringify(f.enumValues ?? null)}`

/** The first reason a field cannot be applied, or '' when it can. Messages are translation keys. */
function problem(f: ReportField, isNew: boolean, taken: string[]): string {
  if (f.source === 'system') return ''
  if (isNew) {
    const k = keyProblem(f.key, taken)
    if (k) return `reportFields.keyError.${k}`
  }
  if (!f.label.trim()) return 'reportFields.problem.label'
  if (f.rtypes.length === 0) return 'reportFields.problem.rtypes'
  if (f.type === 'enum') {
    const vals = (f.enumValues ?? []).map((e) => e.v.trim()).filter(Boolean)
    if (vals.length === 0) return 'reportFields.problem.enum'
    if (new Set(vals).size !== vals.length) return 'reportFields.problem.enumDuplicate'
  }
  if (f.source === 'extract') {
    const r = f.rule
    if (!r || (r.kind === 'regex' ? !(r.pattern ?? '').trim() : !(r.contains ?? '').trim())) return 'reportFields.problem.rule'
  }
  return ''
}

function Highlighted({ line, value }: { line: string; value?: string }) {
  const { token } = theme.useToken()
  const at = value ? line.indexOf(value) : -1
  if (!value || at < 0) return <>{line}</>
  return (
    <>
      {line.slice(0, at)}
      <mark style={{ background: token.colorWarningBg, color: 'inherit', padding: '0 2px', borderRadius: token.borderRadiusXS }}>{value}</mark>
      {line.slice(at + value.length)}
    </>
  )
}

export default function ReportFieldsPage() {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const narrow = useNarrow()
  const { catchLoad, retryKey } = useLoadFailure({ guardDrafts: true })
  const draft = useSettingsDraft<{ fields: ReportField[] }>({ fields: [] })
  const [meta, setMeta] = useState<Meta | null>(null)
  const revision = useRef(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [edit, setEdit] = useState<Edit | null>(null)
  const [tab, setTab] = useState('basic')
  const [dry, setDry] = useState<{ running: boolean; resp?: DryRunResp }>({ running: false })
  const [offers, setOffers] = useState<string[]>([])
  const dryToken = useRef(0)

  const load = (opts?: LoadOpts) => {
    setError('')
    return api
      .get<ReportFieldsAdminResp>('/api/admin/report-fields')
      .then((r) => {
        revision.current = r.revision
        setMeta({ rtypes: r.rtypes, coverage: r.coverage, usedBy: r.usedBy, reextract: r.reextract ?? {} })
        draft.accept({ fields: r.fields })
      })
      .then(...settleOnAnswer(() => setLoading(false), opts))
      .catch(catchLoad(setError, opts))
  }
  useEffect(() => { void load() }, [retryKey]) // eslint-disable-line react-hooks/exhaustive-deps

  // The part of the document that changes without an edit: coverage and the progress of a re-run.
  const refreshMeta = useCallback(async () => {
    try {
      const r = await api.get<ReportFieldsAdminResp>('/api/admin/report-fields')
      setMeta((m) => (m ? { ...m, coverage: r.coverage, usedBy: r.usedBy, reextract: r.reextract ?? {} } : m))
    } catch {
      /* the next tick tries again */
    }
  }, [])
  const anyRunning = !!meta && Object.values(meta.reextract).some((s: ReextractStatus) => s.running)
  useEffect(() => {
    if (!anyRunning) return
    const id = window.setInterval(() => void refreshMeta(), POLL_MS)
    return () => window.clearInterval(id)
  }, [anyRunning, refreshMeta])

  const fields = draft.value.fields
  const setFields = (next: ReportField[]) => draft.patch({ fields: next })

  const save = async () => {
    setSaving(true)
    const before = draft.saved?.fields ?? []
    try {
      const r = await api.post<{ ok: boolean; revision: number }>('/api/admin/report-fields', { revision: revision.current, fields })
      revision.current = r.revision
      draft.accept({ fields })
      message.success(t('common.saved'))
      // An extract field whose rule (or what it reads into) changed: its existing reports still
      // carry values from the old rule.
      setOffers(
        fields
          .filter((f) => f.source === 'extract')
          .filter((f) => {
            const old = before.find((b) => b.key === f.key)
            return !old || old.source !== 'extract' || ruleOf(old) !== ruleOf(f)
          })
          .map((f) => f.key),
      )
      void refreshMeta()
    } catch (e) {
      const item = (e instanceof ApiError ? (e.data as { item?: string } | undefined)?.item : undefined) ?? ''
      if (e instanceof ApiError && e.code === 'stale_revision') notifyError(t('reportFields.stale'))
      else if (e instanceof ApiError && e.code === 'field_in_use') notifyError(t('reportFields.inUse', { item }))
      else notifyError(errText(e, t))
    } finally {
      setSaving(false)
    }
  }

  const reextract = async (key: string) => {
    setOffers((o) => o.filter((k) => k !== key))
    try {
      await api.post(`/api/admin/report-fields/${encodeURIComponent(key)}/reextract`, {})
    } catch (e) {
      if (!(e instanceof ApiError && e.code === 'reextract_running')) notifyError(errText(e, t))
    }
    void refreshMeta()
  }

  const openEdit = (f: ReportField | null) => {
    setTab('basic')
    setDry({ running: false })
    dryToken.current++
    setEdit(f ? { isNew: false, field: structuredClone(f) } : { isNew: true, field: blankField() })
  }
  const closeEdit = () => {
    dryToken.current++
    setEdit(null)
  }
  const patchField = (p: Partial<ReportField>) => setEdit((e) => (e ? { ...e, field: { ...e.field, ...p } } : e))

  const taken = useMemo(() => fields.map((f) => f.key), [fields])
  const issue = edit ? problem(edit.field, edit.isNew, taken) : ''

  const apply = () => {
    if (!edit || issue) return
    const f = normalise(edit.field)
    setFields(edit.isNew ? [...fields, f] : fields.map((x) => (x.key === f.key ? f : x)))
    closeEdit()
  }

  const runDry = async () => {
    if (!edit) return
    const mine = ++dryToken.current
    setDry({ running: true })
    try {
      const resp = await api.post<DryRunResp>('/api/admin/report-fields/dry-run', normalise(edit.field))
      if (mine === dryToken.current) setDry({ running: false, resp })
    } catch (e) {
      if (mine === dryToken.current) setDry({ running: false })
      notifyError(errText(e, t))
    }
  }

  const sourceLabel = (s: FieldSource) => t(`reportFields.source.${s}`)

  const columns: ColumnsType<ReportField> = [
    {
      title: t('reportFields.col.name'),
      key: 'name',
      width: 260,
      minWidth: 160,
      render: (_: unknown, f: ReportField) => (
        <div>
          <Space size={6} wrap>
            <Typography.Text strong>{fieldName(f, t)}</Typography.Text>
            {f.internalOnly && <Tag style={{ marginInlineEnd: 0 }}>{t('reportFields.internalOnly')}</Tag>}
          </Space>
          {f.desc && <div><Typography.Text type="secondary" style={{ fontSize: 12 }}>{f.desc}</Typography.Text></div>}
        </div>
      ),
    },
    { title: t('reportFields.col.key'), key: 'k', width: 140, minWidth: 100, render: (_: unknown, f: ReportField) => <Typography.Text code>{f.key}</Typography.Text> },
    { title: t('reportFields.col.type'), key: 'type', width: 110, minWidth: 80, render: (_: unknown, f: ReportField) => t(`reportFields.type.${f.type}`) },
    {
      title: t('reportFields.col.rtypes'),
      key: 'rtypes',
      width: 150,
      minWidth: 100,
      render: (_: unknown, f: ReportField) => (f.rtypes.length ? <Space size={4} wrap>{f.rtypes.map((r) => <Tag key={r} style={{ marginInlineEnd: 0 }}>{r}</Tag>)}</Space> : '—'),
    },
    {
      title: t('reportFields.col.source'),
      key: 'source',
      width: 150,
      minWidth: 100,
      render: (_: unknown, f: ReportField) => {
        const s = meta?.reextract[f.key]
        return (
          <div>
            <Tag style={{ marginInlineEnd: 0 }}>{sourceLabel(f.source)}</Tag>
            {s?.running && <div><Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.reextract.running', { done: s.done, hits: s.hits })}</Typography.Text></div>}
            {s && !s.running && s.error && <div><Typography.Text type="danger" style={{ fontSize: 12 }}>{s.error}</Typography.Text></div>}
          </div>
        )
      },
    },
    {
      title: t('reportFields.col.coverage'),
      key: 'coverage',
      width: 120,
      minWidth: 90,
      render: (_: unknown, f: ReportField) => {
        const c = meta?.coverage[f.key]
        if (!c || c.total === 0) return <Typography.Text type="secondary">{t('reportFields.coverage.none')}</Typography.Text>
        const low = c.hits / c.total < LOW_COVERAGE
        return (
          <Typography.Text type={low ? 'warning' : undefined} title={low ? t('reportFields.coverage.low') : undefined}>
            {c.hits} / {c.total}
          </Typography.Text>
        )
      },
    },
    {
      title: t('reportFields.col.usedBy'),
      key: 'used',
      width: 180,
      minWidth: 110,
      render: (_: unknown, f: ReportField) => {
        const u = meta?.usedBy[f.key] ?? []
        return u.length ? <Space size={4} wrap>{u.map((n, i) => <Tag key={`${i}:${n}`} style={{ marginInlineEnd: 0 }}>{n}</Tag>)}</Space> : '—'
      },
    },
    {
      title: '',
      key: 'actions',
      fixed: 'right',
      align: 'right',
      width: 96,
      minWidth: 80,
      render: (_: unknown, f: ReportField) => (
        <Space size={0} onClick={(e) => e.stopPropagation()}>
          <Button type="text" size="small" icon={<EditOutlined />} aria-label={`${t('common.edit')} ${fieldName(f, t)}`} onClick={() => openEdit(f)} />
          {f.source !== 'system' && (
            <Confirm
              title={t('reportFields.deleteTitle', { name: fieldName(f, t) })}
              okText={t('reportFields.deleteOk')}
              description={(meta?.usedBy[f.key] ?? []).length ? t('reportFields.deleteUsed', { items: (meta?.usedBy[f.key] ?? []).join(t('common.listSeparator')) }) : undefined}
              onConfirm={() => setFields(fields.filter((x) => x.key !== f.key))}
            >
              <Button type="text" size="small" danger icon={<DeleteOutlined />} aria-label={`${t('common.delete')} ${fieldName(f, t)}`} />
            </Confirm>
          )}
        </Space>
      ),
    },
  ]
  const view = useTableView('report-fields', columns, ['name', 'actions'])

  const dryColumns = [
    { title: t('reportFields.dry.report'), key: 'r', render: (_: unknown, r: DryRunRow) => <span>{r.name || r.symbol} <Typography.Text type="secondary">{r.date}</Typography.Text></span> },
    {
      title: t('reportFields.dry.value'),
      key: 'v',
      render: (_: unknown, r: DryRunRow) =>
        r.ok ? <StatusTag tone="success" style={{ marginInlineEnd: 0 }}>{r.value}</StatusTag> : <StatusTag tone="warning" style={{ marginInlineEnd: 0 }}>{t(`reportFields.miss.${r.miss ?? 'no_value'}`)}</StatusTag>,
    },
    {
      title: t('reportFields.dry.line'),
      key: 'l',
      render: (_: unknown, r: DryRunRow) =>
        r.line ? (
          <div>
            <div style={{ fontSize: 13, overflowWrap: 'anywhere' }}>{r.ok ? <Highlighted line={r.line} value={r.value} /> : r.line}</div>
            {r.at && <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.dry.at', { at: r.at })}</Typography.Text>}
          </div>
        ) : '—',
    },
  ]

  const f = edit?.field
  const isSystem = f?.source === 'system'
  const readOnlyHint = isSystem ? t('reportFields.systemHint') : undefined
  const keyIssue = edit?.isNew && f && f.key ? keyProblem(f.key, taken) : null

  const setEnum = (next: EnumValue[]) => patchField({ enumValues: next })
  const rule: ExtractRule = f?.rule ?? { kind: 'label', section: '', contains: '' }

  const basicTab: ReactNode = f && (
    <Flex vertical gap={16}>
      {isSystem && <Alert type="info" showIcon title={readOnlyHint} />}
      <div>
        <label htmlFor="rf-label"><Typography.Text strong>{t('reportFields.label')}</Typography.Text></label>
        <Input id="rf-label" value={f.label} placeholder={isSystem ? t(`reportFields.system.${f.key}`) : undefined} onChange={(e) => patchField({ label: e.target.value })} />
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.labelHint')}</Typography.Text>
      </div>
      <div>
        <label htmlFor="rf-key"><Typography.Text strong>{t('reportFields.key')}</Typography.Text></label>
        <Input
          id="rf-key"
          value={f.key}
          disabled={!edit?.isNew}
          status={keyIssue ? 'error' : undefined}
          style={{ fontFamily: 'var(--ant-font-family-code, monospace)' }}
          placeholder="target_price"
          onChange={(e) => patchField({ key: e.target.value })}
        />
        <Typography.Text type={keyIssue ? 'danger' : 'secondary'} style={{ fontSize: 12 }} role={keyIssue ? 'alert' : undefined}>
          {keyIssue ? t(`reportFields.keyError.${keyIssue}`) : t('reportFields.keyHint')}
        </Typography.Text>
      </div>
      <div>
        <label htmlFor="rf-type"><Typography.Text strong>{t('reportFields.type')}</Typography.Text></label>
        <Select
          id="rf-type"
          style={{ width: '100%' }}
          value={f.type}
          disabled={isSystem}
          options={FIELD_TYPES.map((x) => ({ value: x, label: t(`reportFields.type.${x}`) }))}
          onChange={(v: FieldType) => patchField({ type: v, enumValues: v === 'enum' ? f.enumValues ?? [] : undefined })}
        />
      </div>
      <div>
        <label htmlFor="rf-rtypes"><Typography.Text strong>{t('reportFields.rtypes')}</Typography.Text></label>
        <Select
          id="rf-rtypes"
          mode="multiple"
          style={{ width: '100%' }}
          value={f.rtypes}
          disabled={isSystem}
          options={(meta?.rtypes ?? []).map((r) => ({ value: r, label: r }))}
          onChange={(v: string[]) => patchField({ rtypes: v })}
        />
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.rtypesHint')}</Typography.Text>
      </div>
      {f.type === 'enum' && !isSystem && (
        <div>
          <Typography.Text strong>{t('reportFields.enum')}</Typography.Text>
          <Flex vertical gap={8} style={{ marginTop: 4 }}>
            {(f.enumValues ?? []).map((e, i) => (
              <Flex key={i} gap={8}>
                <Input
                  aria-label={t('reportFields.enumValue', { n: i + 1 })}
                  value={e.v}
                  onChange={(ev) => setEnum((f.enumValues ?? []).map((x, j) => (j === i ? { ...x, v: ev.target.value } : x)))}
                />
                <Select
                  aria-label={t('reportFields.enumTone', { n: i + 1 })}
                  style={{ minWidth: 120 }}
                  value={e.tone}
                  options={TONES.map((x) => ({ value: x, label: t(`reportFields.tone.${x}`) }))}
                  onChange={(v: FieldTone) => setEnum((f.enumValues ?? []).map((x, j) => (j === i ? { ...x, tone: v } : x)))}
                />
                <Button type="text" danger icon={<DeleteOutlined />} aria-label={t('common.delete')} onClick={() => setEnum((f.enumValues ?? []).filter((_, j) => j !== i))} />
              </Flex>
            ))}
            <div>
              <Button size="small" icon={<PlusOutlined />} onClick={() => setEnum([...(f.enumValues ?? []), { v: '', tone: 'neutral' }])}>{t('reportFields.enumAdd')}</Button>
            </div>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.enumHint')}</Typography.Text>
          </Flex>
        </div>
      )}
      <div>
        <Checkbox checked={f.internalOnly} onChange={(e) => patchField({ internalOnly: e.target.checked })}>{t('reportFields.internalOnlyLabel')}</Checkbox>
        <div><Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.internalOnlyHint')}</Typography.Text></div>
      </div>
      <div>
        <label htmlFor="rf-desc"><Typography.Text strong>{t('reportFields.desc')}</Typography.Text></label>
        <Input.TextArea id="rf-desc" autoSize={{ minRows: 2, maxRows: 5 }} value={f.desc ?? ''} onChange={(e) => patchField({ desc: e.target.value })} />
      </div>
    </Flex>
  )

  const sourceTab: ReactNode = f && (
    <Flex vertical gap={16}>
      {isSystem ? (
        <Alert type="info" showIcon title={t('reportFields.sourceSystem')} />
      ) : (
        <Segmented
          block
          value={f.source}
          options={[
            { value: 'ingest', label: sourceLabel('ingest') },
            { value: 'extract', label: sourceLabel('extract') },
          ]}
          onChange={(v) => patchField({ source: v as FieldSource, rule: v === 'extract' ? f.rule ?? { kind: 'label', section: '', contains: '' } : undefined })}
        />
      )}
      {f.source === 'ingest' && (
        <>
          <Alert type="info" showIcon title={t('reportFields.sourceIngest')} />
          <pre className="rp-code" data-testid="ingest-snippet">{`"fields": { "${f.key || 'target_price'}": "43.58" }`}</pre>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.ingestWins')}</Typography.Text>
        </>
      )}
      {f.source === 'extract' && (
        <>
          <Alert type="warning" showIcon title={t('reportFields.sourceExtract')} />
          <Segmented
            block
            value={rule.kind}
            options={[
              { value: 'label', label: t('reportFields.rule.label') },
              { value: 'regex', label: t('reportFields.rule.regex') },
            ]}
            onChange={(v) => patchField({ rule: { ...rule, kind: v as ExtractRule['kind'] } })}
          />
          {rule.kind === 'label' ? (
            <>
              <div>
                <label htmlFor="rf-section"><Typography.Text strong>{t('reportFields.rule.section')}</Typography.Text></label>
                <Input id="rf-section" value={rule.section ?? ''} onChange={(e) => patchField({ rule: { ...rule, section: e.target.value } })} />
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.rule.sectionHint')}</Typography.Text>
              </div>
              <div>
                <label htmlFor="rf-contains"><Typography.Text strong>{t('reportFields.rule.contains')}</Typography.Text></label>
                <Input id="rf-contains" value={rule.contains ?? ''} onChange={(e) => patchField({ rule: { ...rule, contains: e.target.value } })} />
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t(`reportFields.rule.take.${f.type}`)}</Typography.Text>
              </div>
            </>
          ) : (
            <div>
              <label htmlFor="rf-pattern"><Typography.Text strong>{t('reportFields.rule.pattern')}</Typography.Text></label>
              <Input id="rf-pattern" style={{ fontFamily: 'var(--ant-font-family-code, monospace)' }} value={rule.pattern ?? ''} onChange={(e) => patchField({ rule: { ...rule, pattern: e.target.value } })} />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>{t('reportFields.rule.patternHint')}</Typography.Text>
            </div>
          )}
        </>
      )}
    </Flex>
  )

  const dryTab: ReactNode = (
    <Flex vertical gap={12}>
      <Typography.Text type="secondary">{t('reportFields.dry.hint')}</Typography.Text>
      <div>
        <Button icon={<PlayCircleOutlined />} loading={dry.running} disabled={!!issue} onClick={() => void runDry()}>{t('reportFields.dry.run')}</Button>
      </div>
      {dry.resp && (
        <>
          <Typography.Text strong data-testid="dry-summary">{t('reportFields.dry.summary', { hits: dry.resp.hits, total: dry.resp.total })}</Typography.Text>
          <CardTable<DryRunRow> size="small" rowKey="id" pagination={false} columns={dryColumns} dataSource={dry.resp.rows} />
        </>
      )}
    </Flex>
  )

  const tabItems = [
    { key: 'basic', label: t('reportFields.tab.basic'), children: basicTab },
    { key: 'source', label: t('reportFields.tab.source'), children: sourceTab },
    ...(f?.source === 'extract' ? [{ key: 'dry', label: t('reportFields.tab.dry'), children: dryTab }] : []),
  ]

  return (
    <LoadGate loading={loading} error={error} onRetry={load}>
      <Card
        size="small"
        title={t('reportFields.listTitle', { count: fields.length })}
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => openEdit(null)}>{t('reportFields.add')}</Button>}
      >
        <Typography.Paragraph type="secondary">{t('reportFields.intro')}</Typography.Paragraph>
        {offers.length > 0 && (
          <Alert
            type="info"
            showIcon
            closable={{ onClose: () => setOffers([]) }}
            title={t('reportFields.reextract.offer')}
            description={
              <Space wrap>
                {offers.map((k) => {
                  const fld = fields.find((x) => x.key === k)
                  return (
                    <Button key={k} size="small" loading={meta?.reextract[k]?.running} onClick={() => void reextract(k)}>
                      {t('reportFields.reextract.button', { name: fld ? fieldName(fld, t) : k })}
                    </Button>
                  )
                })}
              </Space>
            }
          />
        )}
        <CardTable<ReportField>
          rowKey="key"
          size="small"
          pagination={false}
          columns={view.columns}
          components={view.components}
          className={view.className}
          tableLayout="fixed"
          scroll={{ x: view.scroll.x }}
          dataSource={fields}
          onRow={(rec) => ({ onClick: () => openEdit(rec), style: { cursor: 'pointer' } })}
        />
      </Card>

      <Drawer
        open={edit !== null}
        title={edit?.isNew ? t('reportFields.addTitle') : t('reportFields.editTitle', { name: f ? fieldName(f, t) : '' })}
        size={narrow ? '100%' : 720}
        className="rp-admin-editor-drawer"
        destroyOnHidden
        onClose={closeEdit}
        footer={
          <Flex justify="space-between" align="center" gap={8} wrap>
            <Typography.Text type="danger" style={{ fontSize: 12 }} role={issue ? 'status' : undefined}>{issue ? t(issue) : ''}</Typography.Text>
            <Space>
              <Button onClick={closeEdit}>{t('common.cancel')}</Button>
              <Button type="primary" disabled={!!issue} onClick={apply}>{t('reportFields.apply')}</Button>
            </Space>
          </Flex>
        }
      >
        {edit && <Tabs activeKey={tabItems.some((i) => i.key === tab) ? tab : 'basic'} onChange={setTab} items={tabItems} />}
      </Drawer>

      <SettingsSaveBar dirty={draft.dirty} saving={saving} onSave={save} onDiscard={draft.discard} />
    </LoadGate>
  )
}
