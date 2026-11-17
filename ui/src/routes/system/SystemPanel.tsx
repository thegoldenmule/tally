// The System screen's static part (PLAN.md §8.1, §12): version, update, data directory, backups and
// maintenance. Presentational: SystemView feeds it GET /api/system and runs the actions.
import { useState } from 'react'
import type { components } from '@/api/schema'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { formatDateTime } from '@/lib/time'
import { baseName, formatBytes } from './format'

/** GET /api/system. */
export type SystemInfo = components['schemas']['SystemInfo']

/** The actions the panel can ask for. */
export type SystemAction = 'check' | 'apply' | 'rollback' | 'backup' | 'rebuild' | 'purge'

/** Props of {@link SystemPanel}. */
export interface SystemPanelProps {
  info: SystemInfo
  /** The action in flight, if any. */
  busy?: SystemAction
  /** The outcome of the last maintenance action, shown under the buttons. */
  notice?: string
  onAction: (a: SystemAction) => void
  /** The settings zone, for timestamps (default: the browser's). */
  tz?: string
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid gap-1 py-2 sm:grid-cols-[13rem_1fr] sm:gap-x-4">
      <dt className="text-sm text-muted-foreground">{label}</dt>
      <dd className="min-w-0 text-sm break-words">{children}</dd>
    </div>
  )
}

const STATE_TEXT: Record<SystemInfo['update']['state'], string> = {
  idle: 'No check yet',
  checking: 'Checking…',
  available: 'Update available',
  downloading: 'Downloading…',
  applying: 'Applying…',
  restarting: 'Restarting…',
  failed: 'Failed',
  up_to_date: 'Up to date',
  disabled: 'Updates are off',
}


/** A two-step button: the first press asks, the second confirms. */
function Confirmed({ label, confirm, note, busyLabel, busy, disabled, variant = 'outline', onConfirm }: {
  label: string
  confirm: string
  /** Shown next to the confirm button: what else the action removes. */
  note?: string
  busyLabel: string
  busy: boolean
  disabled?: boolean
  variant?: 'outline' | 'destructive' | 'default'
  onConfirm: () => void
}) {
  const [asking, setAsking] = useState(false)
  if (asking) {
    return (
      <span className="flex items-center gap-1">
        {note && <span className="text-xs text-muted-foreground">{note}</span>}
        <Button
          variant="destructive"
          onPress={() => {
            setAsking(false)
            onConfirm()
          }}
        >
          {confirm}
        </Button>
        <Button variant="ghost" onPress={() => setAsking(false)}>
          Cancel
        </Button>
      </span>
    )
  }
  return (
    <Button variant={variant} isDisabled={disabled || busy} onPress={() => setAsking(true)}>
      {busy ? busyLabel : label}
    </Button>
  )
}

/** Version, update, data and backups. */
export function SystemPanel({ info, busy, notice, onAction, tz = Intl.DateTimeFormat().resolvedOptions().timeZone }: SystemPanelProps) {
  const when = (iso: string) => formatDateTime(iso, tz)
  const u = info.update
  const working = busy !== undefined
  const canApply = u.state === 'available'
  return (
    <div className="flex flex-col gap-6">
      <section aria-labelledby="version-title" className="rounded-xl border p-4">
        <h2 id="version-title" className="font-heading text-base font-semibold">
          Version and updates
        </h2>
        <dl className="mt-3 divide-y">
          <Row label="Version">
            {info.version} <span className="text-muted-foreground">(commit {info.commit}, built {info.build_date})</span>
          </Row>
          <Row label="Platform">
            {info.os}/{info.arch}
          </Row>
          <Row label="Daemon started">{when(info.started_at)}</Row>
          <Row label="Update">
            <span className="flex flex-wrap items-center gap-2">
              <Badge variant={u.state === 'failed' ? 'destructive' : u.state === 'available' ? 'default' : 'secondary'}>{STATE_TEXT[u.state]}</Badge>
              {u.latest_version && (
                <span>
                  {u.state === 'available' ? 'Latest' : 'Newest release'} {u.latest_version}
                </span>
              )}
            </span>
            <div className="text-muted-foreground">
              Source {u.source}, channel {u.channel}
              {u.checked_at ? `, checked ${when(u.checked_at)}` : ''}
            </div>
            {u.error && (
              <p role="alert" className="mt-1 text-destructive">
                {u.error}
              </p>
            )}
          </Row>
        </dl>
        {u.release_notes && (
          <details className="mt-2" open={canApply}>
            <summary className="cursor-pointer text-sm font-medium">Release notes for {u.latest_version}</summary>
            <pre className="mt-2 max-h-64 overflow-auto rounded-lg bg-muted/40 p-3 text-xs whitespace-pre-wrap">{u.release_notes}</pre>
          </details>
        )}
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button variant="outline" isDisabled={working || u.state === 'disabled'} onPress={() => onAction('check')}>
            {busy === 'check' ? 'Checking…' : 'Check for updates'}
          </Button>
          <Confirmed
            variant="default"
            label={`Apply ${u.latest_version ?? 'update'}`}
            confirm="Apply and restart the daemon"
            busyLabel="Applying…"
            busy={busy === 'apply'}
            disabled={working || !canApply}
            onConfirm={() => onAction('apply')}
          />
          <Confirmed
            label="Roll back"
            confirm="Roll back and restart the daemon"
            busyLabel="Rolling back…"
            busy={busy === 'rollback'}
            disabled={working || !u.can_rollback}
            onConfirm={() => onAction('rollback')}
          />
        </div>
        {u.state === 'disabled' && <p className="mt-2 text-sm text-muted-foreground">Set an update source in Settings → Preferences to check for releases.</p>}
      </section>

      <section aria-labelledby="data-title" className="rounded-xl border p-4">
        <h2 id="data-title" className="font-heading text-base font-semibold">
          Data
        </h2>
        <dl className="mt-3 divide-y">
          <Row label="Data directory">
            <code>{info.data_dir}</code>
          </Row>
          <Row label="Database">
            {formatBytes(info.db_size_bytes)}, schema {info.schema_version}, {info.event_count.toLocaleString()} events
          </Row>
          <Row label="Spool">
            {info.spool_backlog} waiting, {info.quarantined} quarantined
            {info.quarantined > 0 && <span className="ml-2 text-destructive">Quarantined records could not be read; see doctor.</span>}
          </Row>
        </dl>
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Confirmed
            label="Rebuild projections"
            confirm="Rebuild now"
            busyLabel="Rebuilding…"
            busy={busy === 'rebuild'}
            disabled={working}
            onConfirm={() => onAction('rebuild')}
          />
          <Confirmed
            label="Purge old prompts and commands"
            confirm="Purge per retention"
            note="Also removes rollback recovery copies (failed-*.db, rollback-*.jsonl) from before the cutoff."
            busyLabel="Purging…"
            busy={busy === 'purge'}
            disabled={working}
            onConfirm={() => onAction('purge')}
          />
        </div>
        <p className="mt-2 text-xs text-muted-foreground">
          Rebuild replays the event log into every projection (nothing is lost). Purge deletes prompt, command and other hook text older than the retention set in Preferences, and the rollback recovery copies (failed-*.db) from before then; events stay.
        </p>
        {notice && (
          <p role="status" className="mt-2 text-sm">
            {notice}
          </p>
        )}
      </section>

      <section aria-labelledby="backups-title" className="rounded-xl border p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 id="backups-title" className="font-heading text-base font-semibold">
            Backups
          </h2>
          <Button variant="outline" isDisabled={working} onPress={() => onAction('backup')}>
            {busy === 'backup' ? 'Backing up…' : 'Back up now'}
          </Button>
        </div>
        {info.backups.length === 0 ? (
          <p className="mt-3 text-sm text-muted-foreground">No backups yet. Daily backups are taken automatically.</p>
        ) : (
          <table className="mt-3 w-full text-left text-sm">
            <caption className="sr-only">Backups, newest first</caption>
            <thead className="text-muted-foreground">
              <tr>
                <th scope="col" className="py-1 pr-3 font-medium">
                  File
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  Kind
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  Taken
                </th>
                <th scope="col" className="py-1 text-right font-medium">
                  Size
                </th>
              </tr>
            </thead>
            <tbody>
              {info.backups.map((b) => (
                <tr key={b.path} className="border-t">
                  <td className="py-1 pr-3 break-all" title={b.path}>
                    {baseName(b.path)}
                  </td>
                  <td className="py-1 pr-3">{b.reason}</td>
                  <td className="py-1 pr-3">{when(b.created_at)}</td>
                  <td className="py-1 text-right tabular-nums">{formatBytes(b.size_bytes)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  )
}
