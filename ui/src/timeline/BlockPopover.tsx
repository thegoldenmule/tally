// Use RAC's non-modal positioning so an outside press reaches the timeline. The Dialog contains
// keyboard focus, and the timeline owns dismissal for presses on its tracks.
import { XIcon } from 'lucide-react'
import { useEffect, useRef, type ReactNode, type RefObject } from 'react'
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
   * Whether a pointer press on `el`, outside the popover, closes it. Elements of other
   * overlays (the project list, the Remember this dialog) and the Timeline's tracks answer false.
   */
  closesOn: (el: Element) => boolean
  /** Focus the project picker instead of the heading as soon as it is enabled (after a create). */
  focusPicker?: boolean
  pickerRef?: RefObject<HTMLButtonElement | null>
  children: ReactNode
}

/** Whether a control is disabled (a native disabled button, or an ARIA one). */
function isDisabled(el: HTMLButtonElement): boolean {
  return el.disabled || el.getAttribute('aria-disabled') === 'true' || el.hasAttribute('data-disabled')
}

/** The block popover. */
export function BlockPopover(p: BlockPopoverProps) {
  const { closesOn, onClose } = p
  const anchorRef = useRef<HTMLDivElement>(null)
  const popoverRef = useRef<HTMLDivElement>(null)
  const dialogRef = useRef<HTMLElement>(null)

  // A press elsewhere on the page closes it (non-modal popovers do not do this themselves).
  useEffect(() => {
    const onDown = (e: PointerEvent) => {
      const t = e.target
      if (!(t instanceof Element) || popoverRef.current?.contains(t) || !closesOn(t)) return
      onClose('outside')
    }
    document.addEventListener('pointerdown', onDown, true)
    return () => document.removeEventListener('pointerdown', onDown, true)
  }, [closesOn, onClose])

  // Focus: the heading when it opens; the project picker once it is enabled, when asked for (a
  // new entry's server id can still be on its way, and the picker waits for it).
  const headingDone = useRef(false)
  const pickerWanted = useRef(!!p.focusPicker)
  useEffect(() => {
    const dlg = dialogRef.current
    if (!dlg) return
    const picker = p.pickerRef?.current
    if (pickerWanted.current && picker?.isConnected && dlg.contains(picker) && !isDisabled(picker)) {
      pickerWanted.current = false
      headingDone.current = true
      picker.focus({ preventScroll: true })
    } else if (!headingDone.current) {
      headingDone.current = true
      dlg.querySelector<HTMLElement>(`[id="${CSS.escape(p.headingId)}"]`)?.focus({ preventScroll: true })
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
        ref={popoverRef}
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
        <AriaDialog ref={dialogRef} aria-labelledby={p.headingId} className="relative pr-6 outline-none" data-testid="block-popover">
          {p.children}
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="Close"
            className="absolute -top-1 -right-1"
            onPress={() => p.onClose('dismiss')}
          >
            <XIcon aria-hidden />
          </Button>
        </AriaDialog>
      </Popover>
    </>
  )
}
