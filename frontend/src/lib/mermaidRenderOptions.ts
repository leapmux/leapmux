// Framework-free Pele render options and security ceilings shared by the
// frontend Mermaid worker and the documentation site's diagram pipeline.
// Relative/zero imports only so bare `bun scripts/` can import directly.

import type { RenderOptions } from 'pele/core'

export const MERMAID_SOURCE_LIMIT = 50_000
export const MERMAID_MAX_EDGES = 5_000
export const MERMAID_OUTPUT_LIMIT = 200_000

/**
 * URL schemes permitted through Pele's internal link filter in the app worker.
 *
 * Includes `https`, `http`, `file`, and single ASCII drive letters `a`-`z` so
 * Windows workspace paths (`C:/repo/app.ts`) survive Pele's scheme check and
 * reach `sanitizePeleSvg` + `isLocalLinkHref` for strict verification.
 */
export const APP_MERMAID_LINK_SCHEMES: readonly string[] = [
  'https',
  'http',
  'file',
  'a',
  'b',
  'c',
  'd',
  'e',
  'f',
  'g',
  'h',
  'i',
  'j',
  'k',
  'l',
  'm',
  'n',
  'o',
  'p',
  'q',
  'r',
  's',
  't',
  'u',
  'v',
  'w',
  'x',
  'y',
  'z',
]

/** URL schemes permitted through Pele's link filter on the documentation site. */
export const SITE_MERMAID_LINK_SCHEMES: readonly string[] = ['https', 'http']

export interface AppPeleRenderOptionsInput {
  fontFamily?: string | undefined
  fontFamilyMono?: string | undefined
  nowMs?: number | undefined
}

export interface SitePeleRenderOptionsInput {
  fontFamily?: string | undefined
  fontFamilyMono?: string | undefined
}

/** Build Pele render options for the SolidJS app's Mermaid render worker. */
export function buildAppPeleRenderOptions(input: AppPeleRenderOptionsInput): RenderOptions {
  return {
    images: false,
    imageSchemes: [],
    links: true,
    linkSchemes: [...APP_MERMAID_LINK_SCHEMES],
    linkRel: 'noopener noreferrer nofollow',
    responsive: true,
    limit: MERMAID_SOURCE_LIMIT,
    maxEdges: MERMAID_MAX_EDGES,
    outputLimit: MERMAID_OUTPUT_LIMIT,
    ...(input.fontFamily !== undefined
      ? { fontFamily: input.fontFamily }
      : {}),
    ...(input.fontFamilyMono !== undefined
      ? { fontFamilyMono: input.fontFamilyMono }
      : {}),
    ...(input.nowMs !== undefined
      ? { now: input.nowMs }
      : {}),
  }
}

/** Build Pele render options for the documentation site's diagrams. */
export function buildSitePeleRenderOptions(input: SitePeleRenderOptionsInput): RenderOptions {
  return {
    images: false,
    imageSchemes: [],
    links: true,
    linkSchemes: [...SITE_MERMAID_LINK_SCHEMES],
    linkRel: 'noopener noreferrer',
    responsive: true,
    limit: MERMAID_SOURCE_LIMIT,
    maxEdges: MERMAID_MAX_EDGES,
    outputLimit: MERMAID_OUTPUT_LIMIT,
    ...(input.fontFamily !== undefined
      ? { fontFamily: input.fontFamily }
      : {}),
    ...(input.fontFamilyMono !== undefined
      ? { fontFamilyMono: input.fontFamilyMono }
      : {}),
  }
}
