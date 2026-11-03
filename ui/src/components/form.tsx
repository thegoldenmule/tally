// Small form building blocks shared by the catalog screens: a labelled row and a native select
// styled like <Input>. Native selects keep these long forms keyboard- and screen-reader-friendly
// without a listbox per field.
import type { ComponentProps, ReactNode } from 'react'
import { cn } from '@/lib/utils'

/** The shared control classes of text inputs and native selects. */
export const controlClass =
  'h-8 w-full min-w-0 rounded-lg border border-input bg-transparent px-2.5 py-1 text-base outline-none transition-colors focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive md:text-sm dark:bg-input/30'

/** A label above a control, with optional help text. */
export function FieldRow({ label, htmlFor, help, children }: { label: string; htmlFor: string; help?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={htmlFor} className="text-sm font-medium">
        {label}
      </label>
      {children}
      {help && <p className="text-xs text-muted-foreground">{help}</p>}
    </div>
  )
}

/** A native `<select>` that looks like the other inputs. */
export function NativeSelect({ className, ...props }: ComponentProps<'select'>) {
  return <select className={cn(controlClass, 'pr-6', className)} {...props} />
}

/** A text `<input>` that looks like the other inputs. */
export function TextInput({ className, ...props }: ComponentProps<'input'>) {
  return <input className={cn(controlClass, className)} {...props} />
}

/** The human text of an API problem response, or `fallback`. */
export function problemText(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const e = error as { detail?: unknown; title?: unknown }
    if (typeof e.detail === 'string' && e.detail) return e.detail
    if (typeof e.title === 'string' && e.title) return e.title
  }
  return fallback
}
