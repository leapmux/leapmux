import type { MarkdownBodyDocument } from './markdownRendering'
import type { MarkdownRenderContext } from './renderContext'
import type { RenderedMarkdown } from '~/lib/markdownSegments'
import { beforeEach, describe, expect, it } from 'vitest'
import { plainRenderedMarkdown, renderedMarkdownCharLength } from '~/lib/markdownSegments'
import { _resetMarkdownCache, getCachedMarkdownDocument, requestMarkdownDocument } from '~/lib/renderMarkdown'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { fillMarkdownRenderGate } from '~/test-support/markdownRenderGate'
import { markdownCacheNamespace, markdownDocumentForContext, MAX_ROW_CACHED_MARKDOWN_HTML_CHARS, rowCachedMarkdownDocument } from './markdownRendering'
import { createMessageRenderCacheStore, getCachedRenderValueForString, setCachedRenderValueForString } from './messageRenderCache'

function rowContext(rowKey: string, extra: Omit<MarkdownRenderContext, 'renderCache'> = {}): MarkdownRenderContext {
  return {
    renderCache: createMessageRenderCacheStore().forRow(rowKey),
    ...extra,
  }
}

/** A body that holds nothing for its text yet. */
const NOTHING: MarkdownBodyDocument = { displayed: undefined, rowCached: undefined }

/** The rendered document of `**x**`, as the Markdown worker renders it. */
const X_DOC = plainRenderedMarkdown('<p><strong>x</strong></p>')

/** Render `text` in the Markdown worker, so that the shared cache holds its document, and return that document. */
async function renderedInWorker(text: string): Promise<RenderedMarkdown | undefined> {
  requestMarkdownDocument(text)
  await settleWorkerReplies()
  return getCachedMarkdownDocument(text)
}

/** The text of each render that reaches the Markdown worker from now on. */
function recordRenderRequests(): () => string[] {
  const requests = recordWorkerRequests('lib/markdownWorker.ts')
  return () => requests.map(request => request.text)
}

/**
 * A body whose HTML is `extra` characters longer than the size limit of the row
 * cache: the worker renders a plain paragraph as `<p>`, the text, and `</p>`.
 */
function paragraphOfHtmlLength(extra: number): string {
  return 'x'.repeat(MAX_ROW_CACHED_MARKDOWN_HTML_CHARS + extra - '<p></p>'.length)
}

describe('rowCachedMarkdownDocument', () => {
  it('returns the document that the row holds under the current theme', () => {
    const context = rowContext('row:held')
    const doc = plainRenderedMarkdown('<p>row</p>')
    setCachedRenderValueForString(context, markdownCacheNamespace(), '**x**', doc)
    expect(rowCachedMarkdownDocument('**x**', context)).toEqual(doc)
  })

  it('returns undefined for a text that the row does not hold', () => {
    const context = rowContext('row:other')
    setCachedRenderValueForString(context, markdownCacheNamespace(), '**x**', plainRenderedMarkdown('<p>row</p>'))
    expect(rowCachedMarkdownDocument('**y**', context)).toBeUndefined()
  })

  it('ignores an entry stored under another namespace', () => {
    const context = rowContext('row:namespace')
    setCachedRenderValueForString(context, 'markdown-html:another-theme', '**x**', plainRenderedMarkdown('<p>old theme</p>'))
    expect(rowCachedMarkdownDocument('**x**', context)).toBeUndefined()
  })

  it('returns undefined with no render cache', () => {
    expect(rowCachedMarkdownDocument('**x**', undefined)).toBeUndefined()
    expect(rowCachedMarkdownDocument('**x**', {})).toBeUndefined()
  })
})

describe('markdownDocumentForContext', () => {
  beforeEach(() => {
    _resetMarkdownCache()
  })

  it('returns undefined while the worker renders a body that shows nothing yet', () => {
    const requested = recordRenderRequests()
    expect(markdownDocumentForContext('**x**', rowContext('row:pending'), NOTHING)).toBeUndefined()
    expect(requested()).toEqual(['**x**'])
  })

  it('requests the render in the hidden premeasure pass, where the row completes its Markdown', async () => {
    const requested = recordRenderRequests()
    const context = rowContext('row:premeasure', { premeasureMode: true })

    expect(markdownDocumentForContext('**x**', context, NOTHING)).toBeUndefined()
    expect(requested()).toEqual(['**x**'])
    await settleWorkerReplies()
    expect(markdownDocumentForContext('**x**', context, NOTHING)).toEqual(X_DOC)
  })

  it('passes the row offscreen thunk through as the dispatch priority', async () => {
    // The worker gate re-reads this thunk at dequeue time; the render path must hand
    // the SAME function through, not a snapshot of its value. The row is visible
    // when the body asks, and offscreen when the gate decides.
    const gate = fillMarkdownRenderGate()
    let offscreen = false
    markdownDocumentForContext('**x**', rowContext('row:priority', {
      rowOffscreen: () => offscreen,
    }), NOTHING)
    requestMarkdownDocument('A visible body.')
    offscreen = true

    expect(await gate.release()).toEqual(['A visible body.', '**x**'])
  })

  it('stores a completed render in the row cache', async () => {
    const context = rowContext('row:complete')
    markdownDocumentForContext('**x**', context, NOTHING)
    await settleWorkerReplies()

    expect(markdownDocumentForContext('**x**', context, NOTHING)).toEqual(X_DOC)

    expect(getCachedRenderValueForString(context, markdownCacheNamespace(), '**x**')).toEqual(X_DOC)
  })

  // The shared cache limits the characters that it holds, and the row cache keeps
  // a row's entries for as long as the row stays among the recent ones. A large
  // body in the row cache would outlive the shared cache's eviction and defeat its
  // limit, so only the shared cache holds it.
  it('keeps a render past the size limit out of the row cache, and still shows it', async () => {
    const context = rowContext('row:large')
    const text = paragraphOfHtmlLength(1)
    const large = await renderedInWorker(text)
    expect(large).toBeDefined()
    expect(renderedMarkdownCharLength(large!)).toBe(MAX_ROW_CACHED_MARKDOWN_HTML_CHARS + 1)

    expect(markdownDocumentForContext(text, context, NOTHING)).toEqual(large)
    expect(getCachedRenderValueForString(context, markdownCacheNamespace(), text)).toBeUndefined()
  })

  it('keeps a rich document past MAX_ROW_CACHED_MARKDOWN_HTML_CHARS out of the row cache', async () => {
    const context = rowContext('row:rich-large')
    const filler = 'x'.repeat(MAX_ROW_CACHED_MARKDOWN_HTML_CHARS)
    const text = `\`\`\`mermaid\nflowchart LR\n  A --> B\n\`\`\`\n\n${filler}`
    const large = await renderedInWorker(text)
    expect(large?.kind).toBe('rich')
    expect(renderedMarkdownCharLength(large!)).toBeGreaterThan(MAX_ROW_CACHED_MARKDOWN_HTML_CHARS)

    expect(markdownDocumentForContext(text, context, NOTHING)).toEqual(large)
    expect(getCachedRenderValueForString(context, markdownCacheNamespace(), text)).toBeUndefined()
  })

  it('stores a render of exactly the size limit in the row cache', async () => {
    const context = rowContext('row:at-limit')
    const text = paragraphOfHtmlLength(0)
    const atLimit = await renderedInWorker(text)
    expect(atLimit).toBeDefined()
    expect(renderedMarkdownCharLength(atLimit!)).toBe(MAX_ROW_CACHED_MARKDOWN_HTML_CHARS)

    markdownDocumentForContext(text, context, NOTHING)

    expect(getCachedRenderValueForString(context, markdownCacheNamespace(), text)).toEqual(atLimit)
  })

  it('caches nothing for a pending body', async () => {
    const hold = holdWorkerReplies('lib/markdownWorker.ts')
    const context = rowContext('row:nothing')
    markdownDocumentForContext('**x**', context, NOTHING)
    await settleWorkerReplies()

    expect(hold.pending()).toBe(1)
    expect(getCachedRenderValueForString(context, markdownCacheNamespace(), '**x**')).toBeUndefined()
  })

  it('serves the row cache without a request', () => {
    const requested = recordRenderRequests()
    const rowDoc = plainRenderedMarkdown('<p>row</p>')
    expect(markdownDocumentForContext('**x**', rowContext('row:cached'), {
      displayed: undefined,
      rowCached: rowDoc,
    })).toEqual(rowDoc)
    expect(requested()).toEqual([])
  })

  it('serves the row cache in place of the old-theme document that the body displays', () => {
    const requested = recordRenderRequests()
    const rowDoc = plainRenderedMarkdown('<p>row</p>')
    expect(markdownDocumentForContext('**x**', rowContext('row:cached-theme'), {
      displayed: plainRenderedMarkdown('<p>old theme</p>'),
      rowCached: rowDoc,
    })).toEqual(rowDoc)
    expect(requested()).toEqual([])
  })

  it('serves the shared cache into the row cache without a request', async () => {
    const context = rowContext('row:shared')
    await renderedInWorker('**x**')
    const requested = recordRenderRequests()

    expect(markdownDocumentForContext('**x**', context, NOTHING)).toEqual(X_DOC)
    expect(getCachedRenderValueForString(context, markdownCacheNamespace(), '**x**')).toEqual(X_DOC)
    expect(requested()).toEqual([])
  })

  it.each([
    [
      'text is selected',
      {
        textSelectionActive: () => true,
      },
    ],
    [
      'the view scrolls',
      {
        syntaxHighlightingPaused: () => true,
      },
    ],
  ] as const)('keeps the displayed document while %s, even when a newer render exists', async (_label, flags) => {
    await renderedInWorker('**x**')
    const requested = recordRenderRequests()
    const displayed = plainRenderedMarkdown('<p>displayed</p>')

    expect(markdownDocumentForContext('**x**', rowContext('row:stable', flags), {
      displayed,
      rowCached: plainRenderedMarkdown('<p>row</p>'),
    })).toEqual(displayed)
    expect(requested()).toEqual([])
  })

  it.each([
    [
      'text is selected',
      {
        textSelectionActive: () => true,
      },
    ],
    [
      'the view scrolls',
      {
        syntaxHighlightingPaused: () => true,
      },
    ],
  ] as const)('still requests a body that shows nothing yet while %s', async (_label, flags) => {
    const requested = recordRenderRequests()
    const context = rowContext('row:first', flags)

    expect(markdownDocumentForContext('**x**', context, NOTHING)).toBeUndefined()
    expect(requested()).toEqual(['**x**'])
    await settleWorkerReplies()
    expect(markdownDocumentForContext('**x**', context, NOTHING)).toEqual(X_DOC)
  })

  it('keeps the old-theme document while the new theme renders, instead of turning pending', () => {
    // A theme change empties the caches and moves the namespace, so the body has
    // no current-theme document. What it displays stays until the new render lands.
    const requested = recordRenderRequests()
    const oldTheme = plainRenderedMarkdown('<p>old theme</p>')
    expect(markdownDocumentForContext('**x**', rowContext('row:theme'), {
      displayed: oldTheme,
      rowCached: undefined,
    })).toEqual(oldTheme)
    expect(requested()).toEqual(['**x**'])
  })

  it('switches to the new render as soon as it lands', async () => {
    const context = rowContext('row:theme-landed')
    const oldTheme = plainRenderedMarkdown('<p>old theme</p>')
    const body: MarkdownBodyDocument = { displayed: oldTheme, rowCached: undefined }
    expect(markdownDocumentForContext('**x**', context, body)).toEqual(oldTheme)
    await settleWorkerReplies()

    expect(markdownDocumentForContext('**x**', context, body)).toEqual(X_DOC)
  })

  it('returns undefined with no render context and no render', () => {
    const requested = recordRenderRequests()
    expect(markdownDocumentForContext('**x**', undefined, NOTHING)).toBeUndefined()
    expect(requested()).toEqual(['**x**'])
  })

  it('serves the newer render once the pause clears', async () => {
    let paused = true
    const context = rowContext('row:pause', {
      syntaxHighlightingPaused: () => paused,
    })
    await renderedInWorker('**x**')
    const displayed = plainRenderedMarkdown('<p>displayed</p>')
    const body: MarkdownBodyDocument = { displayed, rowCached: undefined }

    expect(markdownDocumentForContext('**x**', context, body)).toEqual(displayed)
    paused = false
    expect(markdownDocumentForContext('**x**', context, body)).toEqual(X_DOC)
  })
})

describe('markdownCacheNamespace', () => {
  it('returns distinct namespaces across (artifactBlocks, sourceLines) while preserving zero-arg callers', () => {
    const base = markdownCacheNamespace()
    expect(markdownCacheNamespace({ artifactBlocks: false, sourceLines: false })).toBe(base)
    expect(markdownCacheNamespace({ artifactBlocks: true })).toBe(`${base}-reviewable`)
    expect(markdownCacheNamespace({ sourceLines: true })).toBe(`${base}-source-lines`)
    expect(markdownCacheNamespace({ artifactBlocks: true, sourceLines: true })).toBe(`${base}-reviewable-source-lines`)
  })
})
