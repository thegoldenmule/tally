// The audit log viewer (GET /api/events). The API pages forward from a sequence number, so the
// viewer opens on the newest page and steps back by whole pages.
import { useState } from 'react'
import { $api } from '@/api/client'
import type { components } from '@/api/schema'
import { Button } from '@/components/ui/button'
import { formatDateTime } from '@/lib/time'
import { useSettingsZone } from '@/timeline/review'
import { latestPageStart, previousPageStart } from './format'

type Envelope = components['schemas']['Envelope']

/** Events per page. */
export const PAGE_SIZE = 50

/** One page of events as a table; free text is never inlined (events reference blobs by id). */
export function EventTable({ events, tz = Intl.DateTimeFormat().resolvedOptions().timeZone }: { events: Envelope[]; tz?: string }) {
  if (events.length === 0) return <p className="text-sm text-muted-foreground">No events here.</p>
  return (
    <table className="w-full text-left text-sm">
      <caption className="sr-only">Events, oldest first</caption>
      <thead className="text-muted-foreground">
        <tr>
          <th scope="col" className="py-1 pr-3 font-medium">
            Seq
          </th>
          <th scope="col" className="py-1 pr-3 font-medium">
            Time
          </th>
          <th scope="col" className="py-1 pr-3 font-medium">
            Type
          </th>
          <th scope="col" className="py-1 pr-3 font-medium">
            By
          </th>
          <th scope="col" className="py-1 font-medium">
            Data
          </th>
        </tr>
      </thead>
      <tbody>
        {events.map((e) => (
          <tr key={e.seq} className="border-t align-top">
            <td className="py-1 pr-3 tabular-nums">{e.seq}</td>
            <td className="py-1 pr-3 whitespace-nowrap">{formatDateTime(e.occurred_at, tz)}</td>
            <td className="py-1 pr-3 font-mono text-xs">{e.type}</td>
            <td className="py-1 pr-3">{e.actor ?? e.source}</td>
            <td className="py-1">
              <details>
                <summary className="cursor-pointer text-xs text-muted-foreground">
                  <span className="sr-only">Show data of event {e.seq}</span>
                  <span aria-hidden>show</span>
                </summary>
                <pre className="mt-1 max-w-xl overflow-auto rounded bg-muted/40 p-2 text-xs whitespace-pre-wrap">{JSON.stringify(e.data, null, 2)}</pre>
              </details>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

/** The event log section. `eventCount` is the log's size from GET /api/system. */
export function EventLog({ eventCount }: { eventCount: number }) {
  const [after, setAfter] = useState<number | null>(null)
  const start = after ?? latestPageStart(eventCount, PAGE_SIZE)
  const q = $api.useQuery('get', '/api/events', { params: { query: { after_seq: start, limit: PAGE_SIZE } } })
  const page = q.data
  const tz = useSettingsZone()
  const hasNext = page !== undefined && page.events.length === PAGE_SIZE
  return (
    <section aria-labelledby="events-title" className="rounded-xl border p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="events-title" className="font-heading text-base font-semibold">
          Event log
        </h2>
        <div className="flex items-center gap-2" role="group" aria-label="Event log paging">
          <Button size="sm" variant="outline" isDisabled={start === 0} onPress={() => setAfter(0)}>
            First
          </Button>
          <Button size="sm" variant="outline" isDisabled={start === 0} onPress={() => setAfter(previousPageStart(start, PAGE_SIZE))}>
            Older
          </Button>
          <Button size="sm" variant="outline" isDisabled={!hasNext} onPress={() => setAfter(page?.next_after_seq ?? start)}>
            Newer
          </Button>
          <Button size="sm" variant="outline" onPress={() => setAfter(null)}>
            Latest
          </Button>
        </div>
      </div>
      <p className="mt-1 text-xs text-muted-foreground">
        {page && page.events.length > 0 ? `Events ${page.events[0].seq} to ${page.events[page.events.length - 1].seq} of ${eventCount.toLocaleString()}.` : ''}
      </p>
      <div className="mt-2 overflow-x-auto">
        {q.isPending && <p role="status">Loading events…</p>}
        {q.isError && <p role="alert">Could not load the events.</p>}
        {page && <EventTable events={page.events} tz={tz} />}
      </div>
    </section>
  )
}
