import type { MermaidRenderRequest, MermaidRenderResponse } from '~/lib/mermaidProtocol'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { installCapturingWorkers } from '~/test-support/fakeWorker'

const DEFAULT_FONTS = { sans: 'Inter, sans-serif', mono: '"Hack NF", monospace' }

async function loadFreshClient() {
  vi.resetModules()
  return await import('./mermaidWorkerClient')
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('mermaidWorkerClient', () => {
  it('returns non-retryable timeout-or-crash when Worker is unavailable or throws on spawn', async () => {
    const expectedFailure = {
      ok: false,
      errorCode: 'timeout-or-crash',
      message: 'Diagram render timed out or failed.',
      retryable: false,
    }

    vi.stubGlobal('Worker', undefined)
    const withoutWorker = await loadFreshClient()
    await expect(withoutWorker.renderMermaidInWorker('flowchart LR\n  A --> B', DEFAULT_FONTS, undefined)).resolves.toEqual(expectedFailure)

    vi.stubGlobal('Worker', class ThrowingWorker {
      constructor() {
        throw new Error('blocked by CSP')
      }
    })
    const withThrowingWorker = await loadFreshClient()
    await expect(withThrowingWorker.renderMermaidInWorker('flowchart LR\n  A --> B', DEFAULT_FONTS, undefined)).resolves.toEqual(expectedFailure)
  })

  it('orders urgent requests ahead of low-priority requests and delivers replies in post order', async () => {
    const workers = installCapturingWorkers<MermaidRenderRequest>()
    const { renderMermaidInWorker } = await loadFreshClient()

    // First two fill the priority gate's maxInFlight (2) slots.
    const p1 = renderMermaidInWorker('graph 1', DEFAULT_FONTS, undefined)
    const p2 = renderMermaidInWorker('graph 2', DEFAULT_FONTS, undefined)
    // Next two sit client-side in the gate: low-priority queued before urgent.
    const pLow = renderMermaidInWorker('graph low', DEFAULT_FONTS, undefined, () => true)
    const pUrgent = renderMermaidInWorker('graph urgent', DEFAULT_FONTS, undefined, () => false)

    expect(workers).toHaveLength(1)
    const worker = workers[0]!
    expect(worker.messages.map(m => m.source)).toEqual(['graph 1', 'graph 2'])

    const okReply = (id: number, svg: string): MermaidRenderResponse => ({
      type: 'render-mermaid-result',
      id,
      ok: true,
      svg,
      width: 100,
      height: 50,
      diagramType: 'flowchart',
    })

    worker.reply(okReply(worker.messages[0]!.id, '<svg>1</svg>'))
    await expect(p1).resolves.toMatchObject({ ok: true, svg: '<svg>1</svg>' })

    // Freed slot dispatches the urgent request ahead of the queued low-priority request.
    expect(worker.messages[2]?.source).toBe('graph urgent')

    worker.reply(okReply(worker.messages[1]!.id, '<svg>2</svg>'))
    await expect(p2).resolves.toMatchObject({ ok: true, svg: '<svg>2</svg>' })
    expect(worker.messages[3]?.source).toBe('graph low')

    worker.reply(okReply(worker.messages[2]!.id, '<svg>urgent</svg>'))
    worker.reply(okReply(worker.messages[3]!.id, '<svg>low</svg>'))
    await expect(pUrgent).resolves.toMatchObject({ ok: true, svg: '<svg>urgent</svg>' })
    await expect(pLow).resolves.toMatchObject({ ok: true, svg: '<svg>low</svg>' })
  })

  it('terminates a timed-out or crashed worker, fails the front request with retryable: false, and respawns for queued requests', async () => {
    vi.useFakeTimers()
    const workers = installCapturingWorkers<MermaidRenderRequest>()
    const { MERMAID_RENDER_BUDGET_MS, renderMermaidInWorker } = await loadFreshClient()

    // Warm the worker with one fast reply so cold-start allowance no longer applies.
    const warm = renderMermaidInWorker('graph warm', DEFAULT_FONTS, undefined)
    const firstWorker = workers[0]!
    firstWorker.reply({
      type: 'render-mermaid-result',
      id: firstWorker.messages[0]!.id,
      ok: true,
      svg: '<svg>warm</svg>',
      width: 10,
      height: 10,
      diagramType: 'flowchart',
    })
    await expect(warm).resolves.toMatchObject({ ok: true, svg: '<svg>warm</svg>' })

    // Post two requests; let the front one exceed MERMAID_RENDER_BUDGET_MS.
    const hung = renderMermaidInWorker('graph hung', DEFAULT_FONTS, undefined)
    const queued = renderMermaidInWorker('graph queued', DEFAULT_FONTS, undefined)
    expect(firstWorker.messages.map(m => m.source)).toEqual(['graph warm', 'graph hung', 'graph queued'])

    await vi.advanceTimersByTimeAsync(MERMAID_RENDER_BUDGET_MS)

    await expect(hung).resolves.toEqual({
      ok: false,
      errorCode: 'timeout-or-crash',
      message: 'Diagram render timed out or failed.',
      retryable: false,
    })
    expect(firstWorker.terminate).toHaveBeenCalledTimes(1)
    expect(workers).toHaveLength(2)

    const freshWorker = workers[1]!
    expect(freshWorker.messages.map(m => m.source)).toEqual(['graph queued'])
    freshWorker.reply({
      type: 'render-mermaid-result',
      id: freshWorker.messages[0]!.id,
      ok: true,
      svg: '<svg>recovered</svg>',
      width: 20,
      height: 20,
      diagramType: 'flowchart',
    })
    await expect(queued).resolves.toMatchObject({ ok: true, svg: '<svg>recovered</svg>' })

    // Simulate a worker crash (`onerror`) and verify queued recovery on a third worker.
    const crashing = renderMermaidInWorker('graph crash', DEFAULT_FONTS, undefined)
    const afterCrash = renderMermaidInWorker('graph after-crash', DEFAULT_FONTS, undefined)
    freshWorker.onerror?.()
    await expect(crashing).resolves.toEqual({
      ok: false,
      errorCode: 'timeout-or-crash',
      message: 'Diagram render timed out or failed.',
      retryable: false,
    })
    expect(workers).toHaveLength(3)
    const thirdWorker = workers[2]!
    thirdWorker.reply({
      type: 'render-mermaid-result',
      id: thirdWorker.messages[0]!.id,
      ok: true,
      svg: '<svg>after-crash</svg>',
      width: 30,
      height: 30,
      diagramType: 'flowchart',
    })
    await expect(afterCrash).resolves.toMatchObject({ ok: true, svg: '<svg>after-crash</svg>' })
  })
})
