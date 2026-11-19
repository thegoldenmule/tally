import type { CSSProperties } from 'react'
import type { Client, Project, ProjectKey } from '@/api/types'
import { sweep, union, type Interval } from '@/lib/intervals'

export interface ClientColour {
  id: string
  name: string
  fill: string
}

export const noClient: ClientColour = { id: '', name: 'No client', fill: 'var(--client-neutral)' }

/** Use the full catalog, including archived clients, so every day uses the same palette. */
export function clientColours(clients: Client[], projects: Project[]) {
  const byId = new Map<string, ClientColour>()
  const sorted = [...clients].sort((a, b) => a.id.localeCompare(b.id))
  sorted.forEach(({ id, name }, index) => {
    // Golden-angle spacing keeps successive clients distinct as the catalog grows.
    const hue = (200 + index * 137.508) % 360
    byId.set(id, { id, name, fill: `oklch(var(--client-lightness) 0.12 ${hue})` })
  })
  const byProject = new Map(projects.map((p) => [p.id, byId.get(p.client_id ?? '')]))
  return (key?: Pick<ProjectKey, 'project_id'>) => byProject.get(key?.project_id ?? '') ?? noClient
}

export interface ClientBand extends Interval {
  clients: ClientColour[]
}

/** Merge touching intervals of one client and keep all client colours where time is shared. */
export function clientBands(items: { start: number; end: number; client: ClientColour }[]): ClientBand[] {
  const sets = new Map<ClientColour, Interval[]>()
  for (const item of items) {
    const intervals = sets.get(item.client)
    if (intervals) intervals.push(item)
    else sets.set(item.client, [item])
  }
  if (sets.size === 1) return union(items).map(({ start, end }) => ({ start, end, clients: [items[0].client] }))
  const clients = new Map([...sets.keys()].map((client) => [client.id, client]))
  return sweep(Array.from(sets, ([client, intervals]) => ({ key: client.id, intervals }))).map(({ start, end, keys }) => ({
    start, end, clients: keys.map((id) => clients.get(id)!),
  }))
}

/** Intersect disjoint, sorted client bands with the ranges visible in this row. */
export function clipClientBands(bands: ClientBand[], visible: Interval[]): ClientBand[] {
  const windows = union(visible)
  const clipped: ClientBand[] = []
  let i = 0
  let j = 0
  while (i < bands.length && j < windows.length) {
    const band = bands[i]
    const window = windows[j]
    const start = Math.max(band.start, window.start)
    const end = Math.min(band.end, window.end)
    if (start < end) clipped.push({ start, end, clients: band.clients })
    if (band.end <= window.end) i++
    else j++
  }
  return clipped
}

export function clientFill(clients: readonly ClientColour[]): CSSProperties {
  if (clients.length <= 1) return { backgroundColor: (clients[0] ?? noClient).fill }
  const bands = clients.map(({ fill }, i) => `${fill} ${100 * i / clients.length}% ${100 * (i + 1) / clients.length}%`)
  return { backgroundImage: `linear-gradient(to bottom, ${bands.join(', ')})` }
}
