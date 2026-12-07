/** The most tiles the header's app launcher puts in one row, as Google's apps launcher does. */
export const LAUNCHER_MAX_COLUMNS = 3

/** Columns for a launcher holding `count` tiles: as many as there are, up to the row limit; extra tiles wrap. */
export const launcherColumns = (count: number): number => Math.max(1, Math.min(LAUNCHER_MAX_COLUMNS, count))
