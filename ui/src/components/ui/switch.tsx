"use client"

import { cn } from "cn"
import {
  composeRenderProps,
  Switch as SwitchPrimitive,
  type SwitchProps as SwitchPrimitiveProps,
} from "react-aria-components"

/**
 * A switch: the root is the label (clicking the text toggles), laid out as a row with the
 * fixed-size track first and the children beside it in normal flow, so a label never
 * overlaps the track or needs positioning.
 */
function Switch({
  className,
  size = "default",
  children,
  ...props
}: SwitchPrimitiveProps & {
  size?: "sm" | "default"
}) {
  return (
    <SwitchPrimitive
      data-slot="switch"
      data-size={size}
      className={composeRenderProps(className, (className) =>
        cn(
          "peer group/switch relative inline-flex w-fit min-w-0 items-center gap-2 outline-none data-disabled:cursor-not-allowed data-disabled:opacity-50",
          className
        )
      )}
      {...props}
    >
      {composeRenderProps(children, (children, { isSelected }) => (
        <>
          <span
            data-slot="switch-track"
            aria-hidden
            className="relative inline-flex shrink-0 items-center rounded-full border border-transparent bg-input transition-all after:absolute after:-inset-x-3 after:-inset-y-2 group-data-[size=default]/switch:h-[18.4px] group-data-[size=default]/switch:w-[32px] group-data-[size=sm]/switch:h-[14px] group-data-[size=sm]/switch:w-[24px] group-data-focus-visible/switch:border-ring group-data-focus-visible/switch:ring-3 group-data-focus-visible/switch:ring-ring/50 group-data-invalid/switch:border-destructive group-data-invalid/switch:ring-3 group-data-invalid/switch:ring-destructive/20 group-data-selected/switch:bg-primary dark:bg-input/80 dark:group-data-invalid/switch:border-destructive/50 dark:group-data-invalid/switch:ring-destructive/40 dark:group-data-selected/switch:bg-primary"
          >
            <span
              data-slot="switch-thumb"
              data-selected={isSelected || undefined}
              className="pointer-events-none block rounded-full bg-background ring-0 transition-transform group-data-[size=default]/switch:size-4 group-data-[size=sm]/switch:size-3 dark:bg-foreground group-data-selected/switch:translate-x-[calc(100%-2px)] dark:group-data-selected/switch:bg-primary-foreground"
            />
          </span>
          {children}
        </>
      ))}
    </SwitchPrimitive>
  )
}

export { Switch }
