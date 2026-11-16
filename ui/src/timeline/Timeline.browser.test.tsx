// Vitest browser mode (real Chromium layout): the Timeline's pointer pipeline from DOM events to
// commands, without the app, router or mocks around it.
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { userEvent } from 'vitest/browser'
import '@/index.css'
import type { DayModel } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { parseInstant } from '@/lib/intervals'
import type { DayCommands } from './commands'
import { emptySelection, selectionReducer, type SelectionState } from './selection'
import { Timeline } from './Timeline'

const day: DayModel = scenarios['sample:meeting-overlap'].day
const catalog = { projects: scenarios['sample:meeting-overlap'].catalog.projects, tasks: scenarios['sample:meeting-overlap'].catalog.tasks }
const ENTRY = 'entry:01M6F4DGR04RE2FNA6Z78Y6YCF'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function fakeCommands() {
  const ok = vi.fn(async () => {})
  return {
    create: vi.fn(async () => 'new-id'),
    patch: ok,
    setRange: vi.fn(async () => {}),
    move: vi.fn(async () => {}),
    remove: ok,
    split: vi.fn(async () => {}),
    merge: ok,
    duplicate: ok,
    snap: ok,
    accept: vi.fn(async () => {}),
    dismiss: ok,
    undo: ok,
    redo: ok,
    reopen: vi.fn(async () => true),
    markGap: vi.fn(async () => true),
    unmarkGap: vi.fn(async () => true),
    ignoreConflict: vi.fn(async () => true),
    resolveConflict: vi.fn(async () => true),
    canUndo: false,
    canRedo: false,
  } satisfies DayCommands
}

let root: Root
let host: HTMLDivElement
let commands: ReturnType<typeof fakeCommands>
let selection: SelectionState
let onEntryCreated: ReturnType<typeof vi.fn<(id: string) => void>>

let shown: DayModel = day

function render(d: DayModel = shown) {
  shown = d
  act(() =>
    root.render(
      <Timeline
        day={d}
        entries={d.entries}
        hiddenProposals={new Set()}
        catalog={catalog}
        gridMinutes={15}
        zoom="work"
        now={parseInstant('2026-11-02T16:30:00Z')}
        commands={commands}
        selection={selection}
        onSelection={(a) => {
          selection = selectionReducer(selection, a)
          render()
        }}
        onEntryCreated={onEntryCreated}
      />,
    ),
  )
}

beforeEach(() => {
  host = document.createElement('div')
  host.style.width = '1200px'
  document.body.append(host)
  root = createRoot(host)
  commands = fakeCommands()
  selection = emptySelection
  onEntryCreated = vi.fn<(id: string) => void>()
  render(day)
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

function tracks() {
  return host.querySelector<HTMLElement>('[data-testid="timeline-tracks"]')!
}

function xOf(iso: string) {
  const el = tracks()
  const r = el.getBoundingClientRect()
  const s = Number(el.dataset.viewStart)
  const e = Number(el.dataset.viewEnd)
  return r.left + ((parseInstant(iso) - s) / (e - s)) * r.width
}

function pointer(type: string, target: Element, x: number, y: number, init: PointerEventInit = {}) {
  act(() => {
    target.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 7, button: 0, clientX: x, clientY: y, ...init }))
  })
}

function drag(target: Element, from: [number, number], to: [number, number], init: PointerEventInit = {}) {
  pointer('pointerdown', target, ...from, init)
  for (let i = 1; i <= 8; i++) pointer('pointermove', tracks(), from[0] + ((to[0] - from[0]) * i) / 8, from[1] + ((to[1] - from[1]) * i) / 8, init)
  pointer('pointerup', tracks(), ...to, init)
}

describe('Timeline pointer machine in a real browser', () => {
  it('drags an entry body to move it by the snapped delta', async () => {
    const el = host.querySelector(`[data-block-id="${ENTRY}"]`)!
    const r = el.getBoundingClientRect()
    const y = r.top + r.height / 2
    // Grab at 13:30, release at 14:33: start 14:03 snaps to 14:00.
    drag(el, [r.left + r.width / 2, y], [xOf('2026-11-02T20:33:00Z'), y])
    await vi.waitFor(() => expect(commands.move).toHaveBeenCalled())
    expect(commands.move).toHaveBeenCalledWith(['01M6F4DGR04RE2FNA6Z78Y6YCF'], 60 * 60_000, 'Moved to 2:00–3:00 pm.', { '01M6F4DGR04RE2FNA6Z78Y6YCF': 1 }) // version seen at pointerdown
  })

  it('drags the end edge to resize, with Alt for 1-minute precision', async () => {
    const el = host.querySelector(`[data-block-id="${ENTRY}"] [data-edge="end"]`)!
    const r = el.getBoundingClientRect()
    const y = r.top + r.height / 2
    drag(el, [r.left + 2, y], [xOf('2026-11-02T20:41:00Z'), y], { altKey: true })
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    const [id, range] = commands.setRange.mock.calls[0] as unknown as [string, { start: number; end: number }]
    expect(id).toBe('01M6F4DGR04RE2FNA6Z78Y6YCF')
    expect(new Date(range.end).toISOString()).toBe('2026-11-02T20:41:00.000Z')
  })

  it('click-drags on empty timesheet space to create', async () => {
    const lane = host.querySelector('[role=group][data-lane-id="timesheet"]')!
    const r = lane.getBoundingClientRect()
    const y = r.top + r.height / 2
    drag(lane, [xOf('2026-11-02T22:10:00Z'), y], [xOf('2026-11-02T22:40:00Z'), y])
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T22:00:00.000Z', '2026-11-02T22:45:00.000Z'])
  })

  it('a press without movement selects instead of editing', () => {
    const el = host.querySelector(`[data-block-id="${ENTRY}"]`)!
    const r = el.getBoundingClientRect()
    drag(el, [r.left + 20, r.top + 5], [r.left + 21, r.top + 5])
    expect(selection.selected).toEqual([ENTRY])
    expect(commands.move).not.toHaveBeenCalled()
  })

  it('a suggestion dragged onto the timesheet is accepted', async () => {
    const el = host.querySelector('[data-block-id="proposal:p-1"]')!
    const r = el.getBoundingClientRect()
    const lane = host.querySelector('[role=group][data-lane-id="timesheet"]')!.getBoundingClientRect()
    drag(el, [r.left + 4, r.top + r.height / 2], [r.left + 4, lane.top + lane.height / 2])
    await vi.waitFor(() => expect(commands.accept).toHaveBeenCalledWith(['p-1']))
  })

  it('keyboard: Enter grabs, arrows move, Enter commits', async () => {
    const el = host.querySelector<HTMLElement>(`[data-block-id="${ENTRY}"]`)!
    act(() => el.focus())
    await userEvent.keyboard('{Enter}{ArrowRight}{Enter}')
    await vi.waitFor(() => expect(commands.setRange).toHaveBeenCalled())
    const [, range] = commands.setRange.mock.calls[0] as unknown as [string, { start: number; end: number }]
    expect(new Date(range.start).toISOString()).toBe('2026-11-02T19:15:00.000Z')
  })
})

describe('project lanes', () => {
  const LANE = 'project:/Users/me/src/acme-api'

  it('shows the project name with a Claude badge, names the lane as Claude activity and lists its folder', () => {
    const header = host.querySelector<HTMLElement>(`[data-testid="lane-header-${LANE}"]`)!
    expect(header.textContent).toBe('acme-api')
    expect(header.querySelector('[data-badge="claude"]')).not.toBeNull()
    expect(header.title).toBe('/Users/me/src/acme-api')
    const group = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    expect(group.getAttribute('aria-label')).toBe('Claude activity in acme-api')
    expect(host.querySelector('[role=group][data-lane-id="commits"]')).toBeNull()
    expect(host.textContent).not.toContain('Claude:')
  })

  it('draws commits in the project lane, focusable and selectable like before', async () => {
    const commit = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-kind="commit"]`)!
    expect(commit.getAttribute('aria-roledescription')).toBe('commit')
    expect(commit.getAttribute('aria-label')).toMatch(/^Commit [0-9a-f]{7} in acme-api: /)
    act(() => commit.focus())
    await userEvent.keyboard(' ')
    expect(selection.selected).toEqual([commit.dataset.blockId])
  })

  it('draws six concurrent worktrees as one full-height bar in a lane of fixed height, with a hover title', async () => {
    const lane = day.lanes.claude[0]
    const turns = Array.from({ length: 6 }, (_, i) => ({
      ...lane.blocks.find((b) => b.kind === 'turn')!,
      session_id: `wt-${i}`,
      prompt_id: `wt-${i}`,
      branch: `wt-${i}`,
      start: `2026-11-02T16:${String(i * 2).padStart(2, '0')}:00Z`,
      end: '2026-11-02T17:30:00Z',
    }))
    const before = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!.getBoundingClientRect().height
    const wts = turns.map((b, i) => ({ key: `dir:/Users/me/src/acme-api/.claude/worktrees/w${i}`, label: '', blocks: [b] }))
    render({ ...day, lanes: { ...day.lanes, claude: [lane, ...wts] } })
    const track = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    const header = host.querySelector<HTMLElement>(`[data-testid="lane-header-${LANE}"]`)!
    const tr = track.getBoundingClientRect()
    expect(tr.height).toBe(before)
    expect(header.getBoundingClientRect().height).toBe(tr.height)
    expect(track.querySelector('[data-kind="turn"]')).toBeNull()
    // The worktrees' turns and the lane's own 16:18–16:51 turn are one bar from 16:00 to 17:30.
    const bars = Array.from(track.querySelectorAll<HTMLElement>('[data-kind="span"]')).filter((el) => {
      const r = el.getBoundingClientRect()
      return r.right > xOf('2026-11-02T16:00:00Z') && r.left < xOf('2026-11-02T17:30:00Z')
    })
    expect(bars).toHaveLength(1)
    const bar = bars[0].getBoundingClientRect()
    expect(bar.left).toBeCloseTo(xOf('2026-11-02T16:00:00Z'), 0)
    expect(bar.right).toBeCloseTo(xOf('2026-11-02T17:30:00Z'), 0)
    expect(bar.height).toBe(track.clientHeight - 6)
    expect(bars[0].getAttribute('aria-roledescription')).toBe('Claude activity')
    expect(bars[0].getAttribute('aria-label')).toMatch(/^Claude activity in acme-api on wt-0, .*, wt-5 and feature\/ABC-123, .*, 7 turns, /)
    expect(bars[0].title.split('\n')).toEqual([
      'acme-api',
      'Branches: wt-0, wt-1, wt-2, wt-3, wt-4, wt-5, feature/ABC-123',
      expect.stringMatching(/–.* · 7 turns$/),
      expect.stringMatching(/^Maps to /),
    ])
    // It is one keyboard stop, selected as a whole (the panel then lists its turns: DayView test).
    act(() => bars[0].focus())
    await userEvent.keyboard(' ')
    expect(selection.selected).toEqual([bars[0].dataset.blockId])
  })

  it('Enter on time two projects shared (split_even) creates an entry with no project', async () => {
    const lane = day.lanes.claude[0]
    const base = lane.blocks.find((b) => b.kind === 'turn')!
    const other = { project_id: 'prj-other', billable: false }
    const at = { start: '2026-11-02T22:00:00Z', end: '2026-11-02T23:00:00Z' }
    const pair = (session: string, key = base.key) => [
      { ...base, ...at, session_id: session, prompt_id: session, key },
      { ...base, ...at, kind: 'attention' as const, session_id: session, prompt_id: undefined, key, weight: 0.5 },
    ]
    const wt = { key: 'dir:/Users/me/src/acme-api/.claude/worktrees/w', label: '', blocks: pair('x2', other) }
    render({ ...day, lanes: { ...day.lanes, claude: [{ ...lane, blocks: [...lane.blocks, ...pair('x1')] }, wt] } })
    const shared = Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-kind="span"]`)).find((el) =>
      /split between/.test(el.getAttribute('aria-label') ?? ''),
    )!
    act(() => shared.focus())
    await userEvent.keyboard('{Enter}')
    await vi.waitFor(() => expect(commands.create).toHaveBeenCalled())
    const [range, fields] = commands.create.mock.calls[0] as unknown as [{ start: number; end: number }, { project_id?: string }]
    expect([range.start, range.end].map((t) => new Date(t).toISOString())).toEqual(['2026-11-02T22:00:00.000Z', '2026-11-02T23:00:00.000Z'])
    expect(fields.project_id).toBeUndefined()
    // No default project: the picker opens for the new entry.
    await vi.waitFor(() => expect(onEntryCreated).toHaveBeenCalledWith('new-id'))
  })

  it('arrow keys move between spans and commits in time order', async () => {
    const blocks = Array.from(host.querySelectorAll<HTMLElement>(`[role=group][data-lane-id="${LANE}"] [data-block-id]`))
    expect(blocks.map((el) => el.dataset.kind)).toEqual(['span', 'span', 'commit', 'span', 'span', 'span'])
    act(() => blocks[0].focus())
    await userEvent.keyboard('{ArrowRight}{ArrowRight}')
    expect(document.activeElement).toBe(host.querySelector(`[data-block-id="${blocks[2].dataset.blockId}"]`))
    await userEvent.keyboard('{ArrowRight}')
    expect(selection.selected).toEqual([blocks[3].dataset.blockId])
  })

  it('draws attention as a lighter full-height band behind the bars', () => {
    const track = host.querySelector<HTMLElement>(`[role=group][data-lane-id="${LANE}"]`)!
    const bands = track.querySelectorAll<HTMLElement>('[data-testid="attention"]')
    expect(bands.length).toBeGreaterThan(0)
    expect(bands[0].getBoundingClientRect().height).toBe(track.clientHeight - 6)
    expect(bands[0].getAttribute('aria-hidden')).toBe('true')
  })

  it('gives every kind of block a hover title, apart from its accessible name', () => {
    const titleOf = (sel: string) => host.querySelector<HTMLElement>(sel)!.title
    const meeting = host.querySelector<HTMLElement>('[data-kind="meeting"]')!
    expect(meeting.title).toMatch(/^.+\n\d{1,2}:\d{2}( [ap]m)?–\d{1,2}:\d{2} [ap]m$/)
    expect(meeting.title).not.toBe(meeting.getAttribute('aria-label'))
    expect(titleOf('[data-kind="commit"]')).toBe('25c21fd ABC-123: use a fake clock in TestCheckout')
    expect(titleOf('[data-block-id="proposal:p-1"]')).toMatch(/\n\d{1,2}:\d{2}( [ap]m)?–\d{1,2}:\d{2} [ap]m$/)
    expect(titleOf(`[data-block-id="${ENTRY}"]`)).toMatch(/\n\d{1,2}:\d{2}( [ap]m)?–\d{1,2}:\d{2} [ap]m$/)
    expect(titleOf('[data-kind="span"]')).toMatch(/^acme-api\nBranch: feature\/ABC-123\n/)
  })
})
