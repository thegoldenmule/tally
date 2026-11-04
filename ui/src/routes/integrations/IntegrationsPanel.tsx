// The Claude integration (PLAN.md §11.4): status, the three version signals, policy blockers,
// transcript retention and the install, repair and uninstall actions. Presentational:
// IntegrationsView feeds it the status and runs the actions.
import { useState } from 'react'
import type { components } from '@/api/schema'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { formatDateTime } from '@/lib/time'

/** The integration status as the API serves it. */
export type ClaudeIntegration = components['schemas']['ClaudeIntegration']

/** The lifecycle actions. */
export type PluginAction = 'install' | 'repair' | 'uninstall'

/** What a failed action reports: the message and the commands to run by hand. */
export interface ActionFailure {
  message: string
  commands: string[]
  /** The problem's code was claude_cli_missing. */
  cliMissing?: boolean
}

/** The retention the one-click change sets (PLAN.md §7.2). */
export const RETENTION_TARGET_DAYS = 365

/** Props of {@link IntegrationsPanel}. */
export interface IntegrationsPanelProps {
  status: ClaudeIntegration
  /** The action in flight, if any. */
  busy?: PluginAction | 'retention'
  failure?: ActionFailure
  onAction: (a: PluginAction) => void
  onRetention: (days: number) => void
  /** The settings zone, for timestamps (default: the browser's). */
  tz?: string
}

const HEALTH_VARIANT = { ok: 'secondary', degraded: 'outline', broken: 'destructive' } as const

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid gap-1 py-2 sm:grid-cols-[13rem_1fr] sm:gap-x-4">
      <dt className="text-sm text-muted-foreground">{label}</dt>
      <dd className="min-w-0 text-sm break-words">{children}</dd>
    </div>
  )
}

function Commands({ commands, intro }: { commands: string[]; intro: string }) {
  return (
    <div className="rounded-lg border bg-muted/40 p-3">
      <p className="text-sm">{intro}</p>
      <pre className="mt-2 overflow-x-auto text-xs" aria-label="Commands to run yourself">
        {commands.join('\n')}
      </pre>
    </div>
  )
}


/** The integrations screen's content. */
export function IntegrationsPanel({ status: s, busy, failure, onAction, onRetention, tz = Intl.DateTimeFormat().resolvedOptions().timeZone }: IntegrationsPanelProps) {
  const formatAt = (iso: string) => formatDateTime(iso, tz)
  const [confirmUninstall, setConfirmUninstall] = useState(false)
  const [retentionOpen, setRetentionOpen] = useState(false)
  const [understood, setUnderstood] = useState(false)
  const cliMissing = !s.claude_cli.found
  const versionsDiffer = s.rendered_version !== s.daemon_version
  const shortRetention = s.transcripts.cleanup_period_days < RETENTION_TARGET_DAYS
  const manual = (a: PluginAction) => s.manual_commands[a]

  return (
    <div className="flex flex-col gap-6">
      <section aria-labelledby="claude-title" className="rounded-xl border p-4">
        <div className="flex flex-wrap items-center gap-3">
          <h2 id="claude-title" className="font-heading text-base font-semibold">
            Claude Code plugin
          </h2>
          <Badge variant={HEALTH_VARIANT[s.health]} aria-label={`Health: ${s.health}`}>
            {s.health}
          </Badge>
        </div>
        {s.advice.length > 0 && (
          <ul className="mt-3 list-disc pl-5 text-sm" aria-label="Advice">
            {s.advice.map((a) => (
              <li key={a}>{a}</li>
            ))}
          </ul>
        )}

        <dl className="mt-3 divide-y">
          <Row label="Claude CLI">
            {s.claude_cli.found ? (
              <>
                {s.claude_cli.version ?? 'unknown version'} <span className="text-muted-foreground">({s.claude_cli.path})</span>
              </>
            ) : (
              <span className="text-destructive">Not found on PATH</span>
            )}
          </Row>
          <Row label="Marketplace">{s.marketplace_registered ? 'tally-local is registered' : 'Not registered'}</Row>
          <Row label="Plugin">
            {s.plugin.installed ? (
              <>
                Installed, {s.plugin.enabled ? 'enabled' : <span className="text-destructive">disabled</span>}
                {s.plugin.scope ? ` (${s.plugin.scope} scope)` : ''}
                <div className="text-muted-foreground">
                  Version {s.plugin.version ?? 'unknown'}; loaded {s.plugin.folder_version ?? 'unknown'}
                </div>
                {s.plugin.read_from_folder && <div className="text-muted-foreground">Loaded from {s.plugin.read_from_folder}</div>}
              </>
            ) : (
              'Not installed'
            )}
            {s.plugin.errors.length > 0 && (
              <ul className="mt-1 list-disc pl-5 text-destructive" aria-label="Plugin errors">
                {s.plugin.errors.map((e) => (
                  <li key={e}>{e}</li>
                ))}
              </ul>
            )}
            {s.plugin.error_details.length > 0 && (
              <ul className="mt-1 list-disc pl-5 text-destructive" aria-label="Plugin error details">
                {s.plugin.error_details.map((d) => (
                  <li key={`${d.type}-${d.marketplace ?? ''}`}>
                    {d.type}
                    {d.marketplace ? ` (${d.marketplace})` : ''}
                  </li>
                ))}
              </ul>
            )}
          </Row>
          <Row label="Rendered vs daemon">
            {s.rendered_version || 'not rendered'} vs {s.daemon_version}
            {versionsDiffer && <span className="ml-2 text-destructive">Out of date: repair re-renders the plugin.</span>}
          </Row>
          <Row label="Last hook event">
            {s.last_event ? (
              <>
                {formatAt(s.last_event.at)} <span className="text-muted-foreground">(plugin {s.last_event.plugin_version})</span>
              </>
            ) : (
              'None recorded yet'
            )}
          </Row>
          <Row label="Sessions on an old plugin">
            {s.stale_sessions.length === 0 ? (
              'None'
            ) : (
              <ul className="list-disc pl-5">
                {s.stale_sessions.map((x) => (
                  <li key={x.session_id}>
                    <code>{x.session_id.slice(0, 8)}</code> runs {x.plugin_version}, last seen {formatAt(x.last_seen)}
                  </li>
                ))}
              </ul>
            )}
          </Row>
          <Row label="Policy blockers">
            {s.policy_blockers.length === 0 ? (
              'None'
            ) : (
              <ul className="list-disc pl-5 text-destructive">
                {s.policy_blockers.map((b) => (
                  <li key={`${b.setting}-${b.file}`}>
                    {b.setting} in <code>{b.file}</code>
                    {b.detail ? `: ${b.detail}` : ''}
                  </li>
                ))}
              </ul>
            )}
          </Row>
        </dl>

        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button isDisabled={busy !== undefined || cliMissing} onPress={() => onAction('install')}>
            {busy === 'install' ? 'Installing…' : 'Install'}
          </Button>
          <Button variant="outline" isDisabled={busy !== undefined || cliMissing} onPress={() => onAction('repair')}>
            {busy === 'repair' ? 'Repairing…' : 'Repair'}
          </Button>
          {confirmUninstall ? (
            <>
              <Button
                variant="destructive"
                isDisabled={busy !== undefined}
                onPress={() => {
                  setConfirmUninstall(false)
                  onAction('uninstall')
                }}
              >
                Confirm uninstall
              </Button>
              <Button variant="ghost" onPress={() => setConfirmUninstall(false)}>
                Cancel
              </Button>
            </>
          ) : (
            <Button variant="outline" isDisabled={busy !== undefined || cliMissing || !s.plugin.installed} onPress={() => setConfirmUninstall(true)}>
              {busy === 'uninstall' ? 'Uninstalling…' : 'Uninstall'}
            </Button>
          )}
        </div>

        {cliMissing && (
          <div className="mt-4 flex flex-col gap-3" data-testid="manual-commands">
            <Commands intro="The claude CLI was not found on PATH, so tally cannot install the plugin for you. To install it, run:" commands={manual('install')} />
            <Commands intro="To repair it:" commands={manual('repair')} />
            <Commands intro="To uninstall it:" commands={manual('uninstall')} />
          </div>
        )}
        {failure && (
          <div role="alert" className="mt-4 flex flex-col gap-2 rounded-lg border border-destructive/40 p-3 text-sm">
            <p className="font-medium text-destructive">{failure.message}</p>
            {failure.commands.length > 0 && <Commands intro="Run these commands yourself:" commands={failure.commands} />}
          </div>
        )}
      </section>

      <section aria-labelledby="retention-title" className="rounded-xl border p-4">
        <h2 id="retention-title" className="font-heading text-base font-semibold">
          Transcript retention
        </h2>
        <dl className="mt-3 divide-y">
          <Row label="Transcripts folder">{s.transcripts.root || 'Not found'}</Row>
          <Row label="Claude deletes transcripts after">
            {s.transcripts.cleanup_period_days} days <span className="text-muted-foreground">(cleanupPeriodDays)</span>
          </Row>
          <Row label="Oldest transcript available">{s.transcripts.oldest_available ?? 'None found'}</Row>
        </dl>
        <p className="mt-2 text-sm text-muted-foreground">
          tally backfills time from transcripts, so a longer retention keeps older days recoverable. Nothing is changed unless you confirm.
        </p>
        {shortRetention && !retentionOpen && (
          <Button className="mt-3" variant="outline" onPress={() => setRetentionOpen(true)}>
            Keep transcripts for {RETENTION_TARGET_DAYS} days
          </Button>
        )}
        {shortRetention && retentionOpen && (
          <div className="mt-3 flex flex-col gap-3 rounded-lg border p-3" role="group" aria-label="Confirm retention change">
            <p className="text-sm">
              This sets <code>cleanupPeriodDays</code> to {RETENTION_TARGET_DAYS} in Claude&apos;s <code>settings.json</code>. tally backs the file up first and changes nothing else in it.
            </p>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" className="size-4" checked={understood} onChange={(e) => setUnderstood(e.target.checked)} />
              I understand and want to change Claude&apos;s settings
            </label>
            <div className="flex gap-2">
              <Button
                isDisabled={!understood || busy !== undefined}
                onPress={() => {
                  onRetention(RETENTION_TARGET_DAYS)
                  setRetentionOpen(false)
                  setUnderstood(false)
                }}
              >
                {busy === 'retention' ? 'Changing…' : `Set to ${RETENTION_TARGET_DAYS} days`}
              </Button>
              <Button
                variant="ghost"
                onPress={() => {
                  setRetentionOpen(false)
                  setUnderstood(false)
                }}
              >
                Cancel
              </Button>
            </div>
          </div>
        )}
      </section>
    </div>
  )
}
