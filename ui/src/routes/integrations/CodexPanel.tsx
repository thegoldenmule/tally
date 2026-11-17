// The Codex integration (docs/CODEX-PLAN.md §3.6, §3.7): the session-file reader's switch (the
// codex.enabled setting) and status, and tally's MCP server registration in Codex. Presentational:
// IntegrationsView reads GET /api/integrations/codex and the settings, and runs the actions.
import { useEffect, useState } from 'react'
import type { components } from '@/api/schema'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { formatDateTime } from '@/lib/time'

/** The Codex integration status as the API serves it. */
export type CodexIntegration = components['schemas']['CodexIntegration']

/** The MCP actions (POST /api/integrations/codex/mcp). */
export type CodexMcpAction = 'register' | 'unregister'

/** What a failed MCP action reports. */
export interface CodexFailure {
  message: string
  /** The problem's code (codex_cli_missing, codex_mcp_foreign, codex_action_failed). */
  code?: string
}

/** Props of {@link CodexPanel}. */
export interface CodexPanelProps {
  /** The status; undefined while it loads. */
  status: CodexIntegration | undefined
  /** The status could not be read. */
  loadError?: boolean
  /** codex.enabled; undefined while the settings load. */
  readerEnabled: boolean | undefined
  /** A reader switch change is being saved. */
  readerBusy?: boolean
  onReader: (on: boolean) => void
  /** mcp.enabled (shared with Claude); false says the server refuses every tool but status. */
  mcpEnabled?: boolean
  /** The MCP action in flight, if any. */
  busy?: CodexMcpAction
  failure?: CodexFailure
  onMcp: (action: CodexMcpAction, replace: boolean) => void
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

const MCP_TEXT: Record<string, string> = {
  registered: 'Registered',
  not_registered: 'Not registered',
  codex_not_found: 'Codex CLI not found',
  unknown: 'Unknown',
}

/** The Codex card: reader switch and status, then MCP registration. */
export function CodexPanel(p: CodexPanelProps) {
  const { status: s, busy } = p
  const tz = p.tz ?? Intl.DateTimeFormat().resolvedOptions().timeZone
  const [confirm, setConfirm] = useState<CodexMcpAction | undefined>()
  // The trigger that opened the last confirm, focused again when the confirm is cancelled.
  const [returnTo, setReturnTo] = useState<CodexMcpAction | undefined>()
  const r = s?.reader
  const m = s?.mcp
  const foreign = m?.state === 'other' && !m.ours
  // A confirm describes a foreign entry; close it if a refetch shows the entry is gone or ours.
  useEffect(() => {
    if (!foreign) {
      setConfirm(undefined)
      setReturnTo(undefined)
    }
  }, [foreign])
  const ask = (a: CodexMcpAction) => {
    setReturnTo(undefined)
    setConfirm(a)
  }
  const cancel = () => {
    setReturnTo(confirm)
    setConfirm(undefined)
  }
  const noCli = m?.state === 'codex_not_found'
  // Register fixes an older tally command too; a foreign entry needs a confirmed replace.
  const canRegister = !!m && (m.state === 'not_registered' || (m.state === 'other' && m.ours))
  const canUnregister = !!m && (m.state === 'registered' || (m.state === 'other' && m.ours))

  return (
    <section aria-labelledby="codex-title" className="rounded-xl border p-4" data-testid="codex-panel">
      <div className="flex flex-wrap items-center gap-3">
        <h2 id="codex-title" className="font-heading text-base font-semibold">
          Codex
        </h2>
        {p.readerEnabled !== undefined && (
          <Badge variant={p.readerEnabled ? 'secondary' : 'outline'}>{p.readerEnabled ? 'Reading sessions' : 'Off'}</Badge>
        )}
        {r?.version_untested && (
          <Badge variant="destructive" data-testid="codex-untested">
            Untested Codex version
          </Badge>
        )}
      </div>
      <p className="mt-1 text-sm text-muted-foreground">
        tally reads Codex activity from Codex&apos;s session files, with no hooks and nothing to install in Codex. New activity shows up within seconds.
      </p>

      {/* As in McpAccess: the text is the switch's label, beside the 32px track. */}
      <div className="mt-3 min-h-10 sm:min-h-5">
        <Switch
          isSelected={p.readerEnabled ?? false}
          isDisabled={p.readerEnabled === undefined || p.readerBusy}
          onChange={p.onReader}
          aria-describedby="codex-reader-privacy"
        >
          <span className="absolute top-0 left-full ml-3 w-[calc(100vw-9rem)] max-w-md text-sm leading-[18px]">Read Codex sessions as activity</span>
        </Switch>
      </div>
      <p id="codex-reader-privacy" className="mt-2 text-sm text-muted-foreground" data-testid="codex-reader-privacy">
        tally reads the times, folders and git details of each turn. Prompt, command and reply text is stored only as long as &ldquo;Keep prompts and
        commands&rdquo; allows, and stays on this machine.
      </p>

      {p.loadError && (
        <p role="alert" className="mt-3 text-sm text-destructive">
          Could not load the Codex status.
        </p>
      )}
      {!s && !p.loadError && (
        <p role="status" className="mt-3 text-sm">
          Loading Codex status…
        </p>
      )}
      {r && (
        <dl className="mt-3 divide-y" aria-label="Codex reader status">
          <Row label="Codex home">
            <code className="text-xs">{r.home}</code>{' '}
            {r.home_found ? <span className="text-muted-foreground">(found)</span> : <span className="text-muted-foreground">(no sessions here yet)</span>}
          </Row>
          <Row label="Sessions read">
            {r.threads} {r.threads === 1 ? 'thread' : 'threads'}
            {r.running && r.passes > 0 && <span className="text-muted-foreground"> in {r.files} session files</span>}
            {!r.running && <span className="text-muted-foreground"> (the reader is not running in this daemon)</span>}
          </Row>
          <Row label="Last Codex activity">{r.last_activity ? formatDateTime(r.last_activity, tz) : 'None seen yet'}</Row>
          <Row label="Newest Codex version">
            {r.newest_cli_version ?? 'None seen yet'}
            {r.version_untested && (
              <p className="mt-1 text-destructive" data-testid="codex-version-warning">
                Newer than {r.tested_cli_version}, the newest version tally was tested with. Its session files are read best-effort: if Codex time looks wrong or
                missing, update tally.
              </p>
            )}
          </Row>
          {r.errors > 0 && (
            <Row label="Read errors">
              <span className="text-destructive">
                {r.errors} {r.errors === 1 ? 'file' : 'files'} could not be read{r.last_error ? `; last: ${r.last_error}` : ''}
              </span>
            </Row>
          )}
        </dl>
      )}

      <h3 className="mt-4 text-sm font-semibold">MCP access</h3>
      <p className="mt-1 text-sm text-muted-foreground" data-testid="codex-mcp-privacy">
        Registering adds tally&apos;s MCP server to Codex&apos;s config (codex mcp add), so Codex can read and edit your timesheet. What you ask Codex about it is
        sent to your Codex model provider.
      </p>
      {m && (
        <dl className="mt-2 divide-y">
          <Row label="tally in Codex">
            <span data-testid="codex-mcp-state">{m.state === 'other' ? (m.ours ? 'Registered with an older tally command' : 'Another server named tally') : MCP_TEXT[m.state]}</span>
            {m.state === 'registered' && !m.server_enabled && <span className="text-muted-foreground"> (disabled in Codex&apos;s config)</span>}
            {m.current && m.state !== 'registered' && (
              <div className="text-muted-foreground">
                Runs <code className="text-xs break-all">{m.current}</code>
              </div>
            )}
            {m.error && <div className="text-destructive">{m.error}</div>}
            {m.state === 'registered' && p.mcpEnabled === false && (
              <div className="text-muted-foreground">Claude MCP access above is off, so the server refuses every tool but status.</div>
            )}
          </Row>
        </dl>
      )}
      {noCli && (
        <p className="mt-2 text-sm">
          The codex CLI was not found on PATH. Install Codex, then register here or run <code className="text-xs">tally codex mcp on</code>.
        </p>
      )}

      {m && !noCli && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {confirm ? (
            <div role="group" aria-label="Confirm replacing Codex's server" className="flex w-full flex-col gap-2 rounded-lg border p-3">
              <p className="text-sm">
                Codex already has an MCP server named tally that is not this install&apos;s
                {m.current ? (
                  <>
                    {' '}
                    (<code className="text-xs break-all">{m.current}</code>)
                  </>
                ) : (
                  ''
                )}
                . {confirm === 'register' ? 'Replace it with tally’s?' : 'Remove it from Codex?'}
              </p>
              <div className="flex gap-2">
                <Button
                  variant="destructive"
                  isDisabled={busy !== undefined}
                  onPress={() => {
                    const a = confirm
                    setConfirm(undefined)
                    p.onMcp(a, true)
                  }}
                >
                  {confirm === 'register' ? 'Replace it' : 'Remove it'}
                </Button>
                <Button variant="ghost" autoFocus onPress={cancel}>
                  Cancel
                </Button>
              </div>
            </div>
          ) : foreign ? (
            <>
              <Button autoFocus={returnTo === 'register'} isDisabled={busy !== undefined} onPress={() => ask('register')}>
                Replace with tally&apos;s
              </Button>
              <Button variant="outline" autoFocus={returnTo === 'unregister'} isDisabled={busy !== undefined} onPress={() => ask('unregister')}>
                Remove it
              </Button>
            </>
          ) : (
            <>
              <Button isDisabled={busy !== undefined || !canRegister} onPress={() => p.onMcp('register', false)}>
                {busy === 'register' ? 'Registering…' : 'Register'}
              </Button>
              <Button variant="outline" isDisabled={busy !== undefined || !canUnregister} onPress={() => p.onMcp('unregister', false)}>
                {busy === 'unregister' ? 'Unregistering…' : 'Unregister'}
              </Button>
            </>
          )}
        </div>
      )}
      {p.failure && (
        <div role="alert" className="mt-3 rounded-lg border border-destructive/40 p-3 text-sm">
          <p className="font-medium text-destructive">{p.failure.message}</p>
        </div>
      )}
    </section>
  )
}
