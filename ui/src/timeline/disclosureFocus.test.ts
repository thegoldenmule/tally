import { describe, expect, it } from 'vitest'
import { disclosureFocusTarget } from './disclosureFocus'

interface Block {
  id: string
  visibility?: 'both' | 'horizontal'
}

const previousLaneIds = ['far-before', 'before', 'original', 'after', 'far-after']
const lane = (id: string, ...blocks: Block[]) => ({ id, blocks })
const visible = (id: string): Block => ({ id, visibility: 'both' })
const clipped = (id: string): Block => ({ id, visibility: 'horizontal' })
const choose = (...lanes: ReturnType<typeof lane>[]) =>
  disclosureFocusTarget('original', previousLaneIds, lanes, (block) => block.visibility)

describe('disclosureFocusTarget', () => {
  it('starts in the original lane', () => {
    const block = visible('original block')
    expect(choose(lane('after', visible('next block')), lane('original', block))).toEqual({ kind: 'block', block })
  })

  it('checks the previous lane before a farther next lane when the original and next lanes are empty', () => {
    const block = visible('previous block')
    expect(choose(lane('original'), lane('far-after', visible('farther block')), lane('before', block), lane('after')))
      .toEqual({ kind: 'block', block })
  })

  it('uses the former position and prefers the next lane on a tie when the original lane was removed', () => {
    const block = visible('next block')
    expect(choose(lane('before', visible('previous block')), lane('after', block))).toEqual({ kind: 'block', block })
  })

  it('continues outward past empty and removed lanes', () => {
    const block = visible('farther previous block')
    expect(choose(lane('after'), lane('original'), lane('far-before', block))).toEqual({ kind: 'block', block })
  })

  it('prefers visibility in both axes across lanes and within a lane', () => {
    const block = visible('visible block')
    expect(choose(lane('original', clipped('original block')), lane('after', clipped('first next block'), block)))
      .toEqual({ kind: 'block', block })
  })

  it('uses the same lane order for blocks visible only horizontally', () => {
    const block = clipped('next block')
    expect(choose(lane('before', clipped('previous block')), lane('original', { id: 'offscreen block' }), lane('after', block)))
      .toEqual({ kind: 'block', block })
  })

  it('falls back to the original lane when no block is visible', () => {
    expect(choose(lane('original'), lane('after'))).toEqual({ kind: 'lane', laneId: 'original' })
    expect(choose(lane('original', { id: 'offscreen block' }))).toEqual({ kind: 'lane', laneId: 'original' })
  })

  it('falls back to the timeline root when the original lane is gone and surviving lanes are empty', () => {
    expect(choose(lane('after'), lane('new', visible('new block')))).toEqual({ kind: 'root' })
  })
})
