// The keyboard help dialog, opened with `?` (PLAN.md §8.2).
import { Dialog, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Kbd } from '@/components/ui/kbd'

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
const MOD = isMac ? '⌘' : 'Ctrl'

/** Shortcut groups shown in the dialog (exported for tests). */
export const SHORTCUTS: { group: string; items: [string[], string][] }[] = [
  {
    group: 'Navigate',
    items: [
      [['Tab'], 'Next lane (one stop per lane)'],
      [['←', '→'], 'Previous / next block in the lane'],
      [['←'], 'From the first project block, focus its header to open lane details'],
      [['↑', '↓'], 'Lane above / below'],
      [['Home', 'End'], 'First / last block'],
      [['Enter'], "Open the block's details (Space too)"],
      [['Esc'], 'Close the details; again: clear the selection'],
      [['Shift', 'Space'], 'Add to or remove from the selection'],
      [['Enter'], 'With several selected, including an entry or suggestion: show counts and actions'],
    ],
  },
  {
    group: 'Edit an entry',
    items: [
      [['Shift', 'Enter'], 'Grab the entry; Enter saves'],
      [['←', '→'], 'While grabbed: move one grid step'],
      [['Shift', '←/→'], 'While grabbed: resize the end'],
      [['Alt', '←/→'], 'While grabbed: resize the start'],
      [['Esc'], 'While grabbed: cancel'],
      [['S'], 'Split at the midpoint (or the pointer)'],
      [['M'], 'Merge with the next entry'],
      [['D'], 'Duplicate'],
      [['Del'], 'Delete (dismiss a suggestion)'],
      [['G'], 'Snap selected entries to the grid'],
      [['N'], 'New entry (timesheet lane)'],
      [['←', '→'], 'With several selected: shift them all one step'],
    ],
  },
  {
    group: 'Suggestions and evidence',
    items: [
      [['A'], 'Accept the suggestion'],
      [['Enter'], 'Details: accept, dismiss, create an entry, remember'],
      [['Shift', 'F10'], 'Context menu'],
    ],
  },
  {
    group: 'Everywhere',
    items: [
      [[MOD, 'Z'], 'Undo'],
      [[MOD, 'Shift', 'Z'], 'Redo'],
      [['?'], 'This help'],
    ],
  },
  {
    group: 'Pointer',
    items: [
      [['Click'], "Open the block's details"],
      [['Drag'], 'Move; drag an edge to resize'],
      [['Alt', 'Drag'], '1-minute precision'],
      [['Drag'], 'On empty timesheet space: create an entry'],
      [['Drag'], 'A meeting, turn or suggestion onto the timesheet: create an entry'],
      [['Shift', 'Click'], 'Multi-select; Shift-drag on empty space draws a marquee'],
      [['Right-click'], 'Open the block’s actions or the selection’s entry and suggestion actions'],
    ],
  },
]

/** Props of {@link HelpDialog}. */
export interface HelpDialogProps {
  isOpen: boolean
  onOpenChange: (open: boolean) => void
}

/** The shortcuts dialog. */
export function HelpDialog({ isOpen, onOpenChange }: HelpDialogProps) {
  return (
    <Dialog isOpen={isOpen} onOpenChange={onOpenChange} className="sm:max-w-2xl">
      <DialogHeader>
        <DialogTitle>Keyboard shortcuts</DialogTitle>
        <DialogDescription>Every timeline action works from the keyboard. The start and end fields in a time entry's details edit times without dragging.</DialogDescription>
      </DialogHeader>
      <div className="grid max-h-[70vh] gap-4 overflow-y-auto sm:grid-cols-2">
        {SHORTCUTS.map((g) => (
          <section key={g.group} aria-labelledby={`help-${g.group}`}>
            <h3 id={`help-${g.group}`} className="mb-1 text-xs font-semibold text-muted-foreground">
              {g.group}
            </h3>
            <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
              {g.items.map(([keys, what], i) => (
                <div key={i} className="contents">
                  <dt className="flex gap-1">
                    {keys.map((k) => (
                      <Kbd key={k}>{k}</Kbd>
                    ))}
                  </dt>
                  <dd>{what}</dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </div>
    </Dialog>
  )
}
