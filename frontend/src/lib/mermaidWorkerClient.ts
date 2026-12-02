import type { DiagramFontStacks } from '~/lib/diagramFontStore'
import type { MermaidRenderRequest, MermaidRenderResponse, MermaidRenderResult } from '~/lib/mermaidProtocol'
import { diagramFontsStillCurrent } from '~/lib/diagramFontStore'
import { MERMAID_TIMEOUT_OR_CRASH_FAILURE } from '~/lib/mermaidProtocol'
import { createWorkerClient } from '~/lib/workerClient'
import { createWorkerPriorityGate } from '~/lib/workerPriorityGate'

// ---------------------------------------------------------------------------
// Mermaid render worker client
//
// Lazy main-thread bridge to `mermaidWorker.ts`. Spawns the worker only when a
// Mermaid block actually requests a render, keeping Pele completely out of the
// main bundle and off plain-Markdown startup paths.
// ---------------------------------------------------------------------------

/** Per-diagram render time budget once the request reaches the front of the worker queue. */
export const MERMAID_RENDER_BUDGET_MS = 5_000

const STALE_FONT_FAILURE: MermaidRenderResult = {
  ok: false,
  errorCode: 'unknown',
  message: 'Diagram fonts changed before render.',
  retryable: true,
}

function extractMermaidResult(data: MermaidRenderResponse): { id: number, value: MermaidRenderResult } {
  if (data.ok) {
    return {
      id: data.id,
      value: {
        ok: true,
        svg: data.svg,
        width: data.width,
        height: data.height,
        diagramType: data.diagramType,
      },
    }
  }
  return {
    id: data.id,
    value: {
      ok: false,
      errorCode: data.errorCode,
      message: data.message,
      retryable: data.retryable,
      ...(data.line !== undefined
        ? { line: data.line }
        : {}),
      ...(data.column !== undefined
        ? { column: data.column }
        : {}),
    },
  }
}

const workerClient = createWorkerClient<MermaidRenderRequest, MermaidRenderResult>({
  spawn: () => new Worker(new URL('./mermaidWorker.ts', import.meta.url), { type: 'module' }),
  extract: extractMermaidResult,
  failureValue: MERMAID_TIMEOUT_OR_CRASH_FAILURE,
})

const priorityGate = createWorkerPriorityGate()

/**
 * Render a Mermaid diagram in the dedicated lazy Pele Web Worker.
 * Never rejects: timeouts, crashes, and absent Workers resolve to a non-retryable
 * `{ ok: false, errorCode: 'timeout-or-crash', retryable: false }` result.
 *
 * Skips worker dispatch if `fonts` is already superseded by a newer font
 * preference when the job reaches the front of `priorityGate`, matching
 * `markdownWorkerClient.ts`'s `themeStillCurrent` guard.
 */
export function renderMermaidInWorker(
  source: string,
  fonts: DiagramFontStacks,
  nowMs: number | undefined,
  isLowPriority?: () => boolean,
): Promise<MermaidRenderResult> {
  return priorityGate.enqueue(
    () => {
      if (!diagramFontsStillCurrent(fonts))
        return Promise.resolve(STALE_FONT_FAILURE)
      return workerClient.request(
        id => ({
          type: 'render-mermaid',
          id,
          source,
          fontFamily: fonts.sans,
          fontFamilyMono: fonts.mono,
          ...(nowMs !== undefined
            ? { nowMs }
            : {}),
        }),
        { timeBudgetMs: MERMAID_RENDER_BUDGET_MS },
      )
    },
    isLowPriority,
  )
}
