// The "Details below" cue (see panelReveal.ts).
import { ArrowDownIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { revealPanel } from './panelReveal'

/** Props of {@link DetailsCue}. */
export interface DetailsCueProps {
  panel: HTMLElement | null
  /** Something is selected and the panel is out of sight. */
  show: boolean
}

/**
 * The "Details below" button. Not a tab stop: from the keyboard, Tab from the timeline goes
 * straight into the panel, which then scrolls into view.
 */
export function DetailsCue({ panel, show }: DetailsCueProps) {
  if (!show || !panel) return null
  return (
    <Button
      size="sm"
      variant="secondary"
      excludeFromTabOrder
      className="fixed bottom-4 left-1/2 z-40 -translate-x-1/2 rounded-full border-border shadow-md"
      onPress={() => revealPanel(panel, null, true)}
      data-testid="details-cue"
    >
      <ArrowDownIcon aria-hidden />
      Details below
    </Button>
  )
}
