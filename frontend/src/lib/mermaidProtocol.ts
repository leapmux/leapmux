// Shared wire protocol and runtime constants for the Mermaid render pipeline.
//
// Kept as a zero-dependency leaf module so both the main thread
// (`mermaidWorkerClient.ts`, `renderMermaid.ts`, `MermaidBlock.tsx`) and the
// dedicated Pele worker (`mermaidWorker.ts`, `mermaidSanitize.ts`) can import
// these types and attribute names without pulling any worker-only code into the
// browser main bundle.

/** Cache schema version folded into persisted Mermaid IndexedDB namespaces. */
export const MERMAID_RENDER_VERSION = 1

/** Data attribute stamped on sanitized `<g>` wrappers for verified external http(s) diagram links. */
export const DIAGRAM_LINK_ATTRIBUTE = 'data-diagram-link'

/** Data attribute stamped on sanitized `<g>` wrappers for verified local workspace diagram links. */
export const DIAGRAM_LOCAL_LINK_ATTRIBUTE = 'data-diagram-local-link'

/** Request posted from the main thread to `mermaidWorker.ts`. */
export interface MermaidRenderRequest {
  type: 'render-mermaid'
  id: number
  source: string
  fontFamily: string
  fontFamilyMono: string
  /** Epoch milliseconds for deterministic Gantt dates (omitted when the diagram is not Gantt). */
  nowMs?: number
}

/** Error codes produced by the Mermaid worker pipeline and its client bridge. */
export type MermaidRenderErrorCode
  = | 'unsupported-diagram'
    | 'syntax'
    | 'semantic'
    | 'limit'
    | 'sanitize'
    | 'timeout-or-crash'
    | 'unknown'

/** Completed Mermaid diagram render result shared by the worker client and cache. */
export type MermaidRenderResult
  = | { ok: true, svg: string, width: number, height: number, diagramType: string }
    | { ok: false, errorCode: MermaidRenderErrorCode, message: string, retryable: boolean, line?: number, column?: number }

/** Wire reply posted from `mermaidWorker.ts` back to the main thread. */
export type MermaidRenderResponse = MermaidRenderResult & {
  type: 'render-mermaid-result'
  id: number
}
