import type { MarkdownRenderRequest, MarkdownRenderResponse } from './markdownWorker'
import type { SyntaxThemePair } from './syntaxThemes'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { raiseStackOverflowFor } from '~/test-support/markdownParseOverflow'
import { expectHtmlDoc } from '~/test-support/markdownTestHelpers'
import { MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE } from './markdownSourceFallback'
import { syntaxPairFor } from './syntaxThemes'
import { syntaxThemePair } from './syntaxThemeState'

const require = createRequire(import.meta.url)
const WASM_BYTES = readFileSync(require.resolve('@pierre/highlights/highlights.wasm'))

// A body whose processing raises the RangeError of a stack overflow (see the test).
const OVERFLOWING_SOURCE = '> overflowing <b>deep</b>'

/** A theme load that reports its start and then waits until the test releases it. */
interface HeldThemeLoad {
  started: () => void
  released: Promise<void>
}

const workerTestState = vi.hoisted(() => ({
  wasmMode: 'ready' as 'ready' | 'failed' | 'unavailable' | 'throws',
  heldThemeLoad: undefined as HeldThemeLoad | undefined,
  themeLoadFails: false,
  /** The syntax theme pair passed to `loadSyntaxPair` for each request. */
  loadedPairs: [] as SyntaxThemePair[],
}))

vi.mock('./highlightsCore', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./highlightsCore')>()
  return {
    ...actual,
    getHighlightsStatus: () => {
      if (workerTestState.wasmMode === 'unavailable')
        return 'unavailable' as const
      if (workerTestState.wasmMode === 'failed')
        return 'failed' as const
      return actual.getHighlightsStatus()
    },
    ensureHighlightsWasm: async (options?: { respectCooldown?: boolean }) => {
      if (workerTestState.wasmMode === 'throws')
        throw new Error('WASM init exploded')
      if (workerTestState.wasmMode === 'failed' || workerTestState.wasmMode === 'unavailable')
        return false
      return actual.ensureHighlightsWasm(options)
    },
  }
})

vi.mock('./syntaxThemes', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./syntaxThemes')>()
  return {
    ...actual,
    loadSyntaxPair: async (pair: SyntaxThemePair) => {
      workerTestState.loadedPairs.push(pair)
      const held = workerTestState.heldThemeLoad
      if (held !== undefined) {
        held.started()
        await held.released
      }
      if (workerTestState.themeLoadFails)
        throw new Error('theme chunk load failed')
      return actual.loadSyntaxPair(pair)
    },
  }
})

/** Load the worker module fresh, so that it installs its handler on this test's globals. */
async function loadWorker(): Promise<{
  handle: (request: MarkdownRenderRequest) => Promise<void> | undefined
  responses: MarkdownRenderResponse[]
  /** The pair of the worker's isolate: the state of its own theme module. */
  isolatePair: () => SyntaxThemePair
}> {
  const responses: MarkdownRenderResponse[] = []
  vi.stubGlobal('postMessage', (response: MarkdownRenderResponse) => {
    responses.push(response)
  })
  vi.resetModules()
  await import('./markdownWorker')
  const handler = globalThis.onmessage as unknown as (event: MessageEvent<MarkdownRenderRequest>) => Promise<void> | undefined
  const themes = await import('./syntaxThemeState')
  return {
    handle: request => handler({ data: request } as MessageEvent<MarkdownRenderRequest>),
    responses,
    isolatePair: themes.syntaxThemePair,
  }
}

function renderRequest(id: number, text: string, syntax: SyntaxThemePair = syntaxThemePair()): MarkdownRenderRequest {
  return {
    type: 'render',
    id,
    text,
    syntax,
  }
}

describe('markdownWorker', () => {
  afterEach(async () => {
    workerTestState.wasmMode = 'ready'
    workerTestState.heldThemeLoad = undefined
    workerTestState.themeLoadFails = false
    workerTestState.loadedPairs = []
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    globalThis.onmessage = null
    const { _resetHighlightsWasmForTest } = await import('./highlightsEngine')
    _resetHighlightsWasmForTest()
  })

  it('renders a body and answers with its id', async () => {
    const { handle, responses } = await loadWorker()

    await handle(renderRequest(3, '# Title'))

    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 3, retryable: false })
    expect(expectHtmlDoc(responses[0]?.document)).toContain('<h1 data-md-anchor="title">Title</h1>')
  })

  it('emits source-line attributes and anchor maps when sourceLines is true', async () => {
    const { handle, responses } = await loadWorker()

    await handle({
      ...renderRequest(4, '# Title'),
      sourceLines: true,
    })

    expect(responses).toHaveLength(1)
    expect(responses[0]?.document).toEqual({
      kind: 'html',
      html: '<h1 data-md-anchor="title" data-md-line-start="1" data-md-line-end="1">Title</h1>',
      anchors: { title: 1 },
    })
  })

  it('answers a body that overflows the parser with its escaped source, processing it once', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { handle, responses } = await loadWorker()
    const { plainMarkdownProcessor } = await import('./markdownProcessor')
    const processSync = raiseStackOverflowFor(plainMarkdownProcessor, OVERFLOWING_SOURCE)

    await handle(renderRequest(7, OVERFLOWING_SOURCE))

    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 7, retryable: false })
    const html = expectHtmlDoc(responses[0]?.document)
    expect(html).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
    expect(html).not.toContain('<b>')
    // The plain processor shares the parser, so a second pass could only fail again.
    expect(processSync.mock.calls.filter(([value]) => value === OVERFLOWING_SOURCE)).toHaveLength(1)
  })

  it('answers with the escaped source, not retryable, when WASM init fails and the parser overflows', async () => {
    workerTestState.wasmMode = 'failed'
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { handle, responses } = await loadWorker()
    const { plainMarkdownProcessor } = await import('./markdownProcessor')
    vi.spyOn(plainMarkdownProcessor, 'processSync').mockImplementation(() => {
      throw new RangeError('Maximum call stack size exceeded')
    })

    await handle(renderRequest(9, '> deep'))

    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 9, retryable: false })
    expect(expectHtmlDoc(responses[0]?.document)).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
  })

  it('answers with the escaped source, not retryable, when a theme load fails and the parser overflows', async () => {
    workerTestState.themeLoadFails = true
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { handle, responses } = await loadWorker()
    const { plainMarkdownProcessor } = await import('./markdownProcessor')
    const text = '```js\nx\n```\n> deep'
    raiseStackOverflowFor(plainMarkdownProcessor, text)

    await handle(renderRequest(12, text))

    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 12, retryable: false })
    expect(expectHtmlDoc(responses[0]?.document)).toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
  })

  it('answers, retryable, when a theme load fails transiently and the body parses', async () => {
    workerTestState.themeLoadFails = true
    const { handle, responses } = await loadWorker()

    await handle(renderRequest(13, '```js\nx\n```\n**bold**'))

    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 13, retryable: true })
    const html = expectHtmlDoc(responses[0]?.document)
    expect(html).toContain('<strong>bold</strong>')
    expect(html).not.toContain(MARKDOWN_SOURCE_FALLBACK_ATTRIBUTE)
  })

  it('renders plain Markdown, retryable, when WASM fetch fails transiently and recovers immediately on retry', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(1_700_000_000_000)
    const { handle, responses } = await loadWorker()
    const { _resetHighlightsWasmForTest, getHighlightsStatus } = await import('./highlightsCore')
    _resetHighlightsWasmForTest({ skipSyncInit: true })

    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response('<html>503</html>', { status: 503 }))
      .mockResolvedValueOnce(new Response(WASM_BYTES, {
        status: 200,
        headers: { 'content-type': 'application/wasm' },
      }))
    vi.stubGlobal('fetch', fetchMock)

    await handle(renderRequest(11, '```ts\nconst x = 1\n```'))
    expect(getHighlightsStatus()).toBe('failed')
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 11, retryable: true })
    expect(expectHtmlDoc(responses[0]?.document)).not.toContain('class="highlights"')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Retry immediately with zero elapsed time: worker init must bypass the 5s UI cooldown.
    await handle(renderRequest(12, '```ts\nconst x = 1\n```'))
    expect(getHighlightsStatus()).toBe('ready')
    expect(responses[1]).toMatchObject({ type: 'render-result', id: 12, retryable: false })
    expect(expectHtmlDoc(responses[1]?.document)).toContain('class="highlights"')
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('emits newly minted syntax style classes once and ships an empty delta for repeated blocks', async () => {
    const { handle, responses } = await loadWorker()
    const { _resetSyntaxStyleClassesForTest, isSyntaxStyleClassName } = await import('./syntaxStyleClass')
    _resetSyntaxStyleClassesForTest()

    await handle(renderRequest(19, '```ts\nconst x = 1\n```'))
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 19, retryable: false })
    const firstHtml = expectHtmlDoc(responses[0]?.document)
    expect(firstHtml).toContain('class="highlights"')

    const firstStyles = responses[0]!.styles
    const firstEntries = Object.entries(firstStyles)
    expect(firstEntries.length).toBeGreaterThan(0)
    for (const [className, decl] of firstEntries) {
      expect(isSyntaxStyleClassName(className)).toBe(true)
      expect(decl).toContain('--hls-')
      expect(firstHtml).toContain(`class="${className}"`)
    }

    await handle(renderRequest(20, '```ts\nconst x = 1\n```'))
    expect(responses[1]).toMatchObject({ type: 'render-result', id: 20, retryable: false })
    expect(expectHtmlDoc(responses[1]?.document)).toBe(firstHtml)
    expect(responses[1]?.styles).toEqual({})

    await handle(renderRequest(21, '```ts\n// comment only\n```'))
    expect(responses[2]).toMatchObject({ type: 'render-result', id: 21, retryable: false })
    expect(expectHtmlDoc(responses[2]?.document)).toContain('class="highlights"')
    const thirdEntries = Object.entries(responses[2]!.styles)
    expect(thirdEntries.length).toBeGreaterThan(0)
    for (const [className, decl] of thirdEntries) {
      expect(isSyntaxStyleClassName(className)).toBe(true)
      expect(decl).toContain('--hls-')
      expect(firstStyles).not.toHaveProperty(className)
    }
  })

  it('renders plain Markdown, not retryable, when WASM is permanently unavailable', async () => {
    workerTestState.wasmMode = 'unavailable'
    const { handle, responses } = await loadWorker()

    await handle(renderRequest(17, '```ts\nconst x = 1\n```\n**bold**'))

    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 17, retryable: false })
    const html = expectHtmlDoc(responses[0]?.document)
    expect(html).toContain('<strong>bold</strong>')
    expect(html).not.toContain('class="highlights"')
  })

  it('renders plain Markdown, retryable, when WASM init throws unexpectedly', async () => {
    workerTestState.wasmMode = 'throws'
    const { handle, responses } = await loadWorker()

    await handle(renderRequest(18, '**bold**'))

    expect(responses[0]).toMatchObject({ type: 'render-result', id: 18, retryable: true })
    expect(expectHtmlDoc(responses[0]?.document)).toContain('<strong>bold</strong>')
  })

  it('answers requests in arrival order while the first one waits for its theme pair', async () => {
    let started: () => void = () => {}
    const firstWaits = new Promise<void>((resolve) => {
      started = resolve
    })
    let release: () => void = () => {}
    const released = new Promise<void>((resolve) => {
      release = resolve
    })
    workerTestState.heldThemeLoad = { started, released }
    const { handle, responses } = await loadWorker()

    const first = handle(renderRequest(1, '```json\n{"a": 1}\n```'))
    await firstWaits
    const second = handle(renderRequest(2, 'a body with no fence'))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(responses).toEqual([])

    release()
    await Promise.all([first, second])

    expect(responses.map(response => response.id)).toEqual([1, 2])
    expect(expectHtmlDoc(responses[0]?.document)).toContain('class="highlights"')
    expect(expectHtmlDoc(responses[1]?.document)).toContain('a body with no fence')
  })

  it('answers the requests behind one whose reply cannot be posted', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const { handle, responses } = await loadWorker()
    let posts = 0
    vi.stubGlobal('postMessage', (response: MarkdownRenderResponse) => {
      posts += 1
      if (posts === 1)
        throw new Error('the port is closed')
      responses.push(response)
    })

    const first = handle(renderRequest(1, 'first body'))
    const second = handle(renderRequest(2, 'second body'))

    await expect(first).rejects.toThrow('the port is closed')
    await second
    expect(responses.map(response => response.id)).toEqual([2])
    expect(error).toHaveBeenCalledOnce()
  })

  it('renders using the request syntax theme pair without mutating isolate theme state', async () => {
    const nord = syntaxPairFor('nord')
    const { handle, responses, isolatePair } = await loadWorker()
    const before = isolatePair()

    await handle(renderRequest(14, '```ts\nconst a = 1\n```', nord))

    expect(workerTestState.loadedPairs).toEqual([nord])
    expect(isolatePair()).toBe(before)
    expect(responses).toHaveLength(1)
    expect(responses[0]).toMatchObject({ type: 'render-result', id: 14, retryable: false })
    expect(expectHtmlDoc(responses[0]?.document)).toContain('class="highlights"')
  })

  it('ignores a message that is not a render request', async () => {
    const { handle, responses, isolatePair } = await loadWorker()
    const before = isolatePair()

    expect(handle({
      type: 'tokenize',
      id: 15,
      text: 'x',
      syntax: syntaxPairFor('nord'),
    } as unknown as MarkdownRenderRequest)).toBeUndefined()
    await handle(renderRequest(16, 'next body'))

    expect(responses.map(response => response.id)).toEqual([16])
    expect(isolatePair()).toBe(before)
  })

  it('renders rich mermaid and carousel segments inside the worker response document', async () => {
    const { handle, responses } = await loadWorker()

    const richMarkdown = [
      'Intro',
      '',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '',
      '````carousel',
      'Slide 1',
      '<!-- slide -->',
      'Slide 2',
      '````',
    ].join('\n')

    await handle(renderRequest(17, richMarkdown))

    expect(responses).toHaveLength(1)
    const doc = responses[0]?.document
    expect(doc?.kind).toBe('rich')
    if (doc?.kind === 'rich') {
      expect(doc.segments.map(segment => segment.kind)).toEqual(['html', 'mermaid', 'carousel'])
      const carousel = doc.segments[2]
      expect(carousel?.kind === 'carousel'
        ? carousel.slides
        : []).toHaveLength(2)
    }
  })
})
