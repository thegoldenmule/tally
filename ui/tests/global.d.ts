// The mock backend's test hooks, as seen from Playwright's page.evaluate (src/mocks/browser.ts).
interface MockEntry {
  id: string
  start: string
  end: string
  project_id?: string
  version: number
  description: string
}

interface Window {
  __tallyMock?: {
    db: {
      getDay(date: string): { entries: MockEntry[]; proposals: { id: string; start: string; end: string }[]; status: string; entries_hash?: string }
      approve(date: string, entriesHash: string): unknown
      bumpVersion(id: string): boolean
      latencyMs: number
    }
  }
}
