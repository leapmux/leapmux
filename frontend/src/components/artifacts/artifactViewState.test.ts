import { describe, expect, it } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import {
  artifactFamilyViewState,
  artifactViewState,
  peekArtifactFamilyViewState,
  peekArtifactViewState,
  peekInlinePreviewHeight,
  rememberInlinePreviewHeight,
} from './artifactViewState'

describe('artifactFamilyViewState', () => {
  it('shares scroll, PDF, and raster zoom state per artifact family and clears on account change', () => {
    setStorageAccountForTests('acct-family-a')
    expect(peekArtifactFamilyViewState('', 'art-1')).toBeUndefined()
    expect(peekArtifactFamilyViewState('worker-1', '')).toBeUndefined()
    expect(peekArtifactFamilyViewState('worker-1', 'art-1')).toBeUndefined()

    const first = artifactFamilyViewState('worker-1', 'art-1')
    first.scroll.preview = {
      outer: { top: 420, left: 10 },
      table: { top: 125, left: 6 },
    }
    first.setState('compareZoom', 1.25)
    first.previewPan.point = { x: 16, y: 10 }
    first.comparePan.point = { x: -32, y: 9 }
    first.pdf.pageNumber = 3
    first.setState('rasterZoom', 1.5)

    const same = peekArtifactFamilyViewState('worker-1', 'art-1')
    expect(same).toBe(first)
    expect(same?.scroll.preview).toEqual({
      outer: { top: 420, left: 10 },
      table: { top: 125, left: 6 },
    })
    expect(same?.state.compareZoom).toBe(1.25)
    expect(same?.comparePan.point).toEqual({ x: -32, y: 9 })
    expect(same?.previewPan.point).toEqual({ x: 16, y: 10 })
    expect(same?.pdf.pageNumber).toBe(3)
    expect(same?.state.rasterZoom).toBe(1.5)
    expect(peekArtifactFamilyViewState('worker-1', 'art-2')).toBeUndefined()
    const otherWorker = artifactFamilyViewState('worker-2', 'art-1')
    expect(otherWorker.scroll.preview).toBeUndefined()
    expect(otherWorker.state.compareZoom).toBe('fit')
    expect(otherWorker.state.rasterZoom).toBe('fit')
    otherWorker.scroll.preview = {
      outer: { top: 0, left: 0 },
    }
    expect(first.scroll.preview?.table).toEqual({ top: 125, left: 6 })

    setStorageAccountForTests('acct-family-b')
    expect(peekArtifactFamilyViewState('worker-1', 'art-1')).toBeUndefined()
  })
})

describe('artifactViewState', () => {
  it('retains revision previewPan state and clears it on account change', () => {
    setStorageAccountForTests('acct-rev-a')
    const first = artifactViewState('worker-1', 'rev-1')
    first.previewPan.point = { x: -40, y: 25 }

    expect(peekArtifactViewState('worker-1', 'rev-1')?.previewPan.point).toEqual({ x: -40, y: 25 })
    expect(artifactViewState('worker-1', 'rev-2').previewPan.point).toBeUndefined()

    setStorageAccountForTests('acct-rev-b')
    expect(peekArtifactViewState('worker-1', 'rev-1')).toBeUndefined()
  })
})

describe('peekInlinePreviewHeight', () => {
  it('stores and reads heights separated by rounded container width', () => {
    setStorageAccountForTests('acct-view-state-width')
    rememberInlinePreviewHeight('worker-1', 'rev-1', 240, 640.4)
    rememberInlinePreviewHeight('worker-1', 'rev-1', 310, 320.2)

    expect(peekInlinePreviewHeight('worker-1', 'rev-1', 640)).toBe(240)
    expect(peekInlinePreviewHeight('worker-1', 'rev-1', 320)).toBe(310)
    expect(peekInlinePreviewHeight('worker-1', 'rev-1', 800)).toBeUndefined()
  })

  it('ignores empty identifiers and non-positive or non-finite heights', () => {
    setStorageAccountForTests('acct-view-state-bounds')
    rememberInlinePreviewHeight('', 'rev-1', 200, 500)
    rememberInlinePreviewHeight('worker-1', '', 200, 500)
    rememberInlinePreviewHeight('worker-1', 'rev-zero', 0, 500)
    rememberInlinePreviewHeight('worker-1', 'rev-neg', -10, 500)
    rememberInlinePreviewHeight('worker-1', 'rev-nan', Number.NaN, 500)
    rememberInlinePreviewHeight('worker-1', 'rev-inf', Number.POSITIVE_INFINITY, 500)

    expect(peekInlinePreviewHeight('', 'rev-1', 500)).toBeUndefined()
    expect(peekInlinePreviewHeight('worker-1', '', 500)).toBeUndefined()
    expect(peekInlinePreviewHeight('worker-1', 'rev-zero', 500)).toBeUndefined()
    expect(peekInlinePreviewHeight('worker-1', 'rev-neg', 500)).toBeUndefined()
    expect(peekInlinePreviewHeight('worker-1', 'rev-nan', 500)).toBeUndefined()
    expect(peekInlinePreviewHeight('worker-1', 'rev-inf', 500)).toBeUndefined()
  })

  it('clears cached inline heights when the storage account changes', () => {
    setStorageAccountForTests('acct-view-state-a')
    rememberInlinePreviewHeight('worker-1', 'rev-1', 180, 600)
    expect(peekInlinePreviewHeight('worker-1', 'rev-1', 600)).toBe(180)

    setStorageAccountForTests('acct-view-state-b')
    expect(peekInlinePreviewHeight('worker-1', 'rev-1', 600)).toBeUndefined()
  })
})
