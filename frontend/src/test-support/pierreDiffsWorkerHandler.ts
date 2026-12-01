import type { DiffsHighlighter } from '@pierre/diffs'
import type { WorkerRenderingOptions, WorkerRequest, WorkerResponse } from '@pierre/diffs/worker'
import {
  attachResolvedLanguages,
  attachResolvedThemes,
  createHighlighter,
  DEFAULT_THEMES,
  renderDiffWithHighlighter,
  renderFileWithHighlighter,
  replaceCustomExtensions,
} from '@pierre/diffs'

let highlighterPromise: Promise<DiffsHighlighter> | undefined
let renderOptions: WorkerRenderingOptions = {
  theme: DEFAULT_THEMES,
  useTokenTransformer: false,
  tokenizeMaxLineLength: 1000,
  lineDiffType: 'word-alt',
  maxLineDiffLength: 1000,
}

function getHighlighter(preferredHighlighter: Parameters<typeof createHighlighter>[0] = 'highlights'): Promise<DiffsHighlighter> {
  highlighterPromise ??= createHighlighter(preferredHighlighter)
  return highlighterPromise
}

function syncCustomExtensions(
  customExtensionsVersion: number | undefined,
  customExtensionMap: Parameters<typeof replaceCustomExtensions>[1] | undefined,
): void {
  if (customExtensionsVersion == null && customExtensionMap == null)
    return
  if (customExtensionsVersion == null || customExtensionMap == null)
    throw new Error('Worker request must include both customExtensionsVersion and customExtensionMap')
  replaceCustomExtensions(customExtensionsVersion, customExtensionMap)
}

/**
 * In-process handler for `~/lib/pierreDiffsWorker.ts` used by `AnsweringWorker`
 * in Vitest (`~/test-support/fakeWorker`).
 *
 * Uses only public `@pierre/diffs` exports and returns plain HAST
 * `ElementContent[]` arrays (`WorkerPoolManager` passes plain arrays through
 * `decodeHastLines` directly). Wraps all request handling in `try/catch` to
 * return Pierre's `{ type: 'error', id }` payload because `WorkerPoolManager`
 * ignores `onerror` on already-initialized workers.
 */
export async function answerPierreDiffsRequest(request: WorkerRequest): Promise<WorkerResponse> {
  try {
    switch (request.type) {
      case 'initialize': {
        const highlighter = await getHighlighter(request.preferredHighlighter)
        syncCustomExtensions(request.customExtensionsVersion, request.customExtensionMap)
        attachResolvedThemes(request.resolvedThemes, highlighter)
        if (request.resolvedLanguages != null)
          attachResolvedLanguages(request.resolvedLanguages, highlighter)
        renderOptions = request.renderOptions
        return {
          type: 'success',
          requestType: 'initialize',
          id: request.id,
          sentAt: Date.now(),
        }
      }
      case 'set-render-options': {
        const highlighter = await getHighlighter()
        attachResolvedThemes(request.resolvedThemes, highlighter)
        renderOptions = request.renderOptions
        return {
          type: 'success',
          requestType: 'set-render-options',
          id: request.id,
          sentAt: Date.now(),
        }
      }
      case 'file': {
        const highlighter = await getHighlighter()
        syncCustomExtensions(request.customExtensionsVersion, request.customExtensionMap)
        if (request.resolvedLanguages != null)
          attachResolvedLanguages(request.resolvedLanguages, highlighter)
        const fileOptions = {
          theme: renderOptions.theme,
          useTokenTransformer: renderOptions.useTokenTransformer,
          tokenizeMaxLineLength: renderOptions.tokenizeMaxLineLength,
        }
        const result = renderFileWithHighlighter(request.file, highlighter, fileOptions)
        return {
          type: 'success',
          requestType: 'file',
          id: request.id,
          result,
          options: fileOptions,
          sentAt: Date.now(),
        }
      }
      case 'diff': {
        const highlighter = await getHighlighter()
        syncCustomExtensions(request.customExtensionsVersion, request.customExtensionMap)
        if (request.resolvedLanguages != null)
          attachResolvedLanguages(request.resolvedLanguages, highlighter)
        const result = renderDiffWithHighlighter(request.diff, highlighter, renderOptions)
        return {
          type: 'success',
          requestType: 'diff',
          id: request.id,
          result,
          options: renderOptions,
          sentAt: Date.now(),
        }
      }
      default: {
        const unknownType = (request as { type?: unknown }).type
        throw new Error(`Unknown request type: ${String(unknownType)}`)
      }
    }
  }
  catch (error) {
    return {
      type: 'error',
      id: request.id,
      error: error instanceof Error
        ? error.message
        : String(error),
      ...(error instanceof Error && error.stack !== undefined
        ? { stack: error.stack }
        : {}),
    }
  }
}
