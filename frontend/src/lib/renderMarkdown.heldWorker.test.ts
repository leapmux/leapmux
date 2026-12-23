import type { RenderedMarkdown } from './markdownSegments'
import type { MarkdownRenderRequest } from './markdownWorker'
import type { CapturingWorker } from '~/test-support/fakeWorker'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { installCapturingWorkers } from '~/test-support/fakeWorker'
import { storageAccountId } from './browserStorage'
import { plainRenderedMarkdown } from './markdownSegments'
import { _resetArtifactStoreForTest, getArtifact, putArtifact, setArtifactOwner } from './renderArtifactStore'
import { _resetMarkdownCache, markdownArtifactNs, requestMarkdownDocument } from './renderMarkdown'
import { _resetSyntaxStyleClassesForTest } from './syntaxStyleClass'
import { readInjectedSyntaxRules } from './syntaxStyleClass.testkit'

// ---------------------------------------------------------------------------
// renderMarkdown with a Markdown worker that the test answers by hand
//
// Each test replaces the answering stand-in Worker with one that records each
// render, so that the test can state the reply: a dictionary of token styles,
// or one that lacks a declaration.
// ---------------------------------------------------------------------------

/**
 * The workers that each test's stub recorded. The client keeps the first worker
 * that it spawns for the whole file, so a test can post to a worker that the
 * stub of an earlier test recorded.
 */
const spawnedByTest: CapturingWorker<MarkdownRenderRequest>[][] = []

function dispatchesFor(text: string): Array<{ worker: CapturingWorker<MarkdownRenderRequest>, id: number }> {
  return spawnedByTest.flat().flatMap(worker => worker.messages
    .filter(m => m.text === text)
    .map(m => ({ worker, id: m.id })))
}

/** Answer the one worker dispatch of `text` with `reply`. */
async function replyTo(text: string, reply: { document: RenderedMarkdown, styles: Record<string, string> }): Promise<void> {
  await vi.waitFor(() => expect(dispatchesFor(text)).toHaveLength(1))
  const dispatch = dispatchesFor(text)[0]
  if (dispatch === undefined)
    throw new Error('expected a worker dispatch')
  dispatch.worker.reply({ id: dispatch.id, retryable: false, ...reply })
}

describe('renderMarkdown shared token-style classes', () => {
  beforeEach(async () => {
    _resetMarkdownCache()
    _resetSyntaxStyleClassesForTest()
    spawnedByTest.push(installCapturingWorkers<MarkdownRenderRequest>())
    vi.stubGlobal('indexedDB', new IDBFactory())
    await setArtifactOwner(storageAccountId())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    _resetArtifactStoreForTest()
  })

  it('serves a persisted {document, styles} render artifact and injects its rules without dispatching the worker', async () => {
    const text = 'persisted warm start body'
    const doc = plainRenderedMarkdown('<p data-persisted="">persisted warm start body</p>')
    await putArtifact(markdownArtifactNs()!, text, {
      d: doc,
      s: { 'hl-00000000-1s': '--hls-light:#123;--hls-dark:#456' },
    })

    // The first call has nothing to show: it starts the async warm-start and
    // reports the body pending. It never parses the body on this thread.
    expect(requestMarkdownDocument(text)).toBeUndefined()

    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text)).toEqual(doc)
    })
    // The dictionary's rules were injected before the document could render.
    expect(readInjectedSyntaxRules()).toContain('.hl-00000000-1s{--hls-light:#123;--hls-dark:#456}')
    // The warm-start never dispatched this text to a worker.
    expect(dispatchesFor(text)).toHaveLength(0)
  })

  it('derives reviewable Markdown again when its persisted parse may omit later blocks', async () => {
    const text = 'Reviewable timing samples'
    const previous = plainRenderedMarkdown('<p>Parse with the earlier block limit</p>')
    await putArtifact(markdownArtifactNs('reviewable-blocks-v2')!, text, { d: previous, s: {} })

    expect(requestMarkdownDocument(text, undefined, { artifactBlocks: true })).toBeUndefined()
    const fresh = plainRenderedMarkdown('<p>Parse from the current worker</p>')
    await replyTo(text, { document: fresh, styles: {} })
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text, undefined, { artifactBlocks: true })).toEqual(fresh)
    })
  })

  it('rejects a legacy plain-string or v4 {h, s} or malformed {d} artifact and falls through to the worker', async () => {
    const legacyPlain = 'legacy artifact body'
    await putArtifact(markdownArtifactNs()!, legacyPlain, '<p>legacy</p>')
    requestMarkdownDocument(legacyPlain)
    await replyTo(legacyPlain, {
      document: plainRenderedMarkdown('<p>legacy fallback</p>'),
      styles: {},
    })
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(legacyPlain)).toEqual(plainRenderedMarkdown('<p>legacy fallback</p>'))
    })

    const v4Body = 'v4 h-s artifact body'
    await putArtifact(markdownArtifactNs()!, v4Body, { h: '<p>v4</p>', s: {} })
    requestMarkdownDocument(v4Body)
    await replyTo(v4Body, {
      document: plainRenderedMarkdown('<p>v4 fallback</p>'),
      styles: {},
    })
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(v4Body)).toEqual(plainRenderedMarkdown('<p>v4 fallback</p>'))
    })

    const malformedD = 'malformed d artifact body'
    await putArtifact(markdownArtifactNs()!, malformedD, {
      d: {
        kind: 'rich',
        segments: [
          { kind: 'bogus' },
        ],
      },
      s: {},
    })
    requestMarkdownDocument(malformedD)
    await replyTo(malformedD, {
      document: plainRenderedMarkdown('<p>malformed fallback</p>'),
      styles: {},
    })
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(malformedD)).toEqual(plainRenderedMarkdown('<p>malformed fallback</p>'))
    })
  })

  it('rejects an oversized persisted document render artifact and falls through to the worker', async () => {
    const text = 'oversized artifact body'
    await putArtifact(markdownArtifactNs()!, text, {
      d: plainRenderedMarkdown(`<p>${'x'.repeat(512 * 1024)}</p>`),
      s: {},
    })

    requestMarkdownDocument(text)

    await replyTo(text, {
      document: plainRenderedMarkdown('<p>oversized fallback</p>'),
      styles: {},
    })
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text)).toEqual(plainRenderedMarkdown('<p>oversized fallback</p>'))
    })
  })

  it('injects a worker result\'s style dictionary and persists {document, styles}', async () => {
    const text = 'worker highlighted body'
    const doc = plainRenderedMarkdown('<pre class="highlights"><code><span class="hl-00000001-13">x</span></code></pre>')

    requestMarkdownDocument(text)
    await replyTo(text, {
      document: doc,
      styles: { 'hl-00000001-13': '--hls-light:#aaa' },
    })

    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text)).toEqual(doc)
    })
    // The worker has no document; the main thread injected the shipped rules.
    expect(readInjectedSyntaxRules()).toContain('.hl-00000001-13{--hls-light:#aaa}')
    // Persisted for the next session's warm start, dictionary included.
    await vi.waitFor(async () => {
      await expect(getArtifact(markdownArtifactNs()!, text)).resolves.toEqual({
        d: doc,
        s: { 'hl-00000001-13': '--hls-light:#aaa' },
      })
    })
  })

  // The worker sends each declaration once, with the first render that uses it. A
  // later render's persisted copy must still carry it: after a reload, the later
  // body can show first, and nothing else then injects the rule.
  it('persists the declarations of every class a render uses, also those an earlier reply shipped', async () => {
    const first = 'first body with a shared token style'
    const second = 'second body with a shared token style'
    const doc = plainRenderedMarkdown('<pre class="highlights"><code><span class="hl-0000000a-13">x</span></code></pre>')

    requestMarkdownDocument(first)
    requestMarkdownDocument(second)
    await replyTo(first, {
      document: doc,
      styles: { 'hl-0000000a-13': '--hls-light:#aaa' },
    })
    await replyTo(second, { document: doc, styles: {} })

    await vi.waitFor(async () => {
      await expect(getArtifact(markdownArtifactNs()!, second)).resolves.toEqual({
        d: doc,
        s: { 'hl-0000000a-13': '--hls-light:#aaa' },
      })
    })
  })

  it('persists no render that uses a class whose declaration this thread does not know', async () => {
    const text = 'body with an unknown token style'
    const doc = plainRenderedMarkdown('<pre class="highlights"><code><span class="hl-0000000b-13">x</span></code></pre>')

    requestMarkdownDocument(text)
    await replyTo(text, { document: doc, styles: {} })

    // The render shows; only its persisted copy is withheld, because a reload could
    // not colour its tokens.
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text)).toEqual(doc)
    })
    await expect(getArtifact(markdownArtifactNs()!, text)).resolves.toBeUndefined()
  })
})
