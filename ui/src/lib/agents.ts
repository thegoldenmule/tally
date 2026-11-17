// The coding agents tally reads activity from (docs/CODEX-PLAN.md §3.5): Claude Code and Codex.
// Activity blocks and live sessions carry `agent`; the UI names it in text everywhere it shows a
// badge, so the agent never rests on colour or a glyph alone.
import type { components } from '@/api/schema'

/** A coding agent, as the API names it. */
export type Agent = components['schemas']['ActivityBlock']['agent']

/** Display order: Claude first, then Codex. */
export const AGENTS: readonly Agent[] = ['claude', 'codex']

/** The agent's display name: "Claude" or "Codex" (an unknown value reads as Claude, as in the API). */
export function agentName(a: string | undefined): string {
  return a === 'codex' ? 'Codex' : 'Claude'
}

/** The distinct agents of some blocks, in display order. */
export function agentsOf(xs: Iterable<string | undefined>): Agent[] {
  const seen = new Set<string>()
  for (const x of xs) seen.add(x === 'codex' ? 'codex' : 'claude')
  return AGENTS.filter((a) => seen.has(a))
}

/** "Claude", "Codex", or "Claude and Codex". */
export function agentsText(as: readonly Agent[]): string {
  const names = (as.length ? as : (['claude'] as const)).map(agentName)
  return names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}` : names[0]
}
