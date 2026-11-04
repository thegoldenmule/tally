// Small formatting helpers of the System screen.

/** Bytes as KB, MB or GB with one decimal ("1.5 MB"). */
export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(1)} ${units[i]}`
}

/** The last path segment, for either separator. */
export function baseName(p: string): string {
  return p.split(/[\\/]/).filter(Boolean).pop() ?? p
}

/** The event-log page that ends at the newest event: events with seq above this are shown. */
export function latestPageStart(eventCount: number, limit: number): number {
  return Math.max(0, eventCount - limit)
}

/** The page before the one that starts after `afterSeq`. */
export function previousPageStart(afterSeq: number, limit: number): number {
  return Math.max(0, afterSeq - limit)
}
