// The conflicts drawer (PLAN.md §8.2): every conflict of the day with its resolutions. "Give the
// time to A/B" and "Split evenly" are one server command each (POST
// /api/days/{date}/conflicts/{id}/resolve) and "Ignore" is the existing ignore command, so every
// resolution is one undo step. Conflicts are marked with a red outline, a hatch and an icon plus
// a text label, never colour alone.
import { LoaderCircleIcon, TriangleAlertIcon } from 'lucide-react'
import { useId, useMemo, useRef, useState } from 'react'
import type { Conflict, DayModel, Entry } from '@/api/types'
import { Button } from '@/components/ui/button'
import { parseInstant } from '@/lib/intervals'
import { formatRange } from '@/lib/time'
import { clientColours } from '@/timeline/clientColours'
import type { DayCommands } from '@/timeline/commands'
import type { Catalog } from '@/timeline/model'
import { conflictAgentsText, conflictKindText, conflictParties } from './dayItems'

/** Props of {@link ConflictsDrawer}. */
export interface ConflictsDrawerProps {
  day: DayModel
  /** The optimistic entry list. */
  entries: Entry[]
  catalog: Catalog
  commands: DayCommands
  readOnly: boolean
  /** A day edit is in flight. Shown in the drawer heading. */
  busy?: boolean
  /** The latest background refresh failed and the cached day is still shown. */
  refreshFailed?: boolean
}

/**
 * The drawer in the Day summary. Its cards sit in a
 * grid that fits as many 18rem columns as the panel has room for, so a long list stays short.
 */
export function ConflictsDrawer({ busy = false, refreshFailed = false, ...cardProps }: ConflictsDrawerProps) {
  const { day, readOnly } = cardProps
  const headingId = useId()
  const headingRef = useRef<HTMLHeadingElement>(null)
  const n = day.conflicts.length
  // Keep focus in the drawer when the acted-on card disappears.
  const focusHeading = () => headingRef.current?.focus({ preventScroll: true })

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2" data-testid="conflicts-drawer">
      <div className="flex items-center gap-2">
        <h3 id={headingId} ref={headingRef} tabIndex={-1} className="flex shrink-0 items-center gap-1 text-xs font-semibold outline-none">
          {n > 0 && <TriangleAlertIcon aria-hidden className="size-4 text-conflict" />}
          {n === 0 ? 'No conflicts' : n === 1 ? '1 conflict' : `${n} conflicts`}
        </h3>
        <span className="shrink-0 text-xs text-muted-foreground" aria-hidden>
          <span className={busy && n > 0 ? undefined : 'invisible'}>Updating…</span>
        </span>
        <span role="status" className="min-w-0 truncate text-xs text-muted-foreground">
          {refreshFailed && 'Refresh failed. Showing the last loaded day.'}
        </span>
      </div>
      {readOnly && n > 0 && <p className="text-xs text-muted-foreground">The day is approved: reopen it to give time away. Ignoring still works.</p>}
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,18rem),1fr))] gap-2">
        {day.conflicts.map((conflict) => (
          <ConflictCard key={`${day.date}-${conflict.id}`} conflict={conflict} focusHeading={focusHeading} {...cardProps} />
        ))}
      </ul>
    </section>
  )
}

type ConflictCardProps = Pick<ConflictsDrawerProps, 'day' | 'entries' | 'catalog' | 'commands' | 'readOnly'> & {
  conflict: Conflict
  focusHeading: () => void
}

function ConflictCard({ conflict: c, day, entries, catalog, commands, readOnly, focusHeading }: ConflictCardProps) {
  const titleId = useId()
  const giveId = useId()
  // The same client colours as the timeline, so each button matches its project's blocks.
  const clientFor = useMemo(() => clientColours(catalog.clients ?? [], catalog.projects), [catalog])
  const [status, setStatus] = useState<'idle' | 'writing' | 'failed'>('idle')
  const waiting = status === 'writing'
  const Icon = waiting ? LoaderCircleIcon : TriangleAlertIcon
  const when = formatRange(parseInstant(c.start), parseInstant(c.end), day.timezone)
  const parties = conflictParties(c, entries, catalog, day.timezone)
  const actOnCard = (command: () => Promise<boolean>) => async () => {
    setStatus('writing')
    focusHeading()
    try {
      const saved = await command()
      setStatus(saved ? 'idle' : 'failed')
    } catch {
      setStatus('failed')
    }
  }

  return (
    <li
      aria-labelledby={titleId}
      aria-busy={waiting}
      className="relative overflow-hidden rounded-md border-2 border-conflict p-2"
      data-testid="conflict-item"
      data-conflict-id={c.id}
    >
      <span aria-hidden className="tl-conflict-hatch pointer-events-none absolute inset-y-0 left-0 w-1.5" />
      <div className="flex flex-col gap-1 pl-2">
        <p id={titleId} className="flex items-center gap-1 font-medium">
          <Icon aria-hidden className={`size-4 shrink-0 text-conflict ${waiting ? 'motion-safe:animate-spin' : ''}`} />
          <span>
            Conflict<span className="sr-only">: {conflictKindText(c.kind, conflictAgentsText(c, day))}, {when}</span>
          </span>
        </p>
        {parties.length === 0 && (
          // Nothing to give the time to: say what the conflict is, since no project list does.
          <div className="flex flex-col text-xs text-muted-foreground">
            {/* The title already reads the kind and time to screen readers. */}
            <span aria-hidden>
              {conflictKindText(c.kind, conflictAgentsText(c, day))}, <span className="tabular-nums">{when}</span>
            </span>
            {c.detail && <span>{c.detail}</span>}
          </div>
        )}
        {parties.length === 0 && c.kind === 'needs_project' && (
          <p className="text-xs text-muted-foreground">Open the suggestion and choose a project, or add a rule with “Remember this”.</p>
        )}
        {parties.length > 0 && (
          <div className="flex flex-col gap-1">
            <p id={giveId} className="text-xs text-muted-foreground">
              Give to…
            </p>
            <ul aria-labelledby={giveId} className="flex flex-col gap-1">
              {parties.map((p) => (
                <li key={p.id}>
                  <Button
                    size="sm"
                    variant="outline"
                    className="w-full justify-start border-foreground/20 text-foreground hover:text-foreground hover:brightness-95 dark:border-foreground/20 dark:hover:brightness-110"
                    style={{ backgroundColor: clientFor(p.key).fill }}
                    isDisabled={readOnly || waiting}
                    aria-label={`Give ${when} to ${p.name}`}
                    onPress={actOnCard(() => commands.resolveConflict(c.id, 'give', p.party, `${when} given to ${p.name}.`))}
                  >
                    <span className="truncate" title={p.name}>
                      {p.name}
                    </span>
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        )}
        <div className="flex flex-wrap gap-1">
          {parties.length >= 2 && (
            <Button
              size="sm"
              variant="outline"
              isDisabled={readOnly || waiting}
              aria-label={`Split ${when} evenly`}
              onPress={actOnCard(() =>
                commands.resolveConflict(c.id, 'split_even', { candidate_ids: c.candidates.map((p) => p.candidate_id) }, `${when} split evenly.`)
              )}
            >
              Split evenly
            </Button>
          )}
          <Button size="sm" variant="ghost" isDisabled={waiting} aria-label={`Ignore the conflict at ${when}`} onPress={actOnCard(() => commands.ignoreConflict(c.id))}>
            Ignore
          </Button>
        </div>
        <span role="status" className="h-4 truncate text-xs text-muted-foreground">
          {status === 'failed' && 'Could not confirm the conflict change.'}
        </span>
      </div>
    </li>
  )
}
