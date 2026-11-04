// `#/system` (PLAN.md §8.1): GET /api/system plus the update, backup, rebuild and purge actions,
// the event log and the doctor.
import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { $api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { ErrorModel } from '@/api/types'
import { toast } from '@/lib/toast'
import { useSettingsZone } from '@/timeline/review'
import { DoctorPanel } from './DoctorPanel'
import { EventLog } from './EventLog'
import { formatBytes } from './format'
import { SystemPanel, type SystemAction } from './SystemPanel'

function problem(err: unknown, fallback: string): string {
  const e = (err ?? {}) as ErrorModel
  return e.detail ?? e.title ?? fallback
}

/** The system screen. */
export function SystemView() {
  const qc = useQueryClient()
  const q = $api.useQuery('get', '/api/system')
  const tz = useSettingsZone()
  const check = $api.useMutation('post', '/api/system/update/check')
  const apply = $api.useMutation('post', '/api/system/update/apply')
  const rollback = $api.useMutation('post', '/api/system/update/rollback')
  const backup = $api.useMutation('post', '/api/system/backup')
  const rebuild = $api.useMutation('post', '/api/system/rebuild')
  const purge = $api.useMutation('post', '/api/system/purge')
  const [busy, setBusy] = useState<SystemAction | undefined>()
  const [notice, setNotice] = useState<string | undefined>()

  const run = async (what: SystemAction, fn: () => Promise<string>) => {
    setBusy(what)
    setNotice(undefined)
    try {
      const msg = await fn()
      setNotice(msg)
      toast(msg, 'success')
    } catch (err) {
      const msg = problem(err, 'The action failed.')
      setNotice(msg)
      toast(msg, 'error')
    } finally {
      setBusy(undefined)
      await qc.invalidateQueries({ predicate: isPathQuery('/api/system') })
      await qc.invalidateQueries({ predicate: isPathQuery('/api/events') })
    }
  }

  const onAction = (a: SystemAction) => {
    switch (a) {
      case 'check':
        return void run(a, async () => {
          const st = await check.mutateAsync({})
          return st.error ? `Update check failed: ${st.error}` : st.state === 'available' ? `Version ${st.latest_version} is available` : 'No update available'
        })
      case 'apply':
        return void run(a, async () => {
          const st = await apply.mutateAsync({})
          return `Updating to ${st.latest_version ?? 'the new version'}; the daemon restarts`
        })
      case 'rollback':
        return void run(a, async () => {
          await rollback.mutateAsync({})
          return 'Rolling back; the daemon restarts'
        })
      case 'backup':
        return void run(a, async () => {
          const b = await backup.mutateAsync({})
          return `Backup written (${formatBytes(b.size_bytes)})`
        })
      case 'rebuild':
        return void run(a, async () => {
          const r = await rebuild.mutateAsync({})
          return `Rebuilt ${r.projections.length} projections from ${r.events.toLocaleString()} events in ${r.duration_ms} ms`
        })
      case 'purge':
        return void run(a, async () => {
          // The purge needs an instant: now minus the retention setting.
          const s = await qc.fetchQuery($api.queryOptions('get', '/api/settings'))
          if (s.prompt_retention_days < 0) return 'Retention is set to keep everything; nothing to purge'
          const before = new Date(Date.now() - s.prompt_retention_days * 86_400_000).toISOString()
          const r = await purge.mutateAsync({ body: { before } })
          return r.deleted === 0 ? 'Nothing to purge' : `Purged ${r.deleted} blobs (${formatBytes(r.bytes)})`
        })
    }
  }

  return (
    <section aria-labelledby="page-title" className="mx-auto w-full max-w-4xl p-6">
      <h1 id="page-title" className="font-heading text-xl font-semibold">
        System
      </h1>
      <p className="mt-1 mb-6 text-sm text-muted-foreground">Version, updates, data, backups, the event log and diagnostics.</p>
      {q.isPending && <p role="status">Loading…</p>}
      {q.isError && <p role="alert">Could not load the system information.</p>}
      {q.data && (
        <div className="flex flex-col gap-6">
          <SystemPanel info={q.data} busy={busy} notice={notice} onAction={onAction} tz={tz} />
          <EventLog eventCount={q.data.event_count} />
          <DoctorPanel />
        </div>
      )}
    </section>
  )
}
