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
import { ProjectsView } from './ProjectsView'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let clients: Client[] = []
let projects: Project[] = []
let tasks: Task[] = []
let posted: { path: string; body: Record<string, unknown> }[] = []
let seq = 0

const worker = setupWorker(
  http.get('/api/clients', () => HttpResponse.json(clients)),
  http.get('/api/projects', () => HttpResponse.json(projects)),
  http.get('/api/tasks', () => HttpResponse.json(tasks)),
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
    projects = projects.filter((p) => p.id !== params.id)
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
})
