import { CheckIcon, ChevronDownIcon, FlagIcon } from 'lucide-react'
import { Button as Trigger, Dialog } from 'react-aria-components'
import type { DayModel } from '@/api/types'
import { NativeSelect, TextInput } from '@/components/form'
import { Button } from '@/components/ui/button'
import { Popover, PopoverTitle, PopoverTrigger } from '@/components/ui/popover'
import { MINUTE } from '@/lib/intervals'
import { formatClockAt, formatDuration, formatInputTime, formatLongDate } from '@/lib/time'
import { cn } from '@/lib/utils'
import type { DayFinish, PlanOptions, Strategy, WeeklyPace } from './pace'

interface GoalBarProps {
  day: DayModel
  today: string
  pace: WeeklyPace
  finish: DayFinish
  options: PlanOptions
  change: (patch: Partial<PlanOptions>) => void
}

function balanceText(balance: number) {
  if (Math.abs(balance) < MINUTE / 2) return 'On pace'
  return `${formatDuration(Math.abs(balance))} ${balance > 0 ? 'ahead' : 'behind'}`
}

function Breakdown({ pace }: { pace: WeeklyPace }) {
  const max = Math.max(1, ...pace.rows.map((r) => Math.max(r.tracked, r.target)))
  return (
    <table className="w-full text-right text-xs tabular-nums">
      <thead className="text-muted-foreground">
        <tr><th className="text-left font-medium" colSpan={2}>Day</th><th className="font-medium">Tracked</th><th className="font-medium">Plan</th></tr>
      </thead>
      <tbody>
        {pace.rows.map((r) => (
          <tr key={r.date} className={cn(r === pace.selected && 'font-semibold text-quit')} aria-current={r === pace.selected || undefined}>
            <th scope="row" className="py-1 text-left font-normal capitalize">{r.name}</th>
            <td className="w-1/3 px-2">
              <div aria-hidden className="relative h-1.5 rounded-full bg-muted">
                <div className="absolute h-full rounded-full bg-quit/25" style={{ width: `${100 * r.target / max}%` }} />
                <div className="absolute h-full rounded-full bg-quit" style={{ width: `${100 * r.tracked / max}%` }} />
              </div>
            </td>
            <td>{formatDuration(r.tracked)}</td>
            <td>{r.scheduled && r.target > 0 ? formatDuration(r.target) : '—'}</td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function finishLabel(day: DayModel, pace: WeeklyPace, finish: DayFinish, past: boolean) {
  if (finish.pastEnd) return 'Goal exceeds this day'
  if (finish.at !== undefined) {
    const time = formatClockAt(finish.at, day.timezone)
    if (finish.reached) return `Goal met at ${time}`
    return finish.overdue ? `Adjusted target was ${time}` : `Adjusted target ${time}`
  }
  if (pace.before >= pace.goal) return 'Week complete'
  if (!pace.selected.scheduled) return 'Day off'
  if (!finish.target) return 'No hours needed'
  return past ? 'Day ended' : 'Set start time'
}

/** One trigger keeps the entire summary accessible at narrow widths and from the keyboard. */
export function GoalBar({ day, today, pace, finish, options, change }: GoalBarProps) {
  const { selected, goal, tracked, balance } = pace
  const { reached, start, target } = finish
  const past = day.date < today
  const left = Math.max(0, target - selected.tracked)
  const headline = finishLabel(day, pace, finish, past)
  const balanceLabel = pace.rows.some((r) => r.scheduled) ? `${balanceText(balance)} at start` : 'No workdays set'
  const first = pace.remaining[0]
  const last = pace.remaining.at(-1)
  const adjust = balance > 0 ? 'Use surplus' : 'Catch up'
  const firstLabel = first?.date === today ? 'today' : first && `on ${formatLongDate(first.date).split(',')[0]}`
  const lastLabel = last && formatLongDate(last.date).split(',')[0]
  const summary = target ? `${formatDuration(target)} goal` : 'No daily goal'
  const progress = `${formatDuration(tracked)} / ${formatDuration(goal)}`
  return (
    <PopoverTrigger>
      <Trigger
        data-testid="goal-bar"
        className="flex w-full flex-wrap items-center gap-x-6 gap-y-1 border-b bg-muted/20 px-4 py-2 text-left text-xs tabular-nums outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <span className="flex items-center gap-2 font-heading text-base font-semibold">
          {reached ? <CheckIcon aria-hidden className="size-4 text-quit" /> : <FlagIcon aria-hidden className="size-4 text-quit" />}
          {headline}
        </span>
        <span>{summary}{left > 0 && <span className="text-muted-foreground"> · {formatDuration(left)} {past ? 'short' : 'left to log'}</span>}</span>
        <span className="ml-auto flex items-center gap-2">
          <span className="hidden h-1.5 w-24 overflow-hidden rounded-full bg-muted lg:block" aria-hidden>
            <span className="block h-full rounded-full bg-quit" style={{ width: `${Math.min(100, 100 * tracked / goal)}%` }} />
          </span>
          <span>Week <strong className="font-medium">{progress}</strong></span>
          <span className={cn('text-muted-foreground', balance > 0 && 'text-quit')}>· {balanceLabel}</span>
          <ChevronDownIcon aria-hidden className="size-4" />
        </span>
      </Trigger>
      <Popover placement="bottom end" className="max-h-[85vh] w-96 max-w-[calc(100vw-2rem)] overflow-y-auto p-4">
        <Dialog className="flex flex-col gap-3 outline-none" aria-label="Weekly pace">
          {({ close }) => (
            <>
              <div className="flex items-center justify-between">
                <PopoverTitle>Weekly pace</PopoverTitle>
                <Button size="xs" variant="outline" onPress={close}>Done</Button>
              </div>
              <div className="flex justify-between gap-2 text-xs tabular-nums">
                <span>{progress} tracked</span>
                <span>{tracked >= goal ? 'Goal met' : `${formatDuration(goal - tracked)} left this week`}</span>
              </div>
              <Breakdown pace={pace} />
              {pace.remaining.length > 1 && pace.before < goal && (Math.abs(balance) >= MINUTE || options.strategy !== 'even') && (
                <label className="flex items-center justify-between gap-3 text-xs">
                  Pacing
                  <NativeSelect className="w-auto" value={options.strategy} onChange={(e) => change({ strategy: e.target.value as Strategy })}>
                    <option value="even">Spread evenly</option>
                    <option value="first">{adjust} {firstLabel}</option>
                    <option value="last">{adjust} on {lastLabel}</option>
                  </NativeSelect>
                </label>
              )}
              {target > 0 && (
                <div className="flex flex-col gap-2 border-t pt-3 text-xs">
                  <strong className="font-medium tabular-nums">{headline} · {summary}</strong>
                  {!past && !reached && (
                    <>
                      <div className="flex flex-wrap items-center gap-2">
                        <label className="flex items-center gap-2">
                          Start
                          <TextInput className="w-auto" type="time" value={options.start || (start === undefined ? '' : formatInputTime(start, day.timezone))}
                            onChange={(e) => change({ start: e.target.value })} />
                        </label>
                        {options.start ? <Button variant="ghost" size="xs" onPress={() => change({ start: '' })}>Reset start</Button>
                          : <span className="text-muted-foreground">{finish.source}</span>}
                      </div>
                      <span>Marked time excluded · {formatDuration(finish.breaks)}</span>
                      <label className="flex items-center gap-2">
                        <input type="checkbox" checked={options.pauseForGaps} onChange={(e) => change({ pauseForGaps: e.target.checked })} />
                        Account for unmarked gaps ({formatDuration(finish.gaps)})
                      </label>
                    </>
                  )}
                </div>
              )}
              <p className="text-xs text-muted-foreground">
                Only entries count toward the weekly goal. Suggestions help estimate your start and gaps. Set your goal in Settings → Preferences → Work week.
              </p>
            </>
          )}
        </Dialog>
      </Popover>
    </PopoverTrigger>
  )
}
