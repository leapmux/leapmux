import { IDBFactory } from 'fake-indexeddb'
import { createEffect, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import { recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { raiseStackOverflowFor } from '~/test-support/markdownParseOverflow'
import { storageAccountId } from './browserStorage'
import { plainMarkdownProcessor } from './markdownProcessor'
import { collectRenderedMarkdownHtml, plainRenderedMarkdown } from './markdownSegments'
import { _resetArtifactStoreForTest, getArtifact, setArtifactOwner } from './renderArtifactStore'
import { _getMarkdownCacheSize, _resetMarkdownCache, markdownArtifactNs, requestMarkdownDocument } from './renderMarkdown'
import { _resetSyntaxStyleClassesForTest } from './syntaxStyleClass'
import { readInjectedSyntaxRules } from './syntaxStyleClass.testkit'
import { syntaxPairFor } from './syntaxThemes'
import { setSyntaxTheme } from './syntaxThemeStore'

// ---------------------------------------------------------------------------
// renderMarkdown with the real Markdown worker
//
// The stand-in Worker of the jsdom tests runs the real worker's handler (see
// ~/test-support/fakeWorker), so each body renders through the same pipeline as
// in the browser. A worker that the test answers by hand is in
// `renderMarkdown.heldWorker.test.ts`.
// ---------------------------------------------------------------------------

/** The rendered HTML of `text`, which is pending until the worker that renders it answers. */
async function renderedHtml(text: string): Promise<string | undefined> {
  expect(requestMarkdownDocument(text)).toBeUndefined()
  await settleWorkerReplies()
  const doc = requestMarkdownDocument(text)
  if (doc === undefined)
    return undefined
  return doc.kind === 'html'
    ? doc.html
    : collectRenderedMarkdownHtml(doc).join('\n')
}

describe('renderMarkdown shared token-style classes', () => {
  beforeEach(() => {
    _resetMarkdownCache()
    _resetSyntaxStyleClassesForTest()
  })

  it('renders fenced code with class-based token spans and injects the rules', async () => {
    const html = await renderedHtml('```js\nconst x = 1\n```') ?? ''
    // Token spans carry shared classes, never inline styles.
    expect(html).toContain('class="hl-')
    expect(html).not.toContain('<span style=')
    // Every class referenced by the HTML has an injected rule defining the
    // dual-theme variables.
    const classes = [
      ...html.matchAll(/class="(hl-[0-9a-z-]+)"/g),
    ].map(m => m[1])
    expect(classes.length).toBeGreaterThan(0)
    for (const className of new Set(classes))
      expect(readInjectedSyntaxRules()).toContain(`.${className}{`)
    expect(readInjectedSyntaxRules()).toContain('--hls-light')
    expect(readInjectedSyntaxRules()).toContain('--hls-dark')
  })
})

describe('renderMarkdown syntax theme invalidation', () => {
  beforeEach(() => {
    _resetMarkdownCache()
  })

  it('bumps the version so a consumer that reads only markdownVersion re-renders', async () => {
    // Every other mutation of these caches pairs the clear with a version bump.
    // The syntax-theme invalidator did not, and a chat row survived only because
    // its own cache namespace folds in `syntaxThemeGeneration()`. A consumer that
    // calls requestMarkdownDocument alone depends on the text and on `markdownVersion`
    // and nothing else, so it kept the abandoned theme's baked token colours
    // against a code surface already repainted for the new one.
    const text = '# heading'
    let runs = 0
    const dispose = createRoot((disposeRoot) => {
      createEffect(() => {
        requestMarkdownDocument(text)
        runs += 1
      })
      return disposeRoot
    })
    // The render lands first, which re-runs the consumer by itself.
    await settleWorkerReplies()
    expect(requestMarkdownDocument(text)).toEqual(plainRenderedMarkdown('<h1 data-md-anchor="heading">heading</h1>'))
    const before = runs
    expect(before).toBeGreaterThan(0)

    // Point the store at the OTHER pair, which runs the invalidators.
    const other = syntaxPairFor('nord')
    await setSyntaxTheme({
      pair: other,
      variant: { id: 'nord-light', polarity: 'light' },
    })
    // The bump is coalesced through a microtask.
    await new Promise(resolve => queueMicrotask(() => resolve(null)))
    await Promise.resolve()

    expect(runs).toBeGreaterThan(before)

    // Put the module state back for the rest of the file.
    await setSyntaxTheme({
      pair: syntaxPairFor(DEFAULT_THEME_ID),
      variant: { id: 'default-light', polarity: 'light' },
    })
    dispose()
    await settleWorkerReplies()
  })
})

describe('renderMarkdown cache and gfm', () => {
  beforeEach(() => {
    _resetMarkdownCache()
  })

  it('should render markdown with syntax highlighting', async () => {
    const html = await renderedHtml('```js\nconst x = 1\n```')
    expect(html).toContain('class="highlights')
    expect(html).toContain('const')
    // Tokenized: the keyword sits in a span of its own.
    expect(html).not.toContain('const x = 1')
  })

  it('should render plain text', async () => {
    const html = await renderedHtml('hello world')
    expect(html).toContain('hello world')
  })

  it('should render inline code', async () => {
    const html = await renderedHtml('use `const x = 1`')
    expect(html).toContain('<code>')
    expect(html).toContain('const x = 1')
  })

  it('should render code blocks with unknown languages without crashing', async () => {
    // Unknown language should fall back gracefully without syntax highlighting.
    const html = await renderedHtml('```unknownlang123\nfoo bar\n```')
    expect(html).toContain('foo bar')
  })

  it('should render GFM tables', async () => {
    const md = '| a | b |\n|---|---|\n| 1 | 2 |'
    const html = await renderedHtml(md)
    expect(html).toContain('<table>')
    expect(html).toContain('<td>')
  })

  it('should cache results', async () => {
    expect(_getMarkdownCacheSize()).toBe(0)
    const html1 = await renderedHtml('cached test')
    expect(_getMarkdownCacheSize()).toBe(1)
    const doc2 = requestMarkdownDocument('cached test')
    // Second call must hit the cache -- size stays at 1, not 2.
    expect(_getMarkdownCacheSize()).toBe(1)
    expect(doc2).toEqual(plainRenderedMarkdown(html1!))
  })

  it('returns an empty body as empty HTML without caching it', () => {
    expect(requestMarkdownDocument('')).toEqual(plainRenderedMarkdown(''))
    expect(_getMarkdownCacheSize()).toBe(0)
  })

  it('isolates cache keys across all four (artifactBlocks, sourceLines) combinations without prefix collision', async () => {
    const body = 'sfoo'
    expect(requestMarkdownDocument(body, undefined, { artifactBlocks: false, sourceLines: false })).toBeUndefined()
    expect(requestMarkdownDocument(body, undefined, { artifactBlocks: true, sourceLines: false })).toBeUndefined()
    expect(requestMarkdownDocument(body, undefined, { artifactBlocks: false, sourceLines: true })).toBeUndefined()
    expect(requestMarkdownDocument(body, undefined, { artifactBlocks: true, sourceLines: true })).toBeUndefined()
    await settleWorkerReplies()

    expect(_getMarkdownCacheSize()).toBe(4)
    const plain = requestMarkdownDocument(body, undefined, { artifactBlocks: false, sourceLines: false })
    const withLines = requestMarkdownDocument(body, undefined, { artifactBlocks: false, sourceLines: true })
    expect(plain?.kind === 'html'
      ? plain.html
      : '').toBe('<p>sfoo</p>')
    expect(withLines?.kind === 'html'
      ? withLines.html
      : '').toBe('<p data-md-line-start="1" data-md-line-end="1">sfoo</p>')
  })

  it('answers a body whose parse overflows the stack with its escaped source, parsing it once', async () => {
    // Every unified processor raises the RangeError of an overflow for this body.
    const text = '> overflowing <b>deep</b>'
    const processSync = raiseStackOverflowFor(plainMarkdownProcessor, text)
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const html = await renderedHtml(text)

      expect(html).toContain('data-markdown-source-fallback')
      expect(html).toContain('&#x3C;b>deep&#x3C;/b>')
      expect(html).not.toContain('<b>')
      // The plain processor shares the parser, so a second parse could only fail again.
      expect(processSync.mock.calls.filter(([value]) => value === text)).toHaveLength(1)
    }
    finally {
      processSync.mockRestore()
      warn.mockRestore()
    }
  })
})

describe('renderMarkdown rich document persistence', () => {
  beforeEach(async () => {
    _resetMarkdownCache()
    _resetSyntaxStyleClassesForTest()
    vi.stubGlobal('indexedDB', new IDBFactory())
    _resetArtifactStoreForTest()
    await setArtifactOwner(storageAccountId())
  })

  afterEach(() => {
    _resetArtifactStoreForTest()
    vi.unstubAllGlobals()
  })

  it('persists rich documents with syntax styles collected across mermaid sourceHtml and carousel slides, and warm-starts them', async () => {
    const text = [
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '````carousel',
      '```ts',
      'const slideOne: number = 1',
      '```',
      '<!-- slide -->',
      '```mermaid',
      'sequenceDiagram',
      '  Alice->>Bob: Hi',
      '```',
      '````',
    ].join('\n')

    expect(requestMarkdownDocument(text)).toBeUndefined()
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text)?.kind).toBe('rich')
    })
    const doc = requestMarkdownDocument(text)!
    expect(doc.kind).toBe('rich')
    const allHtml = collectRenderedMarkdownHtml(doc).join('\n')
    const usedClasses = new Set([
      ...allHtml.matchAll(/class="(hl-[0-9a-z-]+)"/g),
    ].map(m => m[1]!))
    expect(usedClasses.size).toBeGreaterThan(0)

    await vi.waitFor(async () => {
      const stored = await getArtifact(markdownArtifactNs()!, text) as { d: unknown, s: Record<string, string> } | undefined
      expect(stored?.d).toEqual(doc)
      for (const cls of usedClasses)
        expect(stored?.s[cls]).toBeTypeOf('string')
    })

    // Reload simulation: clear in-memory caches and syntax style sheet, then warm-start from IndexedDB.
    _resetMarkdownCache()
    _resetSyntaxStyleClassesForTest()
    const workerRequests = recordWorkerRequests('lib/markdownWorker.ts')
    expect(requestMarkdownDocument(text)).toBeUndefined()
    await vi.waitFor(() => {
      expect(requestMarkdownDocument(text)).toEqual(doc)
    })
    expect(workerRequests).toEqual([])
    const injected = readInjectedSyntaxRules()
    for (const cls of usedClasses)
      expect(injected).toContain(`.${cls}{`)
  })

  it('persists and warm-starts all four (artifactBlocks, sourceLines) combinations under isolated IndexedDB namespaces', async () => {
    const body = '# sfoo\n\n| A | B |\n| - | - |\n| 1 | 2 |'
    const combos: Array<{
      artifactBlocks: boolean
      sourceLines: boolean
      suffix: string | undefined
    }> = [
      { artifactBlocks: false, sourceLines: false, suffix: undefined },
      { artifactBlocks: true, sourceLines: false, suffix: 'reviewable-blocks-v3' },
      { artifactBlocks: false, sourceLines: true, suffix: 'source-lines' },
      { artifactBlocks: true, sourceLines: true, suffix: 'reviewable-blocks-v3:source-lines' },
    ]

    for (const combo of combos)
      expect(requestMarkdownDocument(body, undefined, combo)).toBeUndefined()
    await vi.waitFor(() => {
      for (const combo of combos)
        expect(requestMarkdownDocument(body, undefined, combo)).toBeDefined()
    })

    const expectedDocs = combos.map(combo => requestMarkdownDocument(body, undefined, combo)!)
    // Distinct shapes: sourceLines=true carries anchors, artifactBlocks=true splits out a table segment.
    expect(expectedDocs[0]!.kind).toBe('html')
    expect(expectedDocs[0]!.anchors).toBeUndefined()
    expect(expectedDocs[1]!.kind).toBe('rich')
    expect(expectedDocs[1]!.anchors).toBeUndefined()
    expect(expectedDocs[2]!.kind).toBe('html')
    expect(expectedDocs[2]!.anchors).toEqual({ sfoo: 1 })
    expect(expectedDocs[3]!.kind).toBe('rich')
    expect(expectedDocs[3]!.anchors).toEqual({ sfoo: 1 })

    await vi.waitFor(async () => {
      for (let i = 0; i < combos.length; i++) {
        const stored = await getArtifact(markdownArtifactNs(combos[i]!.suffix)!, body) as { d: unknown } | undefined
        expect(stored?.d).toEqual(expectedDocs[i])
      }
    })

    // Clear in-memory caches and warm-start each flag combination independently without calling the worker.
    _resetMarkdownCache()
    const workerRequests = recordWorkerRequests('lib/markdownWorker.ts')
    for (const combo of combos)
      expect(requestMarkdownDocument(body, undefined, combo)).toBeUndefined()
    await vi.waitFor(() => {
      for (let i = 0; i < combos.length; i++) {
        const combo = combos[i]!
        expect(requestMarkdownDocument(body, undefined, combo)).toEqual(expectedDocs[i])
      }
    })
    expect(workerRequests).toEqual([])
  })
})
