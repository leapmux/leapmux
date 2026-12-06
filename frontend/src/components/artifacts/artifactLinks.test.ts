import { afterEach, describe, expect, it, vi } from 'vitest'
import { arrayBufferToBase64 } from '~/lib/base64'
import { KEY_ARTIFACT_CONTINUATION, sessionStorageClearForTests, sessionStorageHas } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { artifactLinkAddress, artifactLinkHash, clearArtifactContinuation, parseArtifactLinkHash, saveArtifactContinuation, takeArtifactContinuation } from './artifactLinks'

const link = {
  workspaceId: 'workspace-a',
  workerId: 'worker-a',
  artifactId: 'artifact-a',
  revisionId: 'revision-a',
  sourceKind: 'message',
  sourceId: 'resumed-agent:142',
} as const
const origin = 'https://hub.example'
const allow = async () => true

function rawHash(json: string): string {
  return `#artifact=${arrayBufferToBase64(json).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/u, '')}`
}

afterEach(() => {
  sessionStorageClearForTests()
  vi.useRealTimers()
})

describe('artifactLinkHash', () => {
  it('round-trips the exact origin of a resumed transcript', () => {
    expect(parseArtifactLinkHash(artifactLinkHash(link))).toEqual(link)
    expect(artifactLinkAddress(link).source?.reference).toEqual({ case: 'messageId', value: 'resumed-agent:142' })
  })

  it('round-trips a library-sourced artifact link and rejects non-empty library sourceId', () => {
    const libraryLink = {
      workspaceId: 'workspace-a',
      workerId: 'worker-a',
      artifactId: 'artifact-a',
      revisionId: 'revision-a',
      sourceKind: 'library',
      sourceId: '',
    } as const
    expect(parseArtifactLinkHash(artifactLinkHash(libraryLink))).toEqual(libraryLink)
    expect(artifactLinkAddress(libraryLink).source?.reference).toEqual({ case: 'library', value: true })
    expect(parseArtifactLinkHash(rawHash('[1,"ws","w","a","r","library","unexpected"]'))).toBeUndefined()
  })

  it('rejects malformed references and unrelated fragments', () => {
    expect(parseArtifactLinkHash('#not-artifact')).toBeUndefined()
    expect(parseArtifactLinkHash('#artifact=**')).toBeUndefined()
    expect(parseArtifactLinkHash(`#artifact=${'A'.repeat(1900)}`)).toBeUndefined()
    expect(parseArtifactLinkHash(rawHash('[1,"../../other","w","a","r","tab","t"]'))).toBeUndefined()
    expect(parseArtifactLinkHash(rawHash('[1,"ws","w","a","r","tab","agent:2"]'))).toBeUndefined()
    expect(parseArtifactLinkHash(rawHash('[1,"ws","w","a","r","file","f"]'))).toBeUndefined()
    expect(parseArtifactLinkHash(rawHash('[1,"ws","w","a","r","message","m","injected"]'))).toBeUndefined()
  })
})

describe('takeArtifactContinuation', () => {
  it('keeps a signed-out link private and consumes it once after authorization', async () => {
    saveArtifactContinuation(artifactLinkHash(link), origin)
    const decision = deferred<boolean>()
    const open = vi.fn(allow)
    const first = takeArtifactContinuation(origin, () => decision.promise, open)
    const second = takeArtifactContinuation(origin, () => decision.promise, open)
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(true)
    expect(open).not.toHaveBeenCalled()
    decision.resolve(true)
    expect(await first).toEqual(link)
    await expect(second).resolves.toBeUndefined()
    expect(open).toHaveBeenCalledExactlyOnceWith(link)
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(false)
  })

  it('retains the exact continuation when authorization or placement temporarily fails', async () => {
    saveArtifactContinuation(artifactLinkHash(link), origin)
    await expect(takeArtifactContinuation(origin, allow, async () => false)).rejects.toThrow('The artifact link is unavailable.')
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(true)
    await expect(takeArtifactContinuation(origin, allow, allow)).resolves.toEqual(link)
  })

  it('retains the exact continuation until a temporarily unavailable Worker answers', async () => {
    saveArtifactContinuation(artifactLinkHash(link), origin)
    const authorize = vi.fn()
      .mockRejectedValueOnce(new Error('The Worker is unavailable.'))
      .mockResolvedValueOnce(true)

    await expect(takeArtifactContinuation(origin, authorize, allow)).rejects.toThrow('The Worker is unavailable.')
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(true)
    await expect(takeArtifactContinuation(origin, authorize, allow)).resolves.toEqual(link)
    expect(authorize).toHaveBeenNthCalledWith(1, link)
    expect(authorize).toHaveBeenNthCalledWith(2, link)
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(false)
  })

  it('does not return a link for another Hub or after ten minutes', async () => {
    vi.useFakeTimers()
    const authorize = vi.fn(allow)
    saveArtifactContinuation(artifactLinkHash(link), origin)
    await expect(takeArtifactContinuation('https://other.example', authorize, allow)).resolves.toBeUndefined()
    saveArtifactContinuation(artifactLinkHash(link), origin)
    vi.advanceTimersByTime(10 * 60 * 1000 + 1)
    await expect(takeArtifactContinuation(origin, authorize, allow)).resolves.toBeUndefined()
    expect(authorize).not.toHaveBeenCalled()
  })

  it('does not open a continuation that expires while authorization is pending', async () => {
    vi.useFakeTimers()
    saveArtifactContinuation(artifactLinkHash(link), origin)
    vi.advanceTimersByTime(9 * 60 * 1000)
    const decision = deferred<boolean>()
    const open = vi.fn(allow)
    const pending = takeArtifactContinuation(origin, () => decision.promise, open)
    vi.advanceTimersByTime(60 * 1000)
    decision.resolve(true)
    await expect(pending).resolves.toBeUndefined()
    expect(open).not.toHaveBeenCalled()
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(false)
  })

  it('does not open after a different occurrence of the same continuation replaces it', async () => {
    saveArtifactContinuation(artifactLinkHash(link), origin)
    const decision = deferred<boolean>()
    const open = vi.fn(allow)
    const pending = takeArtifactContinuation(origin, () => decision.promise, open)
    saveArtifactContinuation(artifactLinkHash(link), origin)
    decision.resolve(true)
    await expect(pending).resolves.toBeUndefined()
    expect(open).not.toHaveBeenCalled()
    expect(sessionStorageHas(KEY_ARTIFACT_CONTINUATION)).toBe(true)
  })

  it('does not return a late authorization after an intentional sign-out', async () => {
    saveArtifactContinuation(artifactLinkHash(link), origin)
    const decision = deferred<boolean>()
    const open = vi.fn(allow)
    const pending = takeArtifactContinuation(origin, () => decision.promise, open)
    clearArtifactContinuation()
    decision.resolve(true)
    await expect(pending).resolves.toBeUndefined()
    expect(open).not.toHaveBeenCalled()
  })
})
