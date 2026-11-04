// The configured calendar sources (PLAN.md §7.3, §8.1): sync status, "Sync now", rename, the approved
// redirect hosts (revocable one by one) and remove.
import { useQueryClient } from '@tanstack/react-query'
import { XIcon } from 'lucide-react'
import { useState } from 'react'
import { $api, api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { toast } from '@/lib/toast'
import { AllowPrivateSwitch, TextInput } from './AddCalendar'
import { KIND_LABELS, problemMessage, syncStatus, toggleHost, type CalendarSource } from './model'

function CalendarRow({ src }: { src: CalendarSource }) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const [renaming, setRenaming] = useState<string | null>(null)
  const refresh = () => qc.invalidateQueries({ predicate: isPathQuery('/api/calendars') })

  const act = async (what: string, fn: () => Promise<{ error?: unknown }>) => {
    setBusy(true)
    try {
      const { error } = await fn()
      if (error) toast(problemMessage(error, `${what} failed.`), 'error')
      await refresh()
    } finally {
      setBusy(false)
    }
  }
  const path = { params: { path: { id: src.id } } }

  return (
    <li className="flex flex-col gap-2 border-b py-3 last:border-b-0" aria-label={src.display_name}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{src.display_name}</span>
        <Badge variant="secondary">{KIND_LABELS[src.kind]}</Badge>
        {src.host && <span className="text-sm text-muted-foreground">{src.host}</span>}
        <span className="ml-auto flex gap-1">
          <Button size="sm" variant="outline" isDisabled={busy} onPress={() => void act('Sync', () => api.POST('/api/calendars/{id}/sync', path))}>
            Sync now
          </Button>
          <Button size="sm" variant="ghost" isDisabled={busy} onPress={() => setRenaming(src.display_name)}>
            Rename
          </Button>
          <Button
            size="sm"
            variant="destructive"
            isDisabled={busy}
            aria-label={`Remove ${src.display_name}`}
            onPress={() => {
              if (globalThis.confirm?.(`Remove ${src.display_name}? Past meetings stay on approved days.`) === false) return
              void act('Remove', () => api.DELETE('/api/calendars/{id}', path))
            }}
          >
            Remove
          </Button>
        </span>
      </div>
      <p className={src.last_error ? 'text-sm text-destructive' : 'text-sm text-muted-foreground'}>{syncStatus(src)}</p>
      {renaming !== null && (
        <form
          className="flex items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            const name = renaming.trim()
            if (!name) return
            void act('Rename', () => api.PATCH('/api/calendars/{id}', { ...path, body: { display_name: name } })).then(() => setRenaming(null))
          }}
        >
          <TextInput label={`New name for ${src.display_name}`} value={renaming} onChange={setRenaming} />
          <Button type="submit" size="sm" isDisabled={busy}>
            Save name
          </Button>
          <Button size="sm" variant="ghost" onPress={() => setRenaming(null)}>
            Cancel
          </Button>
        </form>
      )}
      {src.kind === 'caldav' && (
        <AllowPrivateSwitch
          label={`Allow a private (LAN) address for ${src.display_name}`}
          isSelected={src.allow_private}
          isDisabled={busy}
          onChange={(on) => void act('Change', () => api.PATCH('/api/calendars/{id}', { ...path, body: { allow_private: on } }))}
        />
      )}
      {src.approved_hosts.length > 0 && (
        <div className="flex flex-wrap items-center gap-1 text-sm">
          <span className="text-muted-foreground">Approved hosts:</span>
          {src.approved_hosts.map((h) => (
            <Badge key={h} variant="outline" className="gap-1">
              {h}
              <Button
                size="icon-xs"
                variant="ghost"
                aria-label={`Revoke ${h}`}
                isDisabled={busy}
                onPress={() =>
                  void act('Revoke', () =>
                    api.PATCH('/api/calendars/{id}', { ...path, body: { approved_hosts: toggleHost(src.approved_hosts, h, false) } }),
                  )
                }
              >
                <XIcon aria-hidden />
              </Button>
            </Badge>
          ))}
        </div>
      )}
    </li>
  )
}

/** The list of calendar sources; it refreshes every 30 s so background syncs show up. */
export function CalendarList() {
  const q = $api.useQuery('get', '/api/calendars', {}, { refetchInterval: 30_000 })
  if (q.isPending) return <p className="text-sm text-muted-foreground">Loading calendars…</p>
  if (q.isError) return <p className="text-sm text-destructive">Calendars are unavailable: {problemMessage(q.error, 'request failed')}</p>
  if (q.data.length === 0) return <p className="text-sm text-muted-foreground">No calendars yet. Add one below.</p>
  return (
    <ul aria-label="Calendars" className="flex flex-col">
      {q.data.map((s) => (
        <CalendarRow key={s.id} src={s} />
      ))}
    </ul>
  )
}
