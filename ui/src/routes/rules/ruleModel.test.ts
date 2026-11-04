import { describe, expect, it } from 'vitest'
import type { Project, Rule, Task } from '@/api/types'
import { describeMatch, describeTarget, moveRule, samePriority } from './ruleModel'

const rule = (id: string, priority: number, enabled = true, over: Partial<Rule> = {}): Rule => ({
  id,
  priority,
  enabled,
  match: { kind: 'repo', value: `repo-${id}` },
  then: { project_id: 'p1' },
  ...over,
})

describe('samePriority', () => {
  it('lists the other enabled rules at the same priority', () => {
    const m = samePriority([rule('a', 100), rule('b', 100), rule('c', 100, false), rule('d', 90)])
    expect(m.get('a')).toEqual(['b'])
    expect(m.get('b')).toEqual(['a'])
    expect(m.has('c')).toBe(false) // disabled rules never tie
    expect(m.has('d')).toBe(false)
  })
})

describe('moveRule', () => {
  const apply = (rules: Rule[], changes: { id: string; priority: number }[]) =>
    rules.map((r) => ({ ...r, priority: changes.find((c) => c.id === r.id)?.priority ?? r.priority })).sort((a, b) => b.priority - a.priority)

  it('moves a rule up by taking the priority just above the one it passes', () => {
    const rules = [rule('a', 200), rule('b', 100), rule('c', 50)]
    const changes = moveRule(rules, 'c', -1)
    expect(changes).toEqual([{ id: 'c', priority: 101 }])
    expect(apply(rules, changes).map((r) => r.id)).toEqual(['a', 'c', 'b'])
  })

  it('moves a rule down', () => {
    const rules = [rule('a', 200), rule('b', 100), rule('c', 50)]
    const changes = moveRule(rules, 'a', 1)
    expect(changes).toEqual([{ id: 'a', priority: 99 }])
    expect(apply(rules, changes).map((r) => r.id)).toEqual(['b', 'a', 'c'])
  })

  it('keeps priorities strictly descending when neighbours are adjacent or equal', () => {
    for (const prios of [[10, 9, 8], [5, 5, 5], [3, 2, 1]]) {
      for (let from = 0; from < 3; from++) {
        for (const dir of [-1, 1] as const) {
          const rules = prios.map((p, i) => rule(String.fromCharCode(97 + i), p))
          const changes = moveRule(rules, rules[from].id, dir)
          const to = from + dir
          if (to < 0 || to > 2) {
            expect(changes).toEqual([])
            continue
          }
          const next = rules.map((r) => ({ ...r, priority: changes.find((c) => c.id === r.id)?.priority ?? r.priority }))
          const want = [...rules]
          want.splice(to, 0, ...want.splice(from, 1))
          const got = [...next].sort((a, b) => b.priority - a.priority)
          expect(got.map((r) => r.id)).toEqual(want.map((r) => r.id))
          expect(new Set(next.map((r) => r.priority)).size).toBe(3) // no ties left
        }
      }
    }
  })

  it('does nothing at the ends or for an unknown rule', () => {
    const rules = [rule('a', 2), rule('b', 1)]
    expect(moveRule(rules, 'a', -1)).toEqual([])
    expect(moveRule(rules, 'b', 1)).toEqual([])
    expect(moveRule(rules, 'zzz', 1)).toEqual([])
  })
})

describe('descriptions', () => {
  it('resolves repo names and scopes', () => {
    const names = (id: string) => ({ r1: 'acme-api' })[id as 'r1']
    expect(describeMatch(rule('a', 1, true, { match: { kind: 'repo', value: 'r1' } }), names)).toBe('Repository: acme-api')
    expect(describeMatch(rule('a', 1, true, { match: { kind: 'repo', value: 'zz' } }), names)).toBe('Repository: zz')
    expect(describeMatch(rule('a', 1, true, { match: { kind: 'branch_regex', value: '^feat/', repo_id: 'r1' } }), names)).toBe('Branch (regex): ^feat/ in acme-api')
  })

  it('names the target project and task', () => {
    const projects = [{ id: 'p1', name: 'Website' }] as Project[]
    const tasks = [{ id: 't1', name: 'Dev' }] as Task[]
    expect(describeTarget(rule('a', 1), projects, tasks)).toBe('Website')
    expect(describeTarget(rule('a', 1, true, { then: { project_id: 'p1', task_id: 't1' } }), projects, tasks)).toBe('Website / Dev')
    expect(describeTarget(rule('a', 1, true, { then: { project_id: 'gone' } }), projects, tasks)).toBe('Unknown project')
  })
})
