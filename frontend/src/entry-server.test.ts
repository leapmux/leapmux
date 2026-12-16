import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { icoFrameSizes } from '../../scripts/build-ico.mjs'

// entry-server.tsx states the sizes of its icon link as text: the document template cannot read
// the frames of a generated binary. This case is the link between the two, the role that
// src/styles/themes/manifestColors.test.ts plays for the web app manifest.
describe('entry-server icon link sizes', () => {
  it('declares the frames of leapmux-icon.ico', () => {
    const source = readFileSync(join(import.meta.dirname, 'entry-server.tsx'), 'utf8')
    const declared = /href="\/icons\/leapmux-icon\.ico"\s+sizes="([^"]*)"/.exec(source)?.[1] ?? ''
    const frames = icoFrameSizes(readFileSync(join(import.meta.dirname, '../public/icons/leapmux-icon.ico')))
    const declaredSizes = [
      ...new Set(declared.split(/\s+/).filter(Boolean)),
    ].toSorted()
    const frameSizes = frames.map(size => `${size}x${size}`).toSorted()
    expect(declaredSizes).toEqual(frameSizes)
  })

  it('declares a fallback document title before client hydration runs', () => {
    const source = readFileSync(join(import.meta.dirname, 'entry-server.tsx'), 'utf8')
    expect(source).toContain('<title>LeapMux</title>')
  })
})
