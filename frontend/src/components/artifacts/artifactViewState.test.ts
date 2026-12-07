import { describe, expect, it } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { peekInlinePreviewHeight, rememberInlinePreviewHeight } from './artifactViewState'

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
