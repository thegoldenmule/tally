import { describe, expect, it } from 'vitest'
import type { Client, Project, Task } from '@/api/types'
import { buildTree, formatRefs, parseRefs } from './catalogModel'

describe('external refs text', () => {
  it('round-trips sorted name=id lines', () => {
    const text = formatRefs({ zeta: '9', bizinta: 'abc=1' })
    expect(text).toBe('bizinta=abc=1\nzeta=9')
    expect(parseRefs(text)).toEqual({ refs: { bizinta: 'abc=1', zeta: '9' } })
  })

  it('treats blank text as no refs and names a bad line', () => {
    expect(parseRefs('  \n')).toEqual({ refs: {} })
    expect(parseRefs('bizinta=1\nnonsense')).toEqual({ error: '"nonsense" is not in the form name=id' })
    expect(parseRefs('=x')).toHaveProperty('error')
    expect(parseRefs('x=')).toHaveProperty('error')
  })
})

describe('buildTree', () => {
  const client = (id: string, code: string) => ({ id, code, name: code }) as Client
  const project = (id: string, code: string, client_id?: string) => ({ id, code, name: code, client_id }) as Project
  const task = (id: string, code: string, project_id: string) => ({ id, code, name: code, project_id }) as Task

  it('groups projects under clients and tasks under projects, loose projects last', () => {
    const tree = buildTree(
      [client('c2', 'ZED'), client('c1', 'ACME')],
      [project('p2', 'B', 'c1'), project('p1', 'A', 'c1'), project('p3', 'LOOSE'), project('p4', 'ORPHAN', 'gone')],
      [task('t1', 'DEV', 'p1'), task('t0', 'ARCH', 'p1')],
    )
    expect(tree.map((n) => n.client?.code ?? null)).toEqual(['ACME', 'ZED', null])
    expect(tree[0].projects.map((p) => p.project.code)).toEqual(['A', 'B'])
    expect(tree[0].projects[0].tasks.map((t) => t.code)).toEqual(['ARCH', 'DEV'])
    expect(tree[1].projects).toEqual([])
    expect(tree[2].projects.map((p) => p.project.code)).toEqual(['LOOSE', 'ORPHAN'])
  })
})
