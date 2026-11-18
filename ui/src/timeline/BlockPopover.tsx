// The overlay contains keyboard focus while outside presses can still reach the timeline.
import { XIcon } from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { DismissButton, Overlay, useOverlay, useOverlayPosition } from 'react-aria'
import { Dialog as AriaDialog } from 'react-aria-components'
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
  /** The popover asks to close on Escape, the close button, or a press elsewhere. */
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
  // Position the anchor in the page so it moves with the timeline when the page scrolls.
  const [anchor] = useState(() => ({ ...p.at, left: p.at.left + window.scrollX, top: p.at.top + window.scrollY }))
  const dismiss = () => onClose('dismiss')
  const { overlayProps: dismissalProps } = useOverlay({ isOpen: true, onClose: dismiss }, popoverRef)
  // Only the timeline scroller dismisses on scroll. Page scrolling can happen when the browser
  // reveals a focused control or the nested project list changes the page's scroll lock.
  const { overlayProps: positionProps, placement } = useOverlayPosition({
    targetRef: anchorRef,
    overlayRef: popoverRef,
    isOpen: true,
    placement: 'bottom',
    offset: 8,
    onClose: null,
  })

  // Dismiss on pointerdown so the same press can interact with the underlying page.
  useEffect(() => {
    const onDown = (e: PointerEvent) => {
      const t = e.target
      if (!(t instanceof Element) || popoverRef.current?.contains(t) || !closesOn(t)) return
      onClose('outside')
    }
    document.addEventListener('pointerdown', onDown, true)
    return () => document.removeEventListener('pointerdown', onDown, true)
  }, [closesOn, onClose])

  // Focus the heading before the dialog's fallback autofocus runs. For a new entry, focus
  // its project picker as soon as it is enabled (it can be waiting for the server id).
  const headingDone = useRef(false)
  const pickerWanted = useRef(!!p.focusPicker)
  useLayoutEffect(() => {
    const dlg = dialogRef.current
    if (!dlg) return
    const picker = p.pickerRef?.current
    if (pickerWanted.current && picker?.isConnected && dlg.contains(picker) && !isDisabled(picker)) {
      pickerWanted.current = false
      headingDone.current = true
      picker.focus({ preventScroll: true })
    } else if (!headingDone.current) {
      const heading = dlg.querySelector<HTMLElement>(`[id="${CSS.escape(p.headingId)}"]`)
      if (!heading) return
      headingDone.current = true
      heading.focus({ preventScroll: true })
    }
  })

  return (
    <Overlay>
      <div
        ref={anchorRef}
        aria-hidden
        data-testid="block-popover-anchor"
        className="pointer-events-none absolute"
        style={anchor}
      />
      <div
        {...dismissalProps}
        {...positionProps}
        ref={popoverRef}
        data-placement={placement}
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
            onPress={dismiss}
          >
            <XIcon aria-hidden />
          </Button>
        </AriaDialog>
        <DismissButton onDismiss={dismiss} />
      </div>
    </Overlay>
  )
}
