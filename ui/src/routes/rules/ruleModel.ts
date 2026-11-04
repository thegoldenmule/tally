// Pure helpers of the rules screen: labels, equal-priority ties and priority reordering.
import type { Project, Rule, Task } from '@/api/types'

/** Match kinds in the order the form offers them. */
export const MATCH_KINDS: { kind: Rule['match']['kind']; label: string; placeholder: string; help: string }[] = [
  { kind: 'repo', label: 'Repository', placeholder: '', help: 'Claude activity in this git repository.' },
  { kind: 'dir', label: 'Directory', placeholder: '/home/me/work/acme', help: 'Activity in this directory or below (for work outside git).' },
  { kind: 'branch_regex', label: 'Branch (regex)', placeholder: '^feature/ACME-', help: 'A Go regular expression matched against the branch name.' },
  { kind: 'path_glob', label: 'File path (glob)', placeholder: 'services/billing/**', help: 'Matches files touched in a turn; ** crosses folders.' },
  { kind: 'calendar_title_regex', label: 'Meeting title (regex)', placeholder: '^Acme standup$', help: 'A Go regular expression matched against the meeting title.' },
  { kind: 'calendar_organizer', label: 'Meeting organizer', placeholder: 'pm@acme.example', help: "The organizer's email address (case-insensitive)." },
]

/** The label of a match kind. */
export function kindLabel(kind: Rule['match']['kind']): string {
  return MATCH_KINDS.find((k) => k.kind === kind)?.label ?? kind
}

/** A short human description of a rule's match; `repoName` resolves repo ids. */
export function describeMatch(rule: Rule, repoName: (id: string) => string | undefined): string {
  const { kind, value, repo_id } = rule.match
  const shown = kind === 'repo' ? (repoName(value) ?? value) : value
  const scope = repo_id ? ` in ${repoName(repo_id) ?? repo_id}` : ''
  return `${kindLabel(kind)}: ${shown}${scope}`
}

/** "Client · Project / Task" style label of a rule's target. */
export function describeTarget(rule: Rule, projects: Project[], tasks: Task[]): string {
  const p = projects.find((x) => x.id === rule.then.project_id)
  const t = rule.then.task_id ? tasks.find((x) => x.id === rule.then.task_id) : undefined
  const name = p ? p.name : 'Unknown project'
  return t ? `${name} / ${t.name}` : name
}

/**
 * For every enabled rule that shares its priority with other enabled rules, the ids of those
 * others. Whether such rules really collide depends on the evidence (the engine reports a tie
 * only when both match the same thing); "Test" on a day shows the real ones.
 */
export function samePriority(rules: Rule[]): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const r of rules) {
    if (!r.enabled) continue
    const others = rules.filter((o) => o.enabled && o.id !== r.id && o.priority === r.priority).map((o) => o.id)
    if (others.length) out.set(r.id, others)
  }
  return out
}

/**
 * Priority changes that move rule `id` one place up (-1) or down (+1) in a descending-priority
 * list, keeping priorities strictly descending. Untouched rules keep their priorities where possible.
 */
export function moveRule(rules: Rule[], id: string, direction: -1 | 1): { id: string; priority: number }[] {
  const order = [...rules]
  const from = order.findIndex((r) => r.id === id)
  const to = from + direction
  if (from < 0 || to < 0 || to >= order.length) return []
  const moved = order[from]
  const past = order[to]
  order.splice(from, 1)
  order.splice(to, 0, moved)

  const next = new Map(order.map((r) => [r.id, r.priority]))
  next.set(moved.id, past.priority + direction * -1) // just on the other side of the rule it passed
  let prev = Infinity
  for (const r of order) {
    let p = next.get(r.id)!
    if (p >= prev) p = prev - 1
    next.set(r.id, p)
    prev = p
  }
  return order.filter((r) => next.get(r.id) !== r.priority).map((r) => ({ id: r.id, priority: next.get(r.id)! }))
}
