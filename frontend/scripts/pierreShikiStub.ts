import type { Plugin } from 'vite'

/** The imports of the `@pierre` packages that LeapMux never runs. */
const STUBBED_IMPORT = /^(?:shiki(?:\/.*)?|@pierre\/theming\/themes|@pierre\/highlights\/themes\/loader)$/

/** A file of a `@pierre` package, in each spelling of a path that Vite uses. */
const PIERRE_FILE = /[\\/]node_modules[\\/]@pierre[\\/]/

/**
 * Replace the Shiki backend and the upstream theme catalogs of `@pierre/*` with
 * the module at `stub`.
 *
 * The replacement depends on the importer, so `resolve.alias` cannot do it: an
 * alias also replaces the `shiki` that another package needs. The error viewer
 * of SolidStart's development toolbar imports `getSingletonHighlighter` from
 * `shiki`. With an alias, each page of the development server showed an error
 * about the missing export, and the viewer never opened.
 *
 * Register the plugin for the main build, for `worker.plugins`, and for
 * `optimizeDeps.rolldownOptions.plugins`. Vite applies no plugin of one list to
 * the two others.
 */
export function pierreShikiStubPlugin(stub: string): Plugin {
  return {
    name: 'leapmux:pierre-shiki-stub',
    enforce: 'pre',
    resolveId: {
      filter: { id: STUBBED_IMPORT },
      handler(_source, importer) {
        return importer !== undefined && PIERRE_FILE.test(importer)
          ? stub
          : null
      },
    },
  }
}
