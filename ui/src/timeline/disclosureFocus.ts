type BlockVisibility = 'both' | 'horizontal' | undefined

type FocusTarget<Block> = { kind: 'block'; block: Block } | { kind: 'lane'; laneId: string } | { kind: 'root' }

/** Chooses a focus target around the disclosure's position before refresh, with the next lane winning ties. */
export function disclosureFocusTarget<Block>(
  laneId: string,
  previousLaneIds: readonly string[],
  lanes: readonly { id: string; blocks: readonly Block[] }[],
  visibilityOf: (block: Block) => BlockVisibility,
): FocusTarget<Block> {
  const blocksByLane = new Map(lanes.map(({ id, blocks }) => [id, blocks]))
  const start = previousLaneIds.indexOf(laneId)
  const lastDistance = Math.max(start, previousLaneIds.length - 1 - start)
  // Remember the horizontal fallback while looking for a block visible in both axes.
  let horizontalMatch: FocusTarget<Block> | undefined

  for (let distance = 0; distance <= lastDistance; distance++) {
    const indices = distance === 0 ? [start] : [start + distance, start - distance]
    for (const index of indices) {
      const blocks = blocksByLane.get(previousLaneIds[index])
      if (!blocks) continue
      for (const block of blocks) {
        const visibility = visibilityOf(block)
        if (visibility === 'both') return { kind: 'block', block }
        if (visibility === 'horizontal') horizontalMatch ??= { kind: 'block', block }
      }
    }
  }

  return horizontalMatch ?? (blocksByLane.has(laneId) ? { kind: 'lane', laneId } : { kind: 'root' })
}
