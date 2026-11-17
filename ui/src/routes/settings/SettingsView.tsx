// `#/settings/preferences` (PLAN.md §8.1): GET and PUT /api/settings around the form.
import { useQueryClient } from '@tanstack/react-query'
import { $api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { ErrorModel } from '@/api/types'
import { toast } from '@/lib/toast'
import { SettingsForm, type SaveFailure } from './SettingsForm'
import { keyOfServerError, type SettingsPatch } from './settingsSchema'

/** Turns the server's 422 problem into per-field messages. */
export function failureOf(err: unknown): SaveFailure {
  const e = (err ?? {}) as ErrorModel
  const fields: Record<string, string> = {}
  for (const d of e.errors ?? []) {
    const msg = d.message ?? ''
    const key = keyOfServerError(d.location, msg)
    if (key) fields[key] = msg.replace(/^[a-z_.]+: /, '')
  }
  return { fields, message: Object.keys(fields).length > 0 ? undefined : (e.detail ?? e.title ?? 'The settings could not be saved.') }
}

/** The Preferences section of Settings: the settings form. */
export function SettingsView() {
  const qc = useQueryClient()
  const q = $api.useQuery('get', '/api/settings')
  const put = $api.useMutation('put', '/api/settings')

  const save = async (patch: SettingsPatch): Promise<SaveFailure | undefined> => {
    try {
      await put.mutateAsync({ body: patch })
    } catch (err) {
      return failureOf(err)
    }
    await qc.invalidateQueries({ predicate: isPathQuery('/api/settings') })
    toast('Settings saved', 'success')
    return undefined
  }

  return (
    <section aria-labelledby="page-title" className="mx-auto w-full max-w-3xl p-6">
      <h1 id="page-title" className="font-heading text-xl font-semibold">
        Preferences
      </h1>
      <p className="mt-1 mb-6 text-sm text-muted-foreground">Changes are validated here and by the daemon, and take effect at once (the port, at the next start).</p>
      {q.isPending && <p role="status">Loading settings…</p>}
      {q.isError && <p role="alert">Could not load the settings.</p>}
      {q.data && <SettingsForm settings={q.data} onSave={save} />}
    </section>
  )
}
