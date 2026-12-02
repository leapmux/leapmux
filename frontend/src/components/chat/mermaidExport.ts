import type { ResolvedSvgSource } from '~/lib/mermaidSvgExport'
import { saveBytesFile } from '~/lib/fileDownload'
import { resolveSvgForExport, SVG_MIME_TYPE } from '~/lib/mermaidSvgExport'

/**
 * Trigger a download/save of a live `<svg>` or serialized SVG markup as a
 * standalone resolved `.svg` file. Routes through `platformBridge.fileSave*`
 * in the Tauri desktop app and safe Blob download (with 1-second revocation
 * delay) in browsers. No-ops cleanly when `source` yields no `<svg>`.
 */
export function downloadMermaidSvg(source: ResolvedSvgSource, filename = 'diagram.svg'): void {
  const svgString = resolveSvgForExport(source)
  if (svgString === null)
    return
  const bytes = new TextEncoder().encode(svgString)
  void saveBytesFile(bytes, filename, SVG_MIME_TYPE).catch(() => {})
}
