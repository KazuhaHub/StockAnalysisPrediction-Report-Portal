import { describe, it, expect } from 'vitest'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

// A list table keeps its column widths, offers the column menu and pins its actions right only when
// it is on the shared table view (useTableView). A table that skips it looks fine until the window
// narrows and its action buttons scroll out of sight. So every CardTable takes its columns from a
// table view, or is a small fixed grid named here with the reason it stays plain: one entry per
// plain table in the file, in any order.
const PLAIN: Record<string, string[]> = {
  'components/BatchRowsEditor.tsx': ['an editable input grid with its own kept widths (useColumnWidths; see Editable grids)'],
  'components/ForecastReadingCard.tsx': [
    'checkpoints of one forecast: a fixed set of marks inside the reading card',
    'other editions of the same report: a few rows inside the reading card',
  ],
  'components/forecast/ForecastDrawerMetrics.tsx': [
    'the metrics of one cell: a fixed metric-by-value grid in the drawer',
    'the same cell under each policy version: one row per policy, no actions',
  ],
  'pages/RecurringConsole.tsx': ['the last runs of one recurring task: a two-column log in its drawer'],
  'pages/manage/ApiDocPage.tsx': ['the parameters of one endpoint: reference text', 'the errors of one endpoint: reference text'],
  'pages/manage/CardFieldsPage.tsx': ['the values a formula would read: a check panel beside the editor'],
  'pages/manage/ForecastDiagnostics.tsx': [
    'calls per day and source over the short retained window: a diagnostic readout',
    'shadow comparisons per day over the same window: a diagnostic readout',
    'the bars where one comparison differed: a result in its own panel',
  ],
  'pages/manage/ForecastEvaluatorStatus.tsx': ['a bounded dry-run sample inside the evaluator status card'],
  'pages/manage/NotificationsPage.tsx': ['the attempts of one delivery: a short log in its detail drawer'],
  'pages/manage/OrgUnitDetail.tsx': ['a grant form: one switch per workflow, saved with the unit'],
  'pages/manage/QuoteTrafficPanel.tsx': ['two fixed rows, live and history'],
  'pages/manage/ReportFieldsPage.tsx': ['a dry run preview of one field against sample reports'],
  'pages/manage/SSOPage.tsx': ['the claims of one test sign-in: name and value'],
  'pages/manage/SSOSetupGuide.tsx': ['a setup guide: the field to fill and the value to paste'],
  'pages/manage/StatisticsPage.tsx': ['two fixed columns, value and count: nothing to hide, reorder or pin'],
  'pages/manage/exports/ResultsPanel.tsx': ['its columns come from the export\'s own column picker; a second menu would contradict it'],
}

const root = __dirname
const sources = (dir: string): string[] =>
  readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) return sources(path)
    return /\.tsx$/.test(name) && !/\.test\.tsx$/.test(name) ? [path] : []
  })
const files = sources(root)
  .map((path) => ({ file: relative(root, path).split('\\').join('/'), text: readFileSync(path, 'utf8') }))
  .filter(({ text }) => text.includes('<CardTable'))

describe('CardTable list tables use the shared table view', () => {
  it('takes every CardTable\'s columns from useTableView unless it is a named plain grid', () => {
    const wrong = files.flatMap(({ file, text }) => {
      const tables = text.match(/<CardTable\b/g)?.length ?? 0
      // A table on the view takes its columns from it: columns={view.columns} (or a choice of views).
      const viewed = text.match(/columns=\{[^{}]*\.columns\s*\}/g)?.length ?? 0
      const plain = tables - viewed
      const allowed = PLAIN[file]?.length ?? 0
      return plain === allowed ? [] : [`${file}: ${plain} plain CardTable(s), ${allowed} allowed`]
    })
    expect(wrong).toEqual([])
  })

  it('names only files that exist and still render a plain CardTable', () => {
    const known = new Set(files.map(({ file }) => file))
    expect(Object.keys(PLAIN).filter((file) => !known.has(file))).toEqual([])
    for (const reasons of Object.values(PLAIN)) for (const reason of reasons) expect(reason.trim()).not.toBe('')
  })

  it('pins every actions column on the view to the right', () => {
    const wrong = files.flatMap(({ file, text }) => {
      if (!text.includes('useTableView(')) return []
      const actions = text.match(/key: 'actions'/g)?.length ?? 0
      const pinned = text.match(/fixed: 'right'/g)?.length ?? 0
      return pinned >= actions ? [] : [`${file}: ${actions} actions column(s), ${pinned} pinned right`]
    })
    expect(wrong).toEqual([])
  })
})
