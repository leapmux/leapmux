// Worker-side SVG sanitizer adapter for the SolidJS app.
//
// Wires `isLocalLinkHref` into the shared strict XML-subset sanitizer core so
// every `<a>` becomes an inert `<g>` carrying verified `data-diagram-link` or
// `data-diagram-local-link` attributes.

import { isLocalLinkHref } from '~/lib/localLinks'
import { sanitizePeleSvgCore } from './mermaidSanitizeCore'

export { filterPeleCssValue, filterPeleStyle } from './mermaidSanitizeCore'

/**
 * Parse and strictly sanitize a Pele-rendered SVG string for the app.
 * Throws if `rawSvg` violates the strict XML subset.
 */
export function sanitizePeleSvg(rawSvg: string): string {
  return sanitizePeleSvgCore(rawSvg, {
    linkMode: 'app',
    isLocalLink: isLocalLinkHref,
  })
}
