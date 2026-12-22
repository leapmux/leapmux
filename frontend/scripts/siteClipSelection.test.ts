import { describe, expect, it } from 'vitest'
import { CLIP_KEYS, selectedClipKeys } from './siteClipSelection'

describe('selectedClipKeys', () => {
  it('records every clip for an absent or empty filter', () => {
    expect(selectedClipKeys(undefined)).toEqual([...CLIP_KEYS])
    expect(selectedClipKeys('')).toEqual([...CLIP_KEYS])
    expect(selectedClipKeys(' , ')).toEqual([...CLIP_KEYS])
  })

  it('records the listed clips in the order of a full run, once each', () => {
    expect(selectedClipKeys('queue, Parallel,queue')).toEqual(['parallel', 'queue'])
  })

  // A mistyped key used to record nothing, and the run still reported success.
  it('fails for an unknown key, and states the known ones', () => {
    expect(() => selectedClipKeys('parallel,worker')).toThrow('DOCS_CLIPS_FILTER lists the unknown clips worker. The clips are fleet, parallel, tiling, workers, queue, navigation, browser, usage.')
  })
})
