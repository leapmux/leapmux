import type { Plugin } from 'vite'

/** Minimal view of a Rollup/Rolldown bundle output item needed for entry back-import checks. */
export interface WorkerBundleItemLike {
  type: 'asset' | 'chunk'
  fileName: string
  isEntry?: boolean
  imports?: readonly string[]
  dynamicImports?: readonly string[]
}

/** One chunk in a worker bundle that imports back from a worker entry chunk. */
export interface WorkerEntryBackImport {
  importer: string
  importedEntry: string
  dynamic: boolean
}

/**
 * Find any chunk in a Vite worker bundle that statically or dynamically imports
 * a worker entry chunk.
 *
 * Under WebKit Bug #324459 (Safari / macOS WKWebView), importing a module
 * worker's own entry URL from a child chunk evaluates the entry script a second
 * time with fresh module state.
 */
export function findWorkerEntryBackImports(
  bundle: Readonly<Record<string, WorkerBundleItemLike>>,
): WorkerEntryBackImport[] {
  const entries = new Set<string>()
  for (const item of Object.values(bundle)) {
    if (item.type === 'chunk' && item.isEntry === true)
      entries.add(item.fileName)
  }
  if (entries.size === 0)
    return []

  const violations: WorkerEntryBackImport[] = []
  for (const item of Object.values(bundle)) {
    if (item.type !== 'chunk')
      continue
    for (const target of item.imports ?? []) {
      if (entries.has(target))
        violations.push({ importer: item.fileName, importedEntry: target, dynamic: false })
    }
    for (const target of item.dynamicImports ?? []) {
      if (entries.has(target))
        violations.push({ importer: item.fileName, importedEntry: target, dynamic: true })
    }
  }

  return violations.sort((a, b) =>
    a.importer.localeCompare(b.importer)
    || a.importedEntry.localeCompare(b.importedEntry)
    || Number(a.dynamic) - Number(b.dynamic),
  )
}

/**
 * Vite worker plugin that fails the build if any chunk in a module worker
 * bundle imports back from a worker entry chunk (WebKit Bug #324459).
 */
export function noWorkerEntryBackImportPlugin(): Plugin {
  return {
    name: 'no-worker-entry-back-import',
    generateBundle(_options, bundle) {
      const violations = findWorkerEntryBackImports(bundle)
      if (violations.length === 0)
        return
      const details = violations
        .map(v => `  - ${v.importer} ${v.dynamic ? 'dynamically imports' : 'imports'} worker entry ${v.importedEntry}`)
        .join('\n')
      throw new Error([
        'Worker bundle chunk imports back from a worker entry chunk (triggers WebKit Bug #324459 double evaluation in Safari / macOS WKWebView).',
        'Split the worker into a thin entry using `bootstrapModuleWorker(() => import(\'./…Main\'))` so no child chunk imports the entry URL:',
        details,
      ].join('\n'))
    },
  }
}
