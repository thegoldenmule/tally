// Small form building blocks shared by the catalog screens: a labelled row and a native select
// styled like <Input>. Native selects keep these long forms keyboard- and screen-reader-friendly
// without a listbox per field.
import { useEffect, useState, type ComponentProps, type ReactNode } from 'react'
import { api } from '@/api/client'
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

/** What a conditional edit protects. */
export type VersionedKind = 'client' | 'project' | 'task' | 'rule'

/** Reads an item's current version (the ETag of its GET), or undefined when it cannot. */
export async function fetchVersion(kind: VersionedKind, id: string): Promise<number | undefined> {
  const params = { params: { path: { id } } }
  try {
    const { response } =
      kind === 'client'
        ? await api.GET('/api/clients/{id}', params)
        : kind === 'project'
          ? await api.GET('/api/projects/{id}', params)
          : kind === 'task'
            ? await api.GET('/api/tasks/{id}', params)
            : await api.GET('/api/rules/{id}', params)
    const n = Number(response.headers.get('ETag')?.replaceAll('"', ''))
    return response.ok && Number.isInteger(n) ? n : undefined
  } catch {
    return undefined // offline: the edit simply is not conditional
  }
}

/**
 * The version of the item an edit form was opened on (undefined for a new item or until it
 * loads). Send it as `expected_version`: a 409 then means someone changed the item meanwhile.
 */
export function useItemVersion(kind: VersionedKind, id: string | undefined): number | undefined {
  const [version, setVersion] = useState<number>()
  useEffect(() => {
    if (!id) return
    let live = true
    void fetchVersion(kind, id).then((v) => live && setVersion(v))
    return () => {
      live = false
    }
  }, [kind, id])
  return version
}
