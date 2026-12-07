import { createRequire } from 'node:module'
import process from 'node:process'
import { describe, expect, it } from 'vitest'

// jsdom requires `@napi-rs/canvas` whenever that package resolves, and
// pdfjs-dist installs it as an optional dependency. Every `dom` test then
// loaded the native Skia addon into its Vitest worker thread. On Windows, the
// Vitest process then crashed at a random point of the run with no output, and
// bun reported exit code 5. patches/jsdom@31.0.1.patch keeps jsdom from loading
// the addon.

const require = createRequire(import.meta.url)

describe('jsdom', () => {
  it('has no canvas backend', () => {
    const utils = require('jsdom/lib/jsdom/utils.js') as { Canvas: unknown }
    expect(utils.Canvas).toBeNull()
  })

  it('leaves no native canvas addon in the test process', () => {
    const report = process.report.getReport() as { sharedObjects: string[] }
    expect(report.sharedObjects.filter(path => /canvas/iu.test(path))).toEqual([])
  })
})
