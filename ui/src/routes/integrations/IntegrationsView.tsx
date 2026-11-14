// `#/integrations` (PLAN.md §8.1, §11.4): GET /api/integrations/claude and its actions.
import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import type { ErrorModel } from '@/api/types'
import { toast } from '@/lib/toast'
import { useSettingsZone } from '@/timeline/review'
import { IntegrationsPanel, type ActionFailure, type PluginAction } from './IntegrationsPanel'
import { McpAccess } from './McpAccess'

/** What an action's error body says, with the manual commands the daemon attached to a 424. */
export function actionFailure(err: unknown, fallback: string): ActionFailure {
  const e = (err ?? {}) as ErrorModel & { code?: string }
  return {
    message: e.detail ?? e.title ?? fallback,
    commands: (e.errors ?? []).map((d) => d.message ?? '').filter(Boolean),
    cliMissing: e.code === 'claude_cli_missing',
  }
}

/** The integrations screen. */
export function IntegrationsView() {
  const qc = useQueryClient()
  const q = $api.useQuery('get', '/api/integrations/claude')
  const tz = useSettingsZone()
  const install = $api.useMutation('post', '/api/integrations/claude/install')
  const repair = $api.useMutation('post', '/api/integrations/claude/repair')
  const uninstall = $api.useMutation('post', '/api/integrations/claude/uninstall')
  const retention = $api.useMutation('post', '/api/integrations/claude/retention')
  const [busy, setBusy] = useState<PluginAction | 'retention' | undefined>()
  const [failure, setFailure] = useState<ActionFailure | undefined>()
  const settings = $api.useQuery('get', '/api/settings')
  const [mcpBusy, setMcpBusy] = useState(false)

  // A partial settings document: only mcp.enabled changes. The daemon re-renders the plugin.
  const setMcp = async (on: boolean) => {
    setMcpBusy(true)
    try {
      const { error } = await api.PUT('/api/settings', { body: { mcp: { enabled: on } } })
      if (error) toast(actionFailure(error, 'Could not change Claude MCP access.').message, 'error')
      else toast(on ? 'Claude MCP access is on' : 'Claude MCP access is off', 'success')
    } finally {
      // Busy until the refetch settles, so the switch never shows the old value while enabled.
      await qc.invalidateQueries({ predicate: isPathQuery('/api/settings') })
      setMcpBusy(false)
    }
  }

  const refresh = () => qc.invalidateQueries({ predicate: isPathQuery('/api/integrations/claude') })
  const run = async (what: PluginAction | 'retention', fn: () => Promise<unknown>, done: string) => {
    setBusy(what)
    setFailure(undefined)
    try {
      await fn()
      toast(done, 'success')
    } catch (err) {
      setFailure(actionFailure(err, 'The action failed.'))
    } finally {
      setBusy(undefined)
      await refresh()
    }
  }
  const onAction = (a: PluginAction) => {
    const m = { install, repair, uninstall }[a]
    void run(a, () => m.mutateAsync({}), { install: 'Plugin installed', repair: 'Plugin repaired', uninstall: 'Plugin uninstalled' }[a])
  }

  return (
    <section aria-labelledby="page-title" className="mx-auto w-full max-w-3xl p-6">
      <h1 id="page-title" className="font-heading text-xl font-semibold">
        Integrations
      </h1>
      <p className="mt-1 mb-6 text-sm text-muted-foreground">The Claude Code plugin records activity through hooks. New Claude sessions pick up changes when they start.</p>
      {q.isPending && <p role="status">Loading status…</p>}
      {q.isError && <p role="alert">Could not load the integration status.</p>}
      {q.data && (
        <IntegrationsPanel
          status={q.data}
          busy={busy}
          failure={failure}
          onAction={onAction}
          tz={tz}
          onRetention={(days) =>
            void run('retention', () => retention.mutateAsync({ body: { cleanup_period_days: days, confirm: true } }), `Claude keeps transcripts for ${days} days`)
          }
        />
      )}
      <div className="mt-6">
        <McpAccess enabled={settings.data?.mcp?.enabled} busy={mcpBusy} onChange={(on) => void setMcp(on)} />
      </div>
    </section>
  )
}
