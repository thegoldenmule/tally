// The block popover's shell (PLAN.md redesign §B): a small dialog anchored to the part of a
// timeline block in sight, holding one of BlockDetails' bodies. It owns positioning, focus and
// dismissal; the Timeline owns when it opens and what it shows.
//
// It is a non-modal RAC Popover, unlike the gap popover: a modal one lays an underlay over the
// page and makes the rest of it inert, so a press on the timeline would only close it and could
// not also start a drag there. Instead keyboard focus is held inside it (FocusScope contain, as a
// modal dialog would), Escape and the close button dismiss it, and a pointer press anywhere else
// on the page closes it and goes on to do what it does (the Timeline closes it for presses on its
// tracks itself, so a press on the open block's own block can close it without reopening it).
import { XIcon } from 'lucide-react'
import { useEffect, useRef, type ReactNode, type RefObject } from 'react'
import { FocusScope } from 'react-aria'
import { Dialog as AriaDialog, Popover } from 'react-aria-components'
import { Button } from '@/components/ui/button'

/** A box in client (viewport) coordinates. */
export interface ClientBox {
  left: number
  top: number
  width: number
  height: number
}

/** Props of {@link BlockPopover}. */
export interface BlockPopoverProps {
  /** The part of the block in sight when it opened. */
  at: ClientBox
  /** The id of the body's heading, which names the dialog and takes focus when it opens. */
  headingId: string
  /** The popover asks to close: Escape, the close button, a scroll of the page, or a press elsewhere. */
  onClose: (how: 'dismiss' | 'outside') => void
  /**
   * Whether a pointer press (or focus) on `el`, outside the popover, closes it. Elements of other
   * overlays (the project list, the Remember this dialog) and the Timeline's tracks answer false.
   */
  closesOn: (el: Element) => boolean
  /** Focus the project picker instead of the heading as soon as it is enabled (after a create). */
  focusPicker?: boolean
  pickerRef?: RefObject<HTMLButtonElement | null>
  children: ReactNode
}

/** Whether a control is disabled (a native disabled button, or an ARIA one). */
function isDisabled(el: HTMLElement): boolean {
  return (el as HTMLButtonElement).disabled || el.getAttribute('aria-disabled') === 'true' || el.hasAttribute('data-disabled')
}

/** The block popover. */
export function BlockPopover(p: BlockPopoverProps) {
  const anchorRef = useRef<HTMLDivElement>(null)
  const dialogRef = useRef<HTMLElement>(null)
  const closesOn = useRef(p.closesOn)
  const onClose = useRef(p.onClose)
  useEffect(() => {
    closesOn.current = p.closesOn
    onClose.current = p.onClose
  })

  // A press elsewhere on the page closes it (non-modal popovers do not do this themselves).
  useEffect(() => {
    const onDown = (e: PointerEvent) => {
      const t = e.target
      if (!(t instanceof Element) || dialogRef.current?.contains(t) || !closesOn.current(t)) return
      onClose.current('outside')
    }
    document.addEventListener('pointerdown', onDown, true)
    return () => document.removeEventListener('pointerdown', onDown, true)
  }, [])

  // Focus: the heading when it opens; the project picker once it is enabled, when asked for (a
  // new entry's server id can still be on its way, and the picker waits for it).
  const headingDone = useRef(false)
  const pickerWanted = useRef(!!p.focusPicker)
  useEffect(() => {
    const dlg = dialogRef.current
    if (!dlg) return
    if (!headingDone.current) {
      headingDone.current = true
      dlg.querySelector<HTMLElement>(`[id="${CSS.escape(p.headingId)}"]`)?.focus({ preventScroll: true })
    }
    const picker = p.pickerRef?.current
    if (pickerWanted.current && picker?.isConnected && dlg.contains(picker) && !isDisabled(picker)) {
      pickerWanted.current = false
      picker.focus({ preventScroll: true })
    }
  })

  return (
    <>
      <div
        ref={anchorRef}
        aria-hidden
        data-testid="block-popover-anchor"
        className="pointer-events-none fixed"
        style={{ left: p.at.left, top: p.at.top, width: p.at.width, height: p.at.height }}
      />
      <Popover
        triggerRef={anchorRef}
        isOpen
        isNonModal
        onOpenChange={(open) => !open && p.onClose('dismiss')}
        // Focus moving to another overlay (the project list, the Remember this dialog) keeps it open.
        shouldCloseOnInteractOutside={(el) => p.closesOn(el)}
        placement="bottom"
        className="z-50 w-80 max-w-[calc(100vw-1rem)] overflow-y-auto rounded-lg bg-popover p-3 text-sm text-popover-foreground shadow-md ring-1 ring-foreground/10 outline-none"
        data-block-popover
      >
        <FocusScope contain>
          <AriaDialog ref={dialogRef} aria-labelledby={p.headingId} className="relative pr-6 outline-none" data-testid="block-popover">
            {p.children}
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label="Close"
              className="absolute -top-1 -right-1"
              onPress={() => p.onClose('dismiss')}
              data-testid="block-popover-close"
            >
              <XIcon aria-hidden />
            </Button>
          </AriaDialog>
        </FocusScope>
      </Popover>
    </>
  )
}
