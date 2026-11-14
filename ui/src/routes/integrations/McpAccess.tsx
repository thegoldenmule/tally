// The MCP switch (docs/MCP-PLAN.md §3, §7 item 5): the mcp.enabled setting, which decides whether
// the Claude plugin declares the `tally mcp` server. Presentational: IntegrationsView reads the
// setting and saves it through PUT /api/settings.
import { Switch } from '@/components/ui/switch'

/** Props of {@link McpAccess}. */
export interface McpAccessProps {
  /** mcp.enabled; undefined while the settings load. */
  enabled: boolean | undefined
  /** A change is being saved. */
  busy?: boolean
  onChange: (on: boolean) => void
}

/** The "Claude can read and edit your timesheet" switch with its privacy line. */
export function McpAccess({ enabled, busy, onChange }: McpAccessProps) {
  return (
    <section aria-labelledby="mcp-title" className="rounded-xl border p-4">
      <h2 id="mcp-title" className="font-heading text-base font-semibold">
        Claude MCP access
      </h2>
      {/* The text is the switch's label (inside it), so clicking it toggles. The track is 32px wide,
          so the text is positioned beside it, and wraps to two lines on a phone (hence min-h-10). */}
      <div className="mt-3 min-h-10 sm:min-h-5">
        <Switch isSelected={enabled ?? false} isDisabled={enabled === undefined || busy} onChange={onChange} aria-describedby="mcp-privacy">
          <span className="absolute top-0 left-full ml-3 w-[calc(100vw-9rem)] max-w-md text-sm leading-[18px]">Claude can read and edit your timesheet (MCP)</span>
        </Switch>
      </div>
      <p id="mcp-privacy" className="mt-2 text-sm text-muted-foreground" data-testid="mcp-privacy">
        What you ask Claude about your timesheet is sent to your Claude model provider; captured prompts and commands never are (user guide, &ldquo;Claude
        (MCP)&rdquo;).
      </p>
      {enabled !== undefined && (
        <p className="mt-1 text-sm text-muted-foreground" role="status">
          {enabled
            ? 'On: new Claude sessions get the tally server; in a running session, run /reload-plugins.'
            : 'Off: the Claude plugin does not declare the tally server, and a running one refuses every tool but status.'}
        </p>
      )}
    </section>
  )
}
