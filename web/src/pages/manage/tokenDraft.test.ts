import { describe, expect, it } from 'vitest'
import type { ScopesInfo } from '../../lib/scopes'
import type { TokenRow } from '../../api/types'
import {
  addRow, blankDraft, createBody, draftFromToken, editBody, grantOf, levelChoices, resourceChoices, setRowResource,
  summaryLines, templateDraft, testRequest, tokenGrid,
} from './tokenDraft'

const res = (name: string, over: Record<string, unknown> = {}) => ({ name, levels: ['read', 'write'], machine: 'write', account: 'write', app: 'write', needs_run: false, needs_recurring: false, ...over })
const INFO = {
  levels: ['read', 'write'],
  resources: [res('reports'), res('tracking'), res('predictions', { levels: ['read'], machine: 'read' }), res('runs', { machine: '' }), res('notifications', { levels: ['write'], machine: '' })],
  machine_presets: [
    { key: 'ingest', scopes: ['reports:write', 'tracking:write'] },
    { key: 'read_only', scopes: ['reports:read', 'tracking:read', 'predictions:read'] },
    { key: 'everything', scopes: ['reports:write', 'tracking:write', 'predictions:read'] },
  ],
  account: { level: 'account', enabled: true, grantable: [] },
} as unknown as ScopesInfo
// A translator that shows its key and values, so a line's words are checked without the locale files.
const t = ((key: string, o?: Record<string, unknown>) => (o ? `${key}:${JSON.stringify(o)}` : key)) as never
const row = (over: Partial<TokenRow> = {}): TokenRow => ({ id: 1, prefix: 'abc', name: 'Warehouse', scope: 'custom', scopes: ['reports:write', 'tracking:write'], created: '', expires: '2099-01-02 23:59:59', lastUsed: '', ...over })

describe('templates', () => {
  it('prefill the rows from the backend preset, in registry order', () => {
    const d = templateDraft(INFO, 'read_only')
    expect(d.kind).toBe('grant')
    expect(d.rows.map((r) => [r.resource, r.level])).toEqual([['reports', 'read'], ['tracking', 'read'], ['predictions', 'read']])
  })
  it('start empty for a custom token and with a notification kind for a publisher', () => {
    expect(blankDraft().rows).toEqual([])
    expect(templateDraft(INFO, 'notify').kind).toBe('notify')
  })
})

describe('permission rows', () => {
  it('lets a resource appear once, and says why a choice is off', () => {
    const d = templateDraft(INFO, 'ingest')
    const choices = resourceChoices(INFO, d.rows, d.rows[0].id)
    const by = (name: string) => choices.find((c) => c.value === name)!
    expect(by('reports').disabled).toBe(false) // the row's own choice stays available
    expect(by('tracking')).toMatchObject({ disabled: true, why: 'tokens.why.used' })
    expect(by('runs')).toMatchObject({ disabled: true, why: 'tokens.why.machine' })
    expect(by('predictions').disabled).toBe(false)
  })
  it('offers the levels the resource and the kind of token allow', () => {
    expect(levelChoices(INFO, 'reports').map((c) => [c.value, c.disabled])).toEqual([['read', false], ['write', false]])
    expect(levelChoices(INFO, 'predictions').find((c) => c.value === 'write')).toMatchObject({ disabled: true, why: 'tokens.why.noWrite' })
    expect(levelChoices(INFO, 'runs').every((c) => c.disabled)).toBe(true)
  })
  it('keeps a level the resource still allows when its resource changes, and lowers one it does not', () => {
    let d = templateDraft(INFO, 'ingest')
    d = addRow(d)
    const blank = d.rows[d.rows.length - 1]
    d = setRowResource(INFO, d, blank.id, 'predictions')
    expect(d.rows[d.rows.length - 1]).toMatchObject({ resource: 'predictions', level: 'read' })
    d = setRowResource(INFO, d, d.rows[0].id, 'predictions')
    expect(d.rows[0].level).toBe('read')
  })
  it('ignores a row that has no resource yet when it builds the grant', () => {
    expect(tokenGrid(addRow(templateDraft(INFO, 'read_only')))).toEqual(['reports:read', 'tracking:read', 'predictions:read'])
  })
})

describe('summary', () => {
  it('names each permission in words and says that write includes read', () => {
    const d = { ...templateDraft(INFO, 'everything'), name: 'etl', expires: '2030-05-06' }
    const s = summaryLines(t, d)
    expect(s.permissions).toEqual([
      'tokens.summary.write:{"resource":"scopes.resource.reports"}',
      'tokens.summary.write:{"resource":"scopes.resource.tracking"}',
      'tokens.summary.read:{"resource":"scopes.resource.predictions"}',
    ])
    expect(s.expires).toBe('2030-05-06')
  })
  it('says Never for no expiry and names the service of a publisher', () => {
    const d = { ...templateDraft(INFO, 'notify'), publisher: 'crm' }
    const s = summaryLines(t, d)
    expect(s.expires).toBe('settings.tokenNeverExpires')
    expect(s.service).toBe('crm')
    expect(s.permissions).toEqual([])
  })
})

describe('payloads', () => {
  it('creates a grant token with the grant and the expiry', () => {
    const d = { ...templateDraft(INFO, 'ingest'), name: 'etl', expires: '2030-01-01' }
    expect(createBody(d)).toEqual({ name: 'etl', scopes: ['reports:write', 'tracking:write'], expires: '2030-01-01' })
  })
  it('creates a publisher by its notify scope', () => {
    expect(createBody({ ...templateDraft(INFO, 'notify'), name: 'n', publisher: 'crm' })).toEqual({ name: 'n', scope: 'notify:crm', expires: '' })
  })
  it('sends only the name for an edit that changed nothing else', () => {
    const r = row()
    expect(editBody(draftFromToken(r), r)).toEqual({ name: 'Warehouse' })
  })
  it('sends the grant when the rows changed and the expiry when it changed', () => {
    const r = row()
    const d = { ...draftFromToken(r), expires: '' }
    d.rows = [...d.rows, { id: 'x', resource: 'predictions', level: 'read' as const }]
    expect(editBody(d, r)).toEqual({ name: 'Warehouse', scopes: ['reports:write', 'tracking:write', 'predictions:read'], expires: '' })
  })
  it('treats a reordered or write-implies-read-equal grant as unchanged', () => {
    const r = row({ scopes: ['reports:read', 'reports:write', 'tracking:write'] })
    expect(editBody(draftFromToken(r), r)).toEqual({ name: 'Warehouse' })
  })
  it('keeps a legacy write-only token legacy unless the grant box is ticked', () => {
    const r = row({ scope: 'ingest', legacy_write_only: true })
    expect(editBody({ ...draftFromToken(r), name: 'Renamed' }, r)).toEqual({ name: 'Renamed' })
    expect(editBody({ ...draftFromToken(r), regrant: true }, r)).toEqual({ name: 'Warehouse', scopes: ['reports:write', 'tracking:write'] })
  })
  it('never sends a grant for a publisher token', () => {
    const r = row({ scope: 'notify:crm', scopes: [] })
    expect(editBody({ ...draftFromToken(r), name: 'P' }, r)).toEqual({ name: 'P' })
  })
  it('reads a legacy token by the scopes its old scope means', () => {
    expect(grantOf(row({ scope: 'query', scopes: null }))).toEqual(['reports:read', 'tracking:read', 'predictions:read'])
  })
})

describe('test request', () => {
  it('picks a route the token can call', () => {
    expect(testRequest(templateDraft(INFO, 'read_only'))).toBe('/api/v1/now')
    const tracking = { ...blankDraft(), rows: [{ id: 'a', resource: 'tracking', level: 'read' as const }] }
    expect(testRequest(tracking)).toBe('/api/v1/tracking')
    expect(testRequest({ ...templateDraft(INFO, 'notify'), publisher: 'crm' })).toBe('/api/v1/notifications/publisher')
  })
})
