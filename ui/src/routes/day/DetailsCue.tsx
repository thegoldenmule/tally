// The "Details below" cue (see panelReveal.ts).
import { ArrowDownIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'

/** Props of {@link DetailsCue}. */
export interface DetailsCueProps {
  /** Something is selected and the panel is out of sight. */
  show: boolean
  /** Scrolls the panel into view and focuses its heading. */
  onPress: () => void
}

/**
 * The "Details below" button, pinned to the bottom left of the window: over the lane headers,
 * not the tracks (so it never takes a drag), and clear of the toast region at the bottom right.
 * In a window under 40rem wide, where toasts span most of the width, it is a round icon button.
 * Not a tab stop: from the keyboard, Tab from the Timesheet lane goes straight into the panel,
 * which then scrolls into view.
 */
export function DetailsCue({ show, onPress }: DetailsCueProps) {
  if (!show) return null
  return (
    <Button
      size="sm"
      variant="secondary"
      excludeFromTabOrder
      aria-label="Details below"
      className="fixed bottom-4 left-4 z-40 size-8 rounded-full border-border px-0 shadow-md sm:h-7 sm:w-auto sm:px-2.5"
      onPress={onPress}
      data-testid="details-cue"
    >
      <ArrowDownIcon aria-hidden />
      <span className="sr-only sm:not-sr-only">Details below</span>
    </Button>
  )
}
