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

/** Shown above the timeline in review mode. */
export function ReviewBar({ day, unresolved, actions, pending, onExit }: ReviewBarProps) {
  const approved = day.status === 'approved'
  const done = unresolved.count === 0
  return (
    <div role="region" aria-label="Review" className="mb-2 flex flex-wrap items-center gap-2 rounded-md border bg-muted/40 px-3 py-2 text-sm" data-testid="review-bar">
      <ClipboardCheckIcon aria-hidden className="size-4 text-muted-foreground" />
      <p className="min-w-0 flex-1" aria-live="polite" data-testid="review-summary">
        {approved
          ? 'Review mode. This day is approved.'
          : done
            ? 'Review mode. Nothing left to resolve: the day is ready to approve.'
            : `Review mode: only unresolved items are shown. ${describeUnresolved(unresolved)} left.`}
      </p>
      {!approved && (
        <Button size="sm" variant={done ? 'default' : 'outline'} isDisabled={actions.busy || pending} onPress={() => void actions.approve()}>
          {done ? 'Approve day' : 'Approve anyway'}
        </Button>
      )}
      <Button size="sm" variant="ghost" onPress={onExit}>
        Exit review
      </Button>
    </div>
  )
}
