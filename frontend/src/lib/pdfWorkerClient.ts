/**
 * Spawns a dedicated module Web Worker running PDF.js's parser/renderer.
 * Uses a relative specifier so Vite rewrites and bundles the worker chunk cleanly.
 */
export function createPdfWorker(): Worker {
  return new Worker(new URL('./pdfWorker.ts', import.meta.url), {
    type: 'module',
    name: 'LeapMux PDF preview',
  })
}
