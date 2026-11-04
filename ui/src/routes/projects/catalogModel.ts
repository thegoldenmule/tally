// Pure helpers of the projects screen: external refs text, and the client → project → task tree.
import type { Client, Project, Task } from '@/api/types'

/** One line per exporter id: `bizinta=abc123`. */
export function formatRefs(refs: Record<string, string> | undefined): string {
  return Object.entries(refs ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

/** Parses {@link formatRefs} text; an `error` names the first bad line. */
export function parseRefs(text: string): { refs: Record<string, string> } | { error: string } {
  const refs: Record<string, string> = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line) continue
    const i = line.indexOf('=')
    const key = i > 0 ? line.slice(0, i).trim() : ''
    const value = i > 0 ? line.slice(i + 1).trim() : ''
    if (!key || !value) return { error: `"${line}" is not in the form name=id` }
    refs[key] = value
  }
  return { refs }
}

/** A project with its tasks. */
export interface ProjectNode {
  project: Project
  tasks: Task[]
}

/** A client (or none) with its projects. */
export interface ClientNode {
  client: Client | null
  projects: ProjectNode[]
}

const byCode = (a: { code: string }, b: { code: string }) => a.code.localeCompare(b.code)

/** Groups the catalog for display: clients by code, then projects without a client last. */
export function buildTree(clients: Client[], projects: Project[], tasks: Task[]): ClientNode[] {
  const node = (p: Project): ProjectNode => ({ project: p, tasks: tasks.filter((t) => t.project_id === p.id).sort(byCode) })
  const out: ClientNode[] = [...clients].sort(byCode).map((client) => ({
    client,
    projects: projects.filter((p) => p.client_id === client.id).sort(byCode).map(node),
  }))
  const known = new Set(clients.map((c) => c.id))
  const loose = projects.filter((p) => !p.client_id || !known.has(p.client_id)).sort(byCode).map(node)
  if (loose.length) out.push({ client: null, projects: loose })
  return out
}
