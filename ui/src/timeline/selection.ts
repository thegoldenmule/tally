// Selection reducer for timeline blocks (shift-click, marquee, keyboard Space).

/** Selected block ids in selection order; `anchor` is the last single-selected block. */
export interface SelectionState {
  selected: string[]
  anchor?: string
}

/** Selection actions. */
export type SelectionAction =
  | { type: 'set'; ids: string[] }
  | { type: 'toggle'; id: string }
  | { type: 'add'; ids: string[] }
  | { type: 'clear' }
  | { type: 'prune'; valid: ReadonlySet<string>; resolve?: (id: string) => string }
  | { type: 'replace'; from: string; to: string }

/** The empty selection. */
export const emptySelection: SelectionState = { selected: [] }

/** Applies a selection action. */
export function selectionReducer(s: SelectionState, a: SelectionAction): SelectionState {
  switch (a.type) {
    case 'set':
      return { selected: unique(a.ids), anchor: a.ids[a.ids.length - 1] }
    case 'toggle':
      return s.selected.includes(a.id)
        ? { selected: s.selected.filter((x) => x !== a.id), anchor: s.anchor === a.id ? undefined : s.anchor }
        : { selected: [...s.selected, a.id], anchor: a.id }
    case 'add':
      return { selected: unique([...s.selected, ...a.ids]), anchor: a.ids[a.ids.length - 1] ?? s.anchor }
    case 'clear':
      return emptySelection
    case 'prune': {
      // An id that is gone may live on under another id (`resolve`: a temporary id confirmed).
      const keep = (x: string) => (a.valid.has(x) ? x : a.resolve && a.valid.has(a.resolve(x)) ? a.resolve(x) : undefined)
      const selected = unique(s.selected.flatMap((x) => keep(x) ?? []))
      if (selected.length === s.selected.length && selected.every((x, i) => x === s.selected[i])) return s
      return { selected, anchor: s.anchor ? keep(s.anchor) : undefined }
    }
    case 'replace':
      if (!s.selected.includes(a.from)) return s
      return { selected: s.selected.map((x) => (x === a.from ? a.to : x)), anchor: s.anchor === a.from ? a.to : s.anchor }
  }
}

function unique(ids: string[]): string[] {
  return [...new Set(ids)]
}

/** The selected ids with a given prefix (e.g. `entry:`), prefix stripped. */
export function selectedOf(s: SelectionState, prefix: string): string[] {
  return s.selected.filter((x) => x.startsWith(prefix)).map((x) => x.slice(prefix.length))
}
