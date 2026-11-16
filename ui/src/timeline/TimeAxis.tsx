// The hour labels above the lanes, thinned to the axis width (axisLabels.ts).
import { useLayoutEffect, useRef, useState } from 'react'
import type { Instant, Interval } from '@/lib/intervals'
import { axisLabels } from './axisLabels'
import { pct } from './geometry'

/** The time axis: hour labels across the tracks' width. Decorative (aria-hidden); every time is also in the block labels. */
export function TimeAxis({ hours, view, tz }: { hours: readonly Instant[]; view: Interval; tz: string }) {
  const ref = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  // Measured before the first paint, so the unthinned labels never show; then on every resize.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    setWidth(el.clientWidth)
    const ro = new ResizeObserver(() => setWidth(el.clientWidth))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return (
    <div ref={ref} aria-hidden className="relative h-6 border-b text-[11px] text-muted-foreground tabular-nums" data-testid="time-axis">
      {axisLabels(hours, view, tz, width).map((l) => (
        <span
          key={l.at}
          className="absolute -translate-x-1/2 whitespace-nowrap"
          style={{ left: `${pct(l.at, view)}%` }}
          data-hour={l.hour}
          title={l.title}
        >
          {l.text}
        </span>
      ))}
    </div>
  )
}
