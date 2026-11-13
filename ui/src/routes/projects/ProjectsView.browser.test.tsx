// Vitest browser mode: the projects screen against an in-memory API (MSW service worker).
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import type { Client, Project, Task } from '@/api/types'
import { toastQueue } from '@/lib/toast'
import { ProjectsView } from './ProjectsView'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let clients: Client[] = []
let projects: Project[] = []
let tasks: Task[] = []
let posted: { path: string; body: Record<string, unknown> }[] = []
let seq = 0

// Lists leave archived items out unless ?include_archived=true, as the daemon does.
const listed = <T extends { archived: boolean }>(xs: T[], request: Request) =>
  HttpResponse.json(new URL(request.url).searchParams.get('include_archived') === 'true' ? xs : xs.filter((x) => !x.archived))
let unarchiveStatus = 204
// When set, unarchive replies wait for it (to press twice while one is in flight).
let unarchiveGate: Promise<void> | null = null

const worker = setupWorker(
  http.get('/api/clients', ({ request }) => listed(clients, request)),
  http.get('/api/projects', ({ request }) => listed(projects, request)),
  http.get('/api/tasks', ({ request }) => listed(tasks, request)),
  http.post('/api/clients', async ({ request }) => {
    const b = (await request.json()) as Record<string, unknown>
    posted.push({ path: '/api/clients', body: b })
    if (clients.some((c) => c.code === b.code)) return HttpResponse.json({ title: 'Conflict', status: 409, detail: `a client with code "${b.code}" already exists` }, { status: 409 })
    const c = { id: `c${++seq}`, archived: false, external_refs: {}, ...b } as unknown as Client
    clients = [...clients, c]
    return HttpResponse.json(c, { status: 201 })
  }),
  http.post('/api/projects', async ({ request }) => {
    const b = (await request.json()) as Record<string, unknown>
    posted.push({ path: '/api/projects', body: b })
    const p = { id: `p${++seq}`, archived: false, external_refs: {}, ...b } as unknown as Project
    projects = [...projects, p]
    return HttpResponse.json(p, { status: 201 })
  }),
  http.delete('/api/projects/:id', ({ params }) => {
    projects = projects.map((p) => (p.id === params.id ? { ...p, archived: true } : p))
    return new HttpResponse(null, { status: 204 })
  }),
  http.post('/api/:kind/:id/unarchive', async ({ params }) => {
    if (unarchiveGate) await unarchiveGate
    posted.push({ path: `/api/${String(params.kind)}/${String(params.id)}/unarchive`, body: {} })
    if (unarchiveStatus !== 204)
      return HttpResponse.json({ title: 'Conflict', status: unarchiveStatus, detail: 'a project with code "OLD" already exists for this client' }, { status: unarchiveStatus })
    const un = <T extends { id: string; archived: boolean }>(xs: T[]) => xs.map((x) => (x.id === params.id ? { ...x, archived: false } : x))
    if (params.kind === 'clients') clients = un(clients)
    if (params.kind === 'projects') projects = un(projects)
    if (params.kind === 'tasks') tasks = un(tasks)
    return new HttpResponse(null, { status: 204 })
  }),
)

let root: Root
let host: HTMLDivElement

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

beforeEach(() => {
  clients = []
  projects = []
  tasks = []
  posted = []
  unarchiveStatus = 204
  unarchiveGate = null
  toastQueue.clear()
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  act(() =>
    root.render(
      <QueryClientProvider client={qc}>
        <ProjectsView />
      </QueryClientProvider>,
    ),
  )
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

describe('ProjectsView', () => {
  it('shows the empty state, then creates a client and a project under it', async () => {
    await expect.element(page.getByTestId('catalog-empty')).toBeVisible()

    await userEvent.click(page.getByRole('button', { name: 'Add client' }))
    await userEvent.fill(page.getByLabelText('Code'), 'ACME')
    await userEvent.fill(page.getByLabelText('Name'), 'Acme Corp')
    await userEvent.fill(page.getByLabelText('External ids'), 'bizinta=c-1')
    await userEvent.click(page.getByRole('button', { name: 'Create' }))
    await expect.element(page.getByTestId('client-ACME')).toBeVisible()
    expect(posted[0].body).toMatchObject({ code: 'ACME', name: 'Acme Corp', external_refs: { bizinta: 'c-1' } })
    await expect.element(page.getByText('bizinta: c-1')).toBeVisible()

    await userEvent.click(page.getByRole('button', { name: 'Project', exact: true }))
    await userEvent.fill(page.getByLabelText('Code'), 'WEB')
    await userEvent.fill(page.getByLabelText('Name'), 'Website')
    await userEvent.click(page.getByRole('button', { name: 'Create' }))
    await expect.element(page.getByTestId('project-WEB')).toBeVisible()
    expect(posted[1].body).toMatchObject({ code: 'WEB', client_id: 'c1', billable_default: true })
  })

  it('shows the server problem for a duplicate code and keeps the dialog open', async () => {
    clients = [{ id: 'c0', code: 'ACME', name: 'Acme', billable_default: false, external_refs: {}, archived: false }]
    await userEvent.click(page.getByRole('button', { name: 'Add client' }))
    await userEvent.fill(page.getByLabelText('Code'), 'ACME')
    await userEvent.fill(page.getByLabelText('Name'), 'Again')
    await userEvent.click(page.getByRole('button', { name: 'Create' }))
    await expect.element(page.getByRole('alert')).toBeVisible()
    expect(page.getByRole('alert').element().textContent).toMatch(/already exists/)
  })

  it('rejects a malformed external id line without calling the API', async () => {
    await userEvent.click(page.getByRole('button', { name: 'Add client' }))
    await userEvent.fill(page.getByLabelText('Code'), 'X')
    await userEvent.fill(page.getByLabelText('Name'), 'X')
    await userEvent.fill(page.getByLabelText('External ids'), 'nonsense')
    await userEvent.click(page.getByRole('button', { name: 'Create' }))
    await expect.element(page.getByRole('alert')).toBeVisible()
    expect(page.getByRole('alert').element().textContent).toMatch(/name=id/)
    expect(posted).toHaveLength(0)
  })

  it('archives a project after confirming', async () => {
    projects = [{ id: 'p0', code: 'OLD', name: 'Old', billable_default: false, external_refs: {}, archived: false }]
    await expect.element(page.getByTestId('project-OLD')).toBeVisible()
    await userEvent.click(page.getByRole('button', { name: 'Archive project Old' }))
    await userEvent.click(page.getByRole('button', { name: 'Archive', exact: true }))
    await expect.element(page.getByTestId('catalog-empty')).toBeVisible()
  })

  it('shows archived items on request and unarchives them', async () => {
    clients = [{ id: 'c0', code: 'ACME', name: 'Acme', billable_default: false, external_refs: {}, archived: true }]
    projects = [{ id: 'p0', client_id: 'c0', code: 'OLD', name: 'Old', billable_default: false, external_refs: {}, archived: true }]
    tasks = [
      { id: 't0', project_id: 'p0', code: 'DEV', name: 'Dev', billable_default: false, external_refs: {}, archived: false },
      { id: 't1', project_id: 'p0', code: 'GONE', name: 'Gone', billable_default: false, external_refs: {}, archived: true },
    ]
    await expect.element(page.getByTestId('catalog-empty')).toBeVisible()

    await userEvent.click(page.getByText('Show archived', { exact: true }))
    await expect.element(page.getByRole('switch', { name: 'Show archived' })).toBeChecked()
    const project = page.getByTestId('project-OLD')
    await expect.element(project).toBeVisible()
    await expect.element(project.getByText('Archived', { exact: true }).first()).toBeVisible()
    await expect.element(page.getByTestId('task-GONE')).toBeVisible()
    // An archived item offers Unarchive instead of edit, add and archive.
    expect(page.getByRole('button', { name: 'Archive project Old' }).query()).toBeNull()
    expect(page.getByRole('button', { name: 'Edit client Acme' }).query()).toBeNull()

    await userEvent.click(page.getByRole('button', { name: 'Unarchive client Acme' }))
    await userEvent.click(page.getByRole('button', { name: 'Unarchive project Old' }))
    await expect.element(page.getByRole('button', { name: 'Archive project Old' })).toBeVisible()
    expect(posted.map((x) => x.path)).toEqual(['/api/clients/c0/unarchive', '/api/projects/p0/unarchive'])
    expect(toastQueue.visibleToasts.map((t) => t.content.message)).toContain('Unarchived project Old.')

    // Back to active items only: the client, the project and its active task are listed again.
    await userEvent.click(page.getByText('Show archived', { exact: true }))
    await expect.element(page.getByTestId('client-ACME')).toBeVisible()
    await expect.element(page.getByTestId('task-DEV')).toBeVisible()
    expect(page.getByTestId('task-GONE').query()).toBeNull()
  })

  it('ignores a second press while unarchiving, then focuses the new Archive button', async () => {
    projects = [{ id: 'p0', code: 'OLD', name: 'Old', billable_default: false, external_refs: {}, archived: true }]
    let release = () => {}
    unarchiveGate = new Promise((r) => (release = r))
    await userEvent.click(page.getByText('Show archived', { exact: true }))
    const button = page.getByRole('button', { name: 'Unarchive project Old' })
    await expect.element(button).toBeVisible()
    // Two presses before React re-renders: only one request.
    act(() => {
      ;(button.element() as HTMLElement).click()
      ;(button.element() as HTMLElement).click()
    })
    await expect.element(button).toBeDisabled()
    await expect.element(button).toHaveTextContent('Unarchiving…')
    release()
    await expect.element(page.getByRole('button', { name: 'Archive project Old' })).toBeVisible()
    await expect.poll(() => document.activeElement?.getAttribute('aria-label')).toBe('Archive project Old')
    expect(posted.map((x) => x.path)).toEqual(['/api/projects/p0/unarchive'])
    expect(toastQueue.visibleToasts.filter((t) => t.content.message === 'Unarchived project Old.')).toHaveLength(1)
  })

  it('does not offer an archived client in the project dialog, except as its current client', async () => {
    clients = [
      { id: 'c0', code: 'GONE', name: 'Gone', billable_default: false, external_refs: {}, archived: true },
      { id: 'c1', code: 'LIVE', name: 'Live', billable_default: false, external_refs: {}, archived: false },
    ]
    projects = [{ id: 'p0', client_id: 'c0', code: 'UNDER', name: 'Under', billable_default: false, external_refs: {}, archived: false }]
    await userEvent.click(page.getByText('Show archived', { exact: true }))
    await expect.element(page.getByTestId('client-GONE')).toBeVisible()
    const options = () => Array.from((page.getByLabelText('Client').element() as HTMLSelectElement).options).map((o) => o.text)

    await userEvent.click(page.getByRole('button', { name: 'Add project' }))
    expect(options()).toEqual(['No client', 'Live (LIVE)'])
    await userEvent.click(page.getByRole('button', { name: 'Cancel' }))

    await userEvent.click(page.getByRole('button', { name: 'Edit project Under' }))
    expect(options()).toEqual(['No client', 'Gone (GONE)', 'Live (LIVE)'])
  })

  it('points to Show archived when no active item is left', async () => {
    projects = [{ id: 'p0', code: 'OLD', name: 'Old', billable_default: false, external_refs: {}, archived: true }]
    await expect.element(page.getByTestId('catalog-empty')).toBeVisible()
    expect(page.getByTestId('catalog-empty').element().textContent).toContain('turn on Show archived')
  })

  it('shows the server problem when an unarchive conflicts', async () => {
    projects = [{ id: 'p0', code: 'OLD', name: 'Old', billable_default: false, external_refs: {}, archived: true }]
    unarchiveStatus = 409
    await userEvent.click(page.getByText('Show archived', { exact: true }))
    await userEvent.click(page.getByRole('button', { name: 'Unarchive project Old' }))
    await expect.poll(() => toastQueue.visibleToasts.map((t) => t.content.message)).toContain('a project with code "OLD" already exists for this client')
    await expect.element(page.getByRole('button', { name: 'Unarchive project Old' })).toBeVisible()
  })
})
