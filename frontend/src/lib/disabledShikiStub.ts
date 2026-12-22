/**
 * Build-time stub for `@pierre/diffs`'s unreachable Shiki backend and unused
 * upstream theme catalogs (`shiki/*`, `@pierre/theming/themes`, and
 * `@pierre/highlights/themes/loader`).
 *
 * LeapMux pins `preferredHighlighter: 'highlights'` in `pierreWorkerPool.ts`
 * and registers every supported theme via `registerCustomTheme(..., 'zed')`.
 * Without `scripts/pierreShikiStub.ts`, which resolves these imports of the
 * `@pierre` packages to this module, `@pierre/diffs`'s dynamic imports bundle
 * ~11 MB of Shiki grammars into `pierreDiffsWorker` and emit hundreds of dead
 * chunks into Go's embedded frontend assets.
 */

function unavailable(): never {
  throw new Error('Shiki and bundled upstream theme catalogs are disabled in this build')
}

export const bundledLanguages: Record<string, never> = {}
export const themes: { getTheme: () => undefined } = {
  getTheme: () => undefined,
}
export const INITIAL = null
export const EncodedTokenMetadata = {}

export const createCssVariablesTheme = unavailable
export const createHighlighterCore = unavailable
export const createJavaScriptRegexEngine = unavailable
export const createOnigurumaEngine = unavailable
export const normalizeTheme = unavailable

export default unavailable
