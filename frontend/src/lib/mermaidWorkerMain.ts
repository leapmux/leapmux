import type { MermaidRenderRequest, MermaidRenderResponse } from '~/lib/mermaidProtocol'
import { forgetTextWidths, PeleError, renderAsync } from 'pele/lazy'
import { preprocessMermaidSource } from '~/lib/mermaidPreprocess'
import { buildAppPeleRenderOptions, MERMAID_SOURCE_LIMIT } from '~/lib/mermaidRenderOptions'
import { sanitizePeleSvg } from '~/lib/mermaidSanitize'
import { installSerializedWorkerHandler } from '~/lib/workerMessageQueue'

// ---------------------------------------------------------------------------
// Mermaid diagram render worker implementation
//
// Loaded dynamically from the thin worker entry (`mermaidWorker.ts`) so
// `pele/lazy`'s dynamically imported diagram chunks import shared Pele runtime
// code from this chunk rather than back from the worker entry URL (avoiding
// WebKit Bug #324459 double evaluation).
//
// Lazily spawned on the first Mermaid diagram render so plain Markdown sessions
// never load Pele. Runs preprocessing, `pele/lazy` rendering, and strict SVG
// allowlist sanitization off the main thread, answering strictly in post order
// so `createWorkerClient`'s front-request time budget applies accurately.
// ---------------------------------------------------------------------------

/**
 * Tracks the last font stack pair measured by Pele so changing UI or monospace
 * fonts evicts Pele's unbounded per-font `OffscreenCanvas` and 20k-entry width
 * caches via `forgetTextWidths()`.
 */
let lastMeasuredFontKey = ''

/** Render and sanitize one Mermaid request. Never rejects. */
export async function answerMermaidRequest(msg: MermaidRenderRequest): Promise<MermaidRenderResponse> {
  if (msg.source.length > MERMAID_SOURCE_LIMIT) {
    return {
      type: 'render-mermaid-result',
      id: msg.id,
      ok: false,
      errorCode: 'limit',
      message: `Diagram source exceeds the ${MERMAID_SOURCE_LIMIT}-character limit.`,
      retryable: false,
    }
  }

  try {
    const preprocessed = preprocessMermaidSource(msg.source)
    const fontKey = `${msg.fontFamily}\0${msg.fontFamilyMono}`
    if (lastMeasuredFontKey !== '' && lastMeasuredFontKey !== fontKey)
      forgetTextWidths()
    lastMeasuredFontKey = fontKey

    const rendered = await renderAsync(preprocessed, buildAppPeleRenderOptions({
      fontFamily: msg.fontFamily,
      fontFamilyMono: msg.fontFamilyMono,
      ...(msg.nowMs !== undefined
        ? { nowMs: msg.nowMs }
        : {}),
    }))

    let svg: string
    try {
      svg = sanitizePeleSvg(rendered.svg)
    }
    catch (sanitizeError: unknown) {
      return {
        type: 'render-mermaid-result',
        id: msg.id,
        ok: false,
        errorCode: 'sanitize',
        message: sanitizeError instanceof Error
          ? sanitizeError.message
          : 'Diagram SVG failed sanitization.',
        retryable: false,
      }
    }

    return {
      type: 'render-mermaid-result',
      id: msg.id,
      ok: true,
      svg,
      width: rendered.width,
      height: rendered.height,
      diagramType: rendered.type,
    }
  }
  catch (error: unknown) {
    if (error instanceof PeleError) {
      return {
        type: 'render-mermaid-result',
        id: msg.id,
        ok: false,
        errorCode: error.code,
        message: error.message,
        retryable: false,
        ...(error.line > 0
          ? { line: error.line }
          : {}),
        ...(error.column > 0
          ? { column: error.column }
          : {}),
      }
    }
    return {
      type: 'render-mermaid-result',
      id: msg.id,
      ok: false,
      errorCode: 'unknown',
      message: error instanceof Error
        ? error.message
        : String(error),
      retryable: true,
    }
  }
}

installSerializedWorkerHandler<MermaidRenderRequest, MermaidRenderResponse>(
  'render-mermaid',
  'mermaidWorker',
  answerMermaidRequest,
)
