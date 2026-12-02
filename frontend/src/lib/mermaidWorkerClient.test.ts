import type { MermaidRenderRequest, MermaidRenderResponse } from '~/lib/mermaidProtocol'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { _resetDiagramFontsForTests, diagramFonts, setDiagramFonts } from '~/lib/diagramFontStore'
import { DEFAULT_MONO_FONT_FAMILY } from '~/lib/fontStack'
import { MERMAID_TIMEOUT_OR_CRASH_FAILURE } from '~/lib/mermaidProtocol'
import { installCapturingWorkers } from '~/test-support/fakeWorker'

function okReply(id: number, svg: string): MermaidRenderResponse {
  return {
    type: 'render-mermaid-result',
    id,
    ok: true,
    svg,
    width: 100,
    height: 50,
    diagramType: 'flowchart',
  }
}

async function loadFreshClient() {
  vi.resetModules()
  return await import('./mermaidWorkerClient')
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  _resetDiagramFontsForTests()
})

describe('mermaidWorkerClient', () => {
  it('returns non-retryable timeout-or-crash when Worker is unavailable or throws on spawn', async () => {
    vi.stubGlobal('Worker', undefined)
    const withoutWorker = await loadFreshClient()
    const { diagramFonts: fontsA } = await import('./diagramFontStore')
    await expect(withoutWorker.renderMermaidInWorker('flowchart LR\n  A --> B', fontsA(), undefined)).resolves.toEqual(MERMAID_TIMEOUT_OR_CRASH_FAILURE)

    vi.stubGlobal('Worker', class ThrowingWorker {
      constructor() {
        throw new Error('blocked by CSP')
      }
    })
    const withThrowingWorker = await loadFreshClient()
    const { diagramFonts: fontsB } = await import('./diagramFontStore')
    await expect(withThrowingWorker.renderMermaidInWorker('flowchart LR\n  A --> B', fontsB(), undefined)).resolves.toEqual(MERMAID_TIMEOUT_OR_CRASH_FAILURE)
  })

  it('orders urgent requests ahead of low-priority requests and delivers replies in post order', async () => {
    const workers = installCapturingWorkers<MermaidRenderRequest>()
    const { renderMermaidInWorker } = await loadFreshClient()
    const { diagramFonts: liveFonts } = await import('./diagramFontStore')
    const fonts = liveFonts()

    // First two fill the priority gate's maxInFlight (2) slots.
    const p1 = renderMermaidInWorker('graph 1', fonts, undefined)
    const p2 = renderMermaidInWorker('graph 2', fonts, undefined)
    // Next two sit client-side in the gate: low-priority queued before urgent.
    const pLow = renderMermaidInWorker('graph low', fonts, undefined, () => true)
    const pUrgent = renderMermaidInWorker('graph urgent', fonts, undefined, () => false)

    expect(workers).toHaveLength(1)
    const worker = workers[0]!
    expect(worker.messages.map(m => m.source)).toEqual(['graph 1', 'graph 2'])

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

  it('drops queued stale-font requests at dequeue time without posting them to the worker', async () => {
    const workers = installCapturingWorkers<MermaidRenderRequest>()
    const { renderMermaidInWorker } = await loadFreshClient()
    const fontStore = await import('./diagramFontStore')
    const oldFonts = fontStore.diagramFonts()

    const p1 = renderMermaidInWorker('graph 1', oldFonts, undefined)
    const p2 = renderMermaidInWorker('graph 2', oldFonts, undefined)
    const pStaleQueued = renderMermaidInWorker('graph stale', oldFonts, undefined)

    fontStore.setDiagramFonts('"Inter"', DEFAULT_MONO_FONT_FAMILY)
    const newFonts = fontStore.diagramFonts()
    const pFresh = renderMermaidInWorker('graph fresh', newFonts, undefined)

    const worker = workers[0]!
    worker.reply(okReply(worker.messages[0]!.id, '<svg>1</svg>'))
    await expect(p1).resolves.toMatchObject({ ok: true, svg: '<svg>1</svg>' })
    await expect(pStaleQueued).resolves.toMatchObject({ ok: false, retryable: true })

    // Stale queued job was never posted; the freed slot immediately dispatched `graph fresh`.
    expect(worker.messages.map(m => m.source)).toEqual(['graph 1', 'graph 2', 'graph fresh'])

    worker.reply(okReply(worker.messages[1]!.id, '<svg>2</svg>'))
    worker.reply(okReply(worker.messages[2]!.id, '<svg>fresh</svg>'))
    await expect(p2).resolves.toMatchObject({ ok: true })
    await expect(pFresh).resolves.toMatchObject({ ok: true, svg: '<svg>fresh</svg>' })
    fontStore._resetDiagramFontsForTests()
  })

  it('terminates a timed-out or crashed worker, fails the front request with retryable: false, and respawns for queued requests', async () => {
    vi.useFakeTimers()
    const workers = installCapturingWorkers<MermaidRenderRequest>()
    const { MERMAID_RENDER_BUDGET_MS, renderMermaidInWorker } = await loadFreshClient()
    const { diagramFonts: liveFonts } = await import('./diagramFontStore')
    const fonts = liveFonts()

    // Warm the worker with one fast reply so cold-start allowance no longer applies.
    const warm = renderMermaidInWorker('graph warm', fonts, undefined)
    const firstWorker = workers[0]!
    firstWorker.reply(okReply(firstWorker.messages[0]!.id, '<svg>warm</svg>'))
    await expect(warm).resolves.toMatchObject({ ok: true, svg: '<svg>warm</svg>' })

    // Post two requests; let the front one exceed MERMAID_RENDER_BUDGET_MS.
    const hung = renderMermaidInWorker('graph hung', fonts, undefined)
    const queued = renderMermaidInWorker('graph queued', fonts, undefined)
    expect(firstWorker.messages.map(m => m.source)).toEqual(['graph warm', 'graph hung', 'graph queued'])

    await vi.advanceTimersByTimeAsync(MERMAID_RENDER_BUDGET_MS)

    await expect(hung).resolves.toEqual(MERMAID_TIMEOUT_OR_CRASH_FAILURE)
    expect(firstWorker.terminate).toHaveBeenCalledTimes(1)
    expect(workers).toHaveLength(2)

    const freshWorker = workers[1]!
    expect(freshWorker.messages.map(m => m.source)).toEqual(['graph queued'])
    freshWorker.reply(okReply(freshWorker.messages[0]!.id, '<svg>recovered</svg>'))
    await expect(queued).resolves.toMatchObject({ ok: true, svg: '<svg>recovered</svg>' })

    // Simulate a worker crash (`onerror`) and verify queued recovery on a third worker.
    const crashing = renderMermaidInWorker('graph crash', fonts, undefined)
    const afterCrash = renderMermaidInWorker('graph after-crash', fonts, undefined)
    freshWorker.onerror?.()
    await expect(crashing).resolves.toEqual(MERMAID_TIMEOUT_OR_CRASH_FAILURE)
    expect(workers).toHaveLength(3)
    const thirdWorker = workers[2]!
    thirdWorker.reply(okReply(thirdWorker.messages[0]!.id, '<svg>after-crash</svg>'))
    await expect(afterCrash).resolves.toMatchObject({ ok: true, svg: '<svg>after-crash</svg>' })

    // Unused imports check guard via default store assertions.
    expect(diagramFonts().mono).toBe(DEFAULT_MONO_FONT_FAMILY)
    setDiagramFonts(undefined, DEFAULT_MONO_FONT_FAMILY)
  })
})
