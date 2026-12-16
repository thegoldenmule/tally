// The hour labels above the lanes, thinned to the axis width (axisLabels.ts).
import { CheckIcon, LogOutIcon } from 'lucide-react'
import type { Instant, Interval } from '@/lib/intervals'
import { cn } from '@/lib/utils'
import { axisLabels } from './axisLabels'
import { pct } from './geometry'

/** The quitting-time flag on the axis: where (percent of the track) and its clock text. */
export interface QuitMark {
  goal: string
  pct: number
  text: string
  /** Estimated until confirmed by entries. */
  projected: boolean
}

/**
 * The time axis: hour labels across the tracks' width. Decorative (aria-hidden); every time is
 * also in the block labels. `width` is the whole track's width in px (wider than the visible part
 * when the track scrolls), so labels thin by the scaled hour width; 0 (not measured yet) labels
 * every hour. `quit` flags quitting time above its line (the Timeline says it to screen
 * readers).
 */
export function TimeAxis({ hours, view, tz, width, quit }: { hours: readonly Instant[]; view: Interval; tz: string; width: number; quit?: QuitMark }) {
  return (
    <div aria-hidden className="relative h-6 border-b text-[11px] text-muted-foreground tabular-nums" data-testid="time-axis">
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
      {quit && (
        <span
          data-testid="quitting-flag"
          className={cn(
            'absolute bottom-0.5 z-10 flex items-center gap-0.5 rounded-sm bg-quit px-1 leading-4 font-medium whitespace-nowrap text-background',
            // Centred on its line, but kept inside the axis at the day's ends.
            quit.pct < 3 ? 'translate-x-0' : quit.pct > 97 ? '-translate-x-full' : '-translate-x-1/2',
          )}
          style={{ left: `${quit.pct}%` }}
          title={`${quit.projected ? 'Projected quitting time' : 'Quitting time'}: ${quit.goal} worked at ${quit.text}`}
        >
          {quit.projected ? <LogOutIcon className="size-2.5" /> : <CheckIcon className="size-2.5" />}
          {quit.text}
        </span>
      )}
    </div>
  )
}
