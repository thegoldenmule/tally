// The day's status actions (PLAN.md §8.2 header, §8.3 review): approve with the reviewed
// entries_hash, reopen, and export the day (WP I's endpoints).
import { useQueryClient } from '@tanstack/react-query'
import { announce } from '@react-aria/live-announcer'
import { useState } from 'react'
import { api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import { problemText } from '@/components/form'
import { toast } from '@/lib/toast'
import type { DayCommands } from '@/timeline/commands'

/** The outcome of an export (its path is in the export's toast). */
export interface ExportOutcome {
  artifact: string
  reused: boolean
}

/** How long the export's toast, with the file's path, stays (ms). */
export const EXPORT_TOAST_TIMEOUT = 15_000

/** What {@link useDayActions} offers. */
export interface DayActions {
  approve(): Promise<boolean>
  reopen(): Promise<boolean>
  exportDay(format?: 'csv' | 'json'): Promise<ExportOutcome | undefined>
  busy: boolean
}

/**
 * Approve, reopen and export for `date`. Approve sends `entriesHash`, the DayModel entries_hash
 * the user reviewed: a 409 (the entries changed since) refetches the day and asks again; a 422 (a
 * future date) shows the daemon's message.
 */
export function useDayActions(date: string, entriesHash: string | undefined, commands: Pick<DayCommands, 'reopen'>): DayActions {
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const refresh = () => qc.invalidateQueries({ predicate: isPathQuery('/api/days/{date}', { date }) })
  const weeks = () => qc.invalidateQueries({ predicate: isPathQuery('/api/weeks/{isoWeek}') })

  const approve = async () => {
    setBusy(true)
    try {
      const { response, error } = await api.POST('/api/days/{date}/approve', {
        params: { path: { date } },
        body: { entries_hash: entriesHash ?? '' },
      })
      if (response.ok) {
        toast('Day approved.', 'success')
        announce('Day approved.', 'polite')
      } else if (response.status === 409) {
        toast('The day changed since you reviewed it. The latest version is shown: check it again, then approve.', 'warning')
        announce('Not approved: the day changed. The latest version is shown.', 'polite')
      } else toast(problemText(error, `Could not approve the day (${response.status}).`), 'error')
      await Promise.all([refresh(), weeks()])
      return response.ok
    } catch {
      toast('Could not reach the tally daemon.', 'error')
      return false
    } finally {
      setBusy(false)
    }
  }

  const reopen = async () => {
    setBusy(true)
    try {
      const ok = await commands.reopen()
      if (ok) await weeks()
      return ok
    } finally {
      setBusy(false)
    }
  }

  const exportDay = async (format: 'csv' | 'json' = 'csv') => {
    setBusy(true)
    try {
      const { data, response, error } = await api.POST('/api/export', { body: { from: date, to: date, format } })
      if (!data) {
        toast(problemText(error, `Could not export the day (${response.status}).`), 'error')
        return undefined
      }
      const out = { artifact: data.artifact, reused: data.reused }
      const msg = data.reused ? `Already exported: ${data.artifact}` : `Exported to ${data.artifact}`
      // Long enough to read (or copy) the path, now that the toast is its only place.
      toast(msg, 'success', EXPORT_TOAST_TIMEOUT)
      announce(data.reused ? 'The day was already exported; the same file is shown.' : 'Day exported.', 'polite')
      return out
    } catch {
      toast('Could not reach the tally daemon.', 'error')
      return undefined
    } finally {
      setBusy(false)
    }
  }

  return { approve, reopen, exportDay, busy }
}
