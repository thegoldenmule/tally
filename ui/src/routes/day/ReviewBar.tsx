// Review mode's bar (PLAN.md §8.3): what is still unresolved, and "Approve day".
import { ClipboardCheckIcon } from 'lucide-react'
import type { DayModel } from '@/api/types'
import { Button } from '@/components/ui/button'
import { describeUnresolved, type Unresolved } from '@/timeline/review'
import type { DayActions } from './dayActions'

/** Props of {@link ReviewBar}. */
export interface ReviewBarProps {
  day: DayModel
  unresolved: Unresolved
  actions: DayActions
  pending: boolean
  onExit: () => void
}

/**
 * Review mode's line in the day header. One line of fixed height whatever the summary says (the
 * summary is cut to fit, its full text on hover and announced politely, and both Approve labels
 * share a width), so resolving an item never moves the timeline.
 */
export function ReviewBar({ day, unresolved, actions, pending, onExit }: ReviewBarProps) {
  const approved = day.status === 'approved'
  const done = unresolved.count === 0
  const summary = approved
    ? 'Review mode. This day is approved.'
    : done
      ? 'Review mode. Nothing left to resolve: the day is ready to approve.'
      : `Review mode: only unresolved items are shown. ${describeUnresolved(unresolved)} left.`
  return (
    <div
      role="region"
      aria-label="Review"
      className="flex h-8 min-w-0 flex-1 items-center gap-2 overflow-hidden rounded-md border bg-muted/40 pr-0.5 pl-2 text-sm whitespace-nowrap"
      data-testid="review-bar"
    >
      <ClipboardCheckIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <p className="min-w-10 flex-1 truncate" aria-live="polite" title={summary} data-testid="review-summary">
        {summary}
      </p>
      {!approved && (
        <Button size="xs" variant={done ? 'default' : 'outline'} className="min-w-28 shrink-0" isDisabled={actions.busy || pending} onPress={() => void actions.approve()}>
          {done ? 'Approve day' : 'Approve anyway'}
        </Button>
      )}
      <Button size="xs" variant="ghost" className="shrink-0" onPress={onExit}>
        Exit review
      </Button>
    </div>
  )
}
