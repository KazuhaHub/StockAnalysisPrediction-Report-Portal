import type { DashboardBlock, DashboardLayout } from './dashboardLayout'

// The admin overview paints its loading cards in the shape of the layout this browser saw last, so a
// customised page does not flash the default shape and then jump. The cache is only a placeholder:
// the server's answer always replaces it, and nothing outside the loading state may treat it as live.
export const DASHBOARD_LAYOUT_CACHE_KEY = 'rp.dashboard.layout.v1'

const WIDTHS = [1, 2, 3, 6]
const DISPLAYS = ['numbers', 'bar', 'column']

const isBlock = (value: unknown): value is DashboardBlock => {
  if (typeof value !== 'object' || value === null) return false
  const block = value as Record<string, unknown>
  return typeof block.id === 'string' && block.id !== '' && typeof block.visible === 'boolean' &&
    typeof block.width === 'number' && WIDTHS.includes(block.width) &&
    (block.display === undefined || (typeof block.display === 'string' && DISPLAYS.includes(block.display))) &&
    (block.metrics === undefined || (Array.isArray(block.metrics) && block.metrics.every((key) => typeof key === 'string'))) &&
    (block.chart === undefined || (typeof block.chart === 'object' && block.chart !== null && !Array.isArray(block.chart)))
}

/** The cached block list, or null when nothing usable is stored (absent, unreadable or malformed). */
export function readCachedDashboardBlocks(): DashboardBlock[] | null {
  try {
    const raw = localStorage.getItem(DASHBOARD_LAYOUT_CACHE_KEY)
    if (!raw) return null
    const parsed: unknown = JSON.parse(raw)
    const blocks = typeof parsed === 'object' && parsed !== null ? (parsed as { blocks?: unknown }).blocks : undefined
    return Array.isArray(blocks) && blocks.length > 0 && blocks.every(isBlock) ? blocks : null
  } catch {
    return null
  }
}

/** Remember the layout the server last answered or accepted. Storage may be blocked or full. */
export function writeCachedDashboardLayout(layout: DashboardLayout): void {
  try {
    localStorage.setItem(DASHBOARD_LAYOUT_CACHE_KEY, JSON.stringify({ blocks: layout.blocks }))
  } catch {
    // Without storage the next visit shows the neutral placeholder; nothing else depends on it.
  }
}
