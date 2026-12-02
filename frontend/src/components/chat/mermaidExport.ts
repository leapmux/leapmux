import { saveBytesFile } from '~/lib/fileDownload'
import { resolveSvgCssVariables, resolveSvgMarkupCssVariables } from '~/lib/mermaidSvgExport'

export { resolveSvgCssVariables } from '~/lib/mermaidSvgExport'

const SVG_MIME_TYPE = 'image/svg+xml;charset=utf-8'

/**
 * Trigger a download/save of `svgEl` as a standalone resolved `.svg` file.
 * Routes through `platformBridge.fileSave*` in the Tauri desktop app and
 * safe Blob download (with 1-second revocation delay) in browsers.
 */
export function downloadMermaidSvg(svgEl: SVGSVGElement, filename = 'diagram.svg'): void {
  const svgString = resolveSvgCssVariables(svgEl)
  const bytes = new TextEncoder().encode(svgString)
  void saveBytesFile(bytes, filename, SVG_MIME_TYPE).catch(() => {})
}

/**
 * Stage serialized sanitized SVG markup off-screen inside `hostParent` (so
 * subtree `[data-theme]` custom properties inherit cleanly) and download the
 * resolved `.svg` file. Used when downloading while the diagram card is in
 * Source view and no live `<svg>` is mounted.
 */
export function downloadMermaidSvgMarkup(
  svgMarkup: string,
  hostParent: HTMLElement | undefined,
  filename = 'diagram.svg',
): void {
  const svgString = resolveSvgMarkupCssVariables(svgMarkup, hostParent)
  if (svgString === null)
    return
  const bytes = new TextEncoder().encode(svgString)
  void saveBytesFile(bytes, filename, SVG_MIME_TYPE).catch(() => {})
}
