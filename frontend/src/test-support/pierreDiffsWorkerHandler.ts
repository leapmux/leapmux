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
import { registerWorkerResetHook } from './fakeWorker'

let highlighterPromise: Promise<DiffsHighlighter> | undefined

function defaultRenderOptions(): WorkerRenderingOptions {
  return {
    theme: DEFAULT_THEMES,
    useTokenTransformer: false,
    tokenizeMaxLineLength: 1000,
    lineDiffType: 'word-alt',
    maxLineDiffLength: 1000,
  }
}

function getSharedHighlighter(
  preferredHighlighter: Parameters<typeof createHighlighter>[0] = 'highlights',
  create: typeof createHighlighter = createHighlighter,
): Promise<DiffsHighlighter> {
  if (highlighterPromise === undefined) {
    const pending = create(preferredHighlighter).catch((err: unknown) => {
      if (highlighterPromise === pending)
        highlighterPromise = undefined
      throw err
    })
    highlighterPromise = pending
  }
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

async function prepareHighlighter(
  request: {
    preferredHighlighter?: Parameters<typeof createHighlighter>[0]
    customExtensionsVersion?: number
    customExtensionMap?: Parameters<typeof replaceCustomExtensions>[1]
    resolvedLanguages?: Parameters<typeof attachResolvedLanguages>[0]
  },
  getHighlighter: (preferred?: Parameters<typeof createHighlighter>[0]) => Promise<DiffsHighlighter>,
): Promise<DiffsHighlighter> {
  const highlighter = await getHighlighter(request.preferredHighlighter)
  syncCustomExtensions(request.customExtensionsVersion, request.customExtensionMap)
  if (request.resolvedLanguages != null)
    attachResolvedLanguages(request.resolvedLanguages, highlighter)
  return highlighter
}

export interface PierreDiffsWorkerHandlerOptions {
  createHighlighter?: typeof createHighlighter
}

/**
 * Create a per-worker in-process handler for `~/lib/pierreDiffsWorker.ts` used
 * by `AnsweringWorker` in Vitest (`~/test-support/fakeWorker`).
 *
 * Isolates `renderOptions` per worker instance so concurrent or sequential
 * pools never overwrite each other's active options. Uses only public
 * `@pierre/diffs` exports and wraps all request handling in `try/catch` to
 * return Pierre's `{ type: 'error', id }` payload.
 */
export function createPierreDiffsWorkerHandler(
  options: PierreDiffsWorkerHandlerOptions = {},
): (request: WorkerRequest) => Promise<WorkerResponse> {
  let renderOptions: WorkerRenderingOptions = defaultRenderOptions()
  let localHighlighterPromise: Promise<DiffsHighlighter> | undefined
  const getHighlighter = options.createHighlighter === undefined
    ? (preferred?: Parameters<typeof createHighlighter>[0]) => getSharedHighlighter(preferred)
    : (preferred: Parameters<typeof createHighlighter>[0] = 'highlights') => {
        if (localHighlighterPromise === undefined) {
          const pending = options.createHighlighter!(preferred).catch((err: unknown) => {
            if (localHighlighterPromise === pending)
              localHighlighterPromise = undefined
            throw err
          })
          localHighlighterPromise = pending
        }
        return localHighlighterPromise
      }

  return async function handlePierreDiffsRequest(request: WorkerRequest): Promise<WorkerResponse> {
    try {
      switch (request.type) {
        case 'initialize': {
          const highlighter = await prepareHighlighter(request, getHighlighter)
          attachResolvedThemes(request.resolvedThemes, highlighter)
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
          const highlighter = await prepareHighlighter(request, getHighlighter)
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
          const highlighter = await prepareHighlighter(request, getHighlighter)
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
}

let defaultHandler = createPierreDiffsWorkerHandler()

/** Shared single-worker entry point for direct handler tests. */
export function answerPierreDiffsRequest(request: WorkerRequest): Promise<WorkerResponse> {
  return defaultHandler(request)
}

/** Reset the shared direct-call handler state between tests. */
export function resetPierreDiffsWorkerHandlerForTests(): void {
  defaultHandler = createPierreDiffsWorkerHandler()
}

registerWorkerResetHook(resetPierreDiffsWorkerHandlerForTests)
