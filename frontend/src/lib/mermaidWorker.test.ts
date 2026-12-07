import type { MermaidRenderRequest, MermaidRenderResponse } from '~/lib/mermaidProtocol'
import { PeleError } from 'pele/lazy'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { APP_MERMAID_LINK_SCHEMES } from '~/lib/mermaidRenderOptions'
import * as sanitizeMod from '~/lib/mermaidSanitize'
import { answerMermaidRequest } from '~/lib/mermaidWorkerMain'
import { deferred, settle } from '~/test-support/async'

const renderAsyncMock = vi.hoisted(() => vi.fn())
const forgetTextWidthsMock = vi.hoisted(() => vi.fn())

vi.mock('pele/lazy', async (importOriginal) => {
  const actual = await importOriginal<typeof import('pele/lazy')>()
  renderAsyncMock.mockImplementation((...args: Parameters<typeof actual.renderAsync>) => actual.renderAsync(...args))
  forgetTextWidthsMock.mockImplementation(() => actual.forgetTextWidths())
  return {
    ...actual,
    renderAsync: renderAsyncMock,
    forgetTextWidths: forgetTextWidthsMock,
  }
})

function makeRequest(source: string, nowMs?: number, id = 1): MermaidRenderRequest {
  return {
    type: 'render-mermaid',
    id,
    source,
    fontFamily: 'Inter, sans-serif',
    fontFamilyMono: '"Hack NF", monospace',
    ...(nowMs !== undefined
      ? { nowMs }
      : {}),
  }
}

/** Load the worker module fresh so it installs its message handler on this test's globals. */
async function loadWorker(): Promise<{
  handle: (request: MermaidRenderRequest) => Promise<void> | undefined
  responses: MermaidRenderResponse[]
}> {
  const responses: MermaidRenderResponse[] = []
  vi.stubGlobal('postMessage', (response: MermaidRenderResponse) => {
    responses.push(response)
  })
  vi.resetModules()
  await import('~/lib/mermaidWorkerMain')
  const handler = globalThis.onmessage as unknown as (event: MessageEvent<MermaidRenderRequest>) => Promise<void> | undefined
  return {
    handle: request => handler({ data: request } as MessageEvent<MermaidRenderRequest>),
    responses,
  }
}

const initialRenderAsync = renderAsyncMock.getMockImplementation()

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  renderAsyncMock.mockReset()
  if (initialRenderAsync)
    renderAsyncMock.mockImplementation(initialRenderAsync)
  globalThis.onmessage = null
})

describe('mermaidWorker', () => {
  it('exposes https, http, file, and ASCII drive letters in APP_MERMAID_LINK_SCHEMES', () => {
    expect(APP_MERMAID_LINK_SCHEMES).toContain('https')
    expect(APP_MERMAID_LINK_SCHEMES).toContain('http')
    expect(APP_MERMAID_LINK_SCHEMES).toContain('file')
    expect(APP_MERMAID_LINK_SCHEMES).toContain('c')
    expect(APP_MERMAID_LINK_SCHEMES).not.toContain('javascript')
    expect(APP_MERMAID_LINK_SCHEMES).not.toContain('data')
  })

  it('renders all major Mermaid diagram types into clean sanitized SVG with zero forbidden markup', async () => {
    const samples: Array<[string, string]> = [
      ['flowchart', 'flowchart LR\n  A[Build] --> B[Test]'],
      ['sequence', 'sequenceDiagram\n  Alice->>Bob: Hello'],
      ['pie', 'pie\n  "Pass": 80\n  "Fail": 20'],
      ['gantt', 'gantt\n  title Plan\n  section Dev\n  Task A :a1, 2026-01-01, 5d'],
      ['er', 'erDiagram\n  USER ||--o{ ORDER : places'],
      ['state', 'stateDiagram-v2\n  [*] --> Active\n  Active --> [*]'],
      ['class', 'classDiagram\n  class Animal {\n    +speak()\n  }'],
      ['gitGraph', 'gitGraph\n  commit\n  branch feat\n  commit'],
      ['xychart', 'xychart-beta\n  x-axis [a, b]\n  bar [10, 20]'],
      ['architecture-beta', 'architecture-beta\n  service db(database)[DB]\n  service api(server)[API]\n  api:R -- L:db'],
    ]

    for (const [label, source] of samples) {
      const reply = await answerMermaidRequest(makeRequest(source, Date.UTC(2026, 0, 10)))
      expect(reply.ok, `${label} failed: ${reply.ok ? '' : reply.message}`).toBe(true)
      if (!reply.ok)
        continue
      expect(reply.svg, `${label} svg root`).toMatch(/^<svg\b/)
      expect(reply.width, `${label} width`).toBeGreaterThan(0)
      expect(reply.height, `${label} height`).toBeGreaterThan(0)
      expect(reply.svg, `${label} no id`).not.toMatch(/\sid=/)
      expect(reply.svg, `${label} no image`).not.toContain('<image')
      expect(reply.svg, `${label} no anchor`).not.toContain('<a ')
      expect(reply.svg, `${label} no title`).not.toContain('<title')
      expect(reply.svg, `${label} no series decl`).not.toContain('--pele-series-1:')
    }
  })

  it('blocks image exfiltration, enforces source/edge/output limits, and strips author series overrides while keeping classDef', async () => {
    const imgReply = await answerMermaidRequest(
      makeRequest('flowchart LR\n  A@{ img: "https://evil.example/leak.png", label: "x" }'),
    )
    expect(imgReply.ok).toBe(true)
    if (imgReply.ok) {
      expect(imgReply.svg).not.toContain('<image')
      expect(imgReply.svg).not.toContain('evil.example')
    }

    // 23-char packet amplification bomb (>2.8 MB SVG without outputLimit: 200_000).
    const packetReply = await answerMermaidRequest(makeRequest('packet-beta\n0-330000: "a"'))
    expect(packetReply.ok).toBe(false)
    if (!packetReply.ok) {
      expect(packetReply.errorCode).toBe('limit')
      expect(packetReply.retryable).toBe(false)
    }

    // Source length limit (>50,000 chars).
    const oversizedSource = `flowchart LR\n  A["${'x'.repeat(50_001)}"]`
    const sizeReply = await answerMermaidRequest(makeRequest(oversizedSource))
    expect(sizeReply.ok).toBe(false)
    if (!sizeReply.ok) {
      expect(sizeReply.errorCode).toBe('limit')
      expect(sizeReply.retryable).toBe(false)
    }

    // Edge count limit (>5,000 edges).
    const manyEdges = [
      'flowchart LR',
      ...Array.from({ length: 5_005 }, (_, i) => `  A --> B${i}`),
    ].join('\n')
    const edgeReply = await answerMermaidRequest(makeRequest(manyEdges))
    expect(edgeReply.ok).toBe(false)
    if (!edgeReply.ok) {
      expect(edgeReply.errorCode).toBe('limit')
      expect(edgeReply.retryable).toBe(false)
    }

    // Strip series override while preserving node-level classDef accent.
    const pieReply = await answerMermaidRequest(
      makeRequest('%%{init: {"themeVariables": {"pie1": "#ff0000"}}}%%\npie\n  "A": 50\n  "B": 50'),
    )
    expect(pieReply.ok).toBe(true)
    if (pieReply.ok)
      expect(pieReply.svg).not.toContain('#ff0000')

    const classDefReply = await answerMermaidRequest(
      makeRequest('flowchart LR\n  A[Alert]:::warn --> B\n  classDef warn fill:#ffeedd,stroke:#cc6600'),
    )
    expect(classDefReply.ok).toBe(true)
    if (classDefReply.ok)
      expect(classDefReply.svg).toContain('#ffeedd')
  })

  it('rewrites verified external, POSIX, and normalized Windows click paths while dropping unsafe links', async () => {
    const src = [
      'flowchart LR',
      '  A --> B --> C --> D --> E --> F --> G --> H',
      '  click A "https://example.com/docs"',
      '  click B "./docs/guide.md"',
      '  click C "C:\\repo\\app.ts"',
      '  click D "C:\\notes\\a.md"',
      '  click E "C:\\tests\\spec.ts"',
      '  click F "C:\\\\repo\\\\app.ts"',
      '  click G "javascript:alert(1)"',
      '  click H "x://evil.example/a"',
    ].join('\n')

    const reply = await answerMermaidRequest(makeRequest(src))
    expect(reply.ok).toBe(true)
    if (!reply.ok)
      return

    expect(reply.svg).toContain('data-diagram-link="https://example.com/docs"')
    expect(reply.svg).toContain('data-diagram-local-link="./docs/guide.md"')
    expect(reply.svg).toContain('data-diagram-local-link="C:/repo/app.ts"')
    expect(reply.svg).toContain('data-diagram-local-link="C:/notes/a.md"')
    expect(reply.svg).toContain('data-diagram-local-link="C:/tests/spec.ts"')
    expect(reply.svg).not.toContain('javascript:')
    expect(reply.svg).not.toContain('evil.example')
    expect(reply.svg).not.toContain('<a ')
  })

  it('maps unsupported, syntax, semantic, and sanitizer errors to retryable: false and transient runtime errors to retryable: true', async () => {
    const unsupported = await answerMermaidRequest(makeRequest('notADiagramType\n  foo --> bar'))
    expect(unsupported.ok).toBe(false)
    if (!unsupported.ok) {
      expect(unsupported.errorCode).toBe('unsupported-diagram')
      expect(unsupported.retryable).toBe(false)
    }

    const syntax = await answerMermaidRequest(makeRequest('flowchart\n  -->'))
    expect(syntax.ok).toBe(false)
    if (!syntax.ok) {
      expect(syntax.errorCode).toBe('syntax')
      expect(syntax.retryable).toBe(false)
    }

    vi.spyOn(sanitizeMod, 'sanitizePeleSvg').mockImplementationOnce(() => {
      throw new Error('Malformed XML test')
    })
    const sanitizeFail = await answerMermaidRequest(makeRequest('flowchart LR\n  A --> B'))
    expect(sanitizeFail).toEqual({
      type: 'render-mermaid-result',
      id: 1,
      ok: false,
      errorCode: 'sanitize',
      message: 'Malformed XML test',
      retryable: false,
    })

    renderAsyncMock.mockRejectedValueOnce(new PeleError('Duplicate entity', 'semantic'))
    const semanticFail = await answerMermaidRequest(makeRequest('flowchart LR\n  A --> B'))
    expect(semanticFail).toEqual({
      type: 'render-mermaid-result',
      id: 1,
      ok: false,
      errorCode: 'semantic',
      message: 'Duplicate entity',
      retryable: false,
    })

    renderAsyncMock.mockRejectedValueOnce(new Error('Failed to fetch dynamically imported module'))
    const transientFail = await answerMermaidRequest(makeRequest('flowchart LR\n  A --> B'))
    expect(transientFail).toEqual({
      type: 'render-mermaid-result',
      id: 1,
      ok: false,
      errorCode: 'unknown',
      message: 'Failed to fetch dynamically imported module',
      retryable: true,
    })
  })

  it('passes explicit nowMs deterministically to Gantt charts and omits now when nowMs is undefined', async () => {
    const ganttSrc = 'gantt\n  dateFormat YYYY-MM-DD\n  Task A :a1, 2026-01-01, 5d'

    const fixedNow = Date.UTC(2026, 0, 3)
    const withNow = await answerMermaidRequest(makeRequest(ganttSrc, fixedNow))
    expect(withNow.ok).toBe(true)
    expect(renderAsyncMock.mock.calls[0]?.[1]).toMatchObject({ now: fixedNow })

    const withoutNow = await answerMermaidRequest(makeRequest('flowchart LR\n  A --> B'))
    expect(withoutNow.ok).toBe(true)
    expect(renderAsyncMock.mock.calls[1]?.[1]).not.toHaveProperty('now')
  })

  it('enforces the source size limit before preprocessing and evicts Pele text-width caches on font changes', async () => {
    const oversized = await answerMermaidRequest(makeRequest('A'.repeat(50_001)))
    expect(oversized).toMatchObject({
      type: 'render-mermaid-result',
      id: 1,
      ok: false,
      errorCode: 'limit',
      retryable: false,
    })
    expect(renderAsyncMock).not.toHaveBeenCalled()

    forgetTextWidthsMock.mockClear()
    const first = await answerMermaidRequest(makeRequest('flowchart LR\n  A --> B'))
    expect(first.ok).toBe(true)
    const callsAfterSame = forgetTextWidthsMock.mock.calls.length
    const secondSame = await answerMermaidRequest(makeRequest('flowchart LR\n  A --> B'))
    expect(secondSame.ok).toBe(true)
    expect(forgetTextWidthsMock).toHaveBeenCalledTimes(callsAfterSame)

    const thirdDifferent = await answerMermaidRequest({
      ...makeRequest('flowchart LR\n  A --> B'),
      fontFamily: '"IBM Plex Sans", sans-serif',
    })
    expect(thirdDifferent.ok).toBe(true)
    expect(forgetTextWidthsMock).toHaveBeenCalledTimes(callsAfterSame + 1)
  })

  // The client times the request at the front of its queue (see createWorkerClient),
  // so a later request must not start or reply while an earlier render waits.
  it('answers concurrent globalThis.onmessage requests in arrival order while the first render waits', async () => {
    const { handle, responses } = await loadWorker()
    const firstWaits = deferred<void>()
    const released = deferred<void>()

    const realRenderAsync = renderAsyncMock.getMockImplementation()
    if (!realRenderAsync)
      throw new Error('expected renderAsync implementation')

    renderAsyncMock
      .mockImplementationOnce(async (...args) => {
        firstWaits.resolve()
        await released.promise
        return realRenderAsync(...args)
      })
      .mockImplementationOnce(() => Promise.resolve({
        svg: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 40"><text>Second</text></svg>',
        width: 100,
        height: 40,
        type: 'flowchart',
      }))

    try {
      const first = handle(makeRequest('flowchart LR\n  A[First] --> B', undefined, 1))
      await firstWaits.promise
      const second = handle(makeRequest('flowchart LR\n  C[Second] --> D', undefined, 2))

      // The second render resolves in microtasks if it starts immediately. One
      // macrotask drains all microtasks, so an unserialized worker posts id 2 here.
      await settle()
      expect(responses).toEqual([])
      expect(renderAsyncMock).toHaveBeenCalledTimes(1)

      released.resolve()
      await Promise.all([first, second])
    }
    finally {
      released.resolve()
    }

    expect(responses.map(r => r.id)).toEqual([1, 2])
    expect(responses[0]).toMatchObject({ type: 'render-mermaid-result', id: 1, ok: true })
    expect(responses[1]).toMatchObject({ type: 'render-mermaid-result', id: 2, ok: true })
    if (responses[0]?.ok && responses[1]?.ok) {
      expect(responses[0].svg).toContain('First')
      expect(responses[1].svg).toContain('Second')
    }
  })

  it('buffers messages sent to the thin mermaidWorker entry until mermaidWorkerMain loads', async () => {
    const responses: MermaidRenderResponse[] = []
    vi.stubGlobal('postMessage', (response: MermaidRenderResponse) => {
      responses.push(response)
    })
    vi.resetModules()
    await import('~/lib/mermaidWorker')
    globalThis.dispatchEvent(new MessageEvent('message', {
      data: makeRequest('flowchart LR\n  A[Boot] --> B', undefined, 42),
    }))
    await vi.waitFor(() => {
      expect(responses).toHaveLength(1)
    })
    expect(responses[0]).toMatchObject({ type: 'render-mermaid-result', id: 42, ok: true })
    if (responses[0]?.ok)
      expect(responses[0].svg).toContain('Boot')
  })
})
