import { describe, expect, it } from 'vitest'
import { findWorkerEntryBackImports, noWorkerEntryBackImportPlugin } from './workerEntryBackImportGuard'

describe('findWorkerEntryBackImports', () => {
  it('returns an empty list when child chunks only import sibling non-entry chunks', () => {
    const violations = findWorkerEntryBackImports({
      'assets/pierreDiffsWorker-abc.js': {
        type: 'chunk',
        fileName: 'assets/pierreDiffsWorker-abc.js',
        isEntry: true,
        imports: [],
        dynamicImports: ['assets/pierreDiffsWorkerMain-def.js'],
      },
      'assets/pierreDiffsWorkerMain-def.js': {
        type: 'chunk',
        fileName: 'assets/pierreDiffsWorkerMain-def.js',
        isEntry: false,
        imports: [],
        dynamicImports: ['assets/worker-ghi.js'],
      },
      'assets/highlights-jkl.js': {
        type: 'chunk',
        fileName: 'assets/highlights-jkl.js',
        isEntry: false,
        imports: ['assets/pierreDiffsWorkerMain-def.js'],
        dynamicImports: [],
      },
      'assets/highlights.wasm': {
        type: 'asset',
        fileName: 'assets/highlights.wasm',
      },
    })

    expect(violations).toEqual([])
  })

  it('detects both static and dynamic imports targeting a worker entry chunk', () => {
    const violations = findWorkerEntryBackImports({
      'assets/mermaidWorker-abc.js': {
        type: 'chunk',
        fileName: 'assets/mermaidWorker-abc.js',
        isEntry: true,
        imports: [],
        dynamicImports: ['assets/diagram-a.js', 'assets/diagram-b.js'],
      },
      'assets/diagram-b.js': {
        type: 'chunk',
        fileName: 'assets/diagram-b.js',
        isEntry: false,
        imports: [],
        dynamicImports: ['assets/mermaidWorker-abc.js'],
      },
      'assets/diagram-a.js': {
        type: 'chunk',
        fileName: 'assets/diagram-a.js',
        isEntry: false,
        imports: ['assets/mermaidWorker-abc.js'],
        dynamicImports: [],
      },
    })

    expect(violations).toEqual([
      { importer: 'assets/diagram-a.js', importedEntry: 'assets/mermaidWorker-abc.js', dynamic: false },
      { importer: 'assets/diagram-b.js', importedEntry: 'assets/mermaidWorker-abc.js', dynamic: true },
    ])
  })

  it('detects a worker entry chunk dynamically importing itself and handles multiple entries', () => {
    const violations = findWorkerEntryBackImports({
      'assets/highlightWorker-aaa.js': {
        type: 'chunk',
        fileName: 'assets/highlightWorker-aaa.js',
        isEntry: true,
        imports: [],
        dynamicImports: ['assets/highlightWorker-aaa.js'],
      },
      'assets/otherWorker-bbb.js': {
        type: 'chunk',
        fileName: 'assets/otherWorker-bbb.js',
        isEntry: true,
        imports: [],
        dynamicImports: ['assets/helper-ccc.js'],
      },
      'assets/helper-ccc.js': {
        type: 'chunk',
        fileName: 'assets/helper-ccc.js',
        isEntry: false,
        imports: ['assets/otherWorker-bbb.js'],
        dynamicImports: [],
      },
    })

    expect(violations).toEqual([
      { importer: 'assets/helper-ccc.js', importedEntry: 'assets/otherWorker-bbb.js', dynamic: false },
      { importer: 'assets/highlightWorker-aaa.js', importedEntry: 'assets/highlightWorker-aaa.js', dynamic: true },
    ])
  })

  it('returns an empty list for an empty bundle or one without entry chunks', () => {
    expect(findWorkerEntryBackImports({})).toEqual([])
    expect(findWorkerEntryBackImports({
      'assets/chunk.js': {
        type: 'chunk',
        fileName: 'assets/chunk.js',
        isEntry: false,
        imports: ['assets/other.js'],
      },
    })).toEqual([])
  })
})

describe('noWorkerEntryBackImportPlugin', () => {
  it('allows clean worker bundles where no chunk imports an entry chunk', () => {
    const plugin = noWorkerEntryBackImportPlugin()
    const run = plugin.generateBundle as (options: unknown, bundle: Record<string, unknown>) => void

    expect(() => run({}, {
      'assets/pierreDiffsWorker-abc.js': {
        type: 'chunk',
        fileName: 'assets/pierreDiffsWorker-abc.js',
        isEntry: true,
        imports: [],
        dynamicImports: ['assets/pierreDiffsWorkerMain-def.js'],
      },
      'assets/pierreDiffsWorkerMain-def.js': {
        type: 'chunk',
        fileName: 'assets/pierreDiffsWorkerMain-def.js',
        isEntry: false,
        imports: [],
        dynamicImports: [],
      },
    })).not.toThrow()
  })

  it('throws a descriptive error when generateBundle sees an entry back-import', () => {
    const plugin = noWorkerEntryBackImportPlugin()
    const hook = plugin.generateBundle
    expect(typeof hook).toBe('function')
    const run = hook as (options: unknown, bundle: Record<string, unknown>) => void

    expect(() => run({}, {
      'assets/pierreDiffsWorker-abc.js': {
        type: 'chunk',
        fileName: 'assets/pierreDiffsWorker-abc.js',
        isEntry: true,
        imports: [],
        dynamicImports: ['assets/worker-xyz.js'],
      },
      'assets/highlights-123.js': {
        type: 'chunk',
        fileName: 'assets/highlights-123.js',
        isEntry: false,
        imports: ['assets/pierreDiffsWorker-abc.js'],
        dynamicImports: [],
      },
    })).toThrow(/WebKit Bug #324459/)
  })
})
