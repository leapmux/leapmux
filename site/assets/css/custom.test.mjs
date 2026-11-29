// Tests the font-face rules of the code font of the site (site/assets/css/custom.css).

import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

const SITE = resolve(import.meta.dirname, '../..')

/** Each `@font-face` rule of the stylesheet, as its descriptors. */
function fontFaces() {
  const css = readFileSync(resolve(SITE, 'assets/css/custom.css'), 'utf8')
  return Array.from(css.matchAll(/@font-face\s*\{([^}]*)\}/g), ([, body]) => Object.fromEntries(
    Array.from(body.matchAll(/([a-z-]+)\s*:([^;]+);/g), ([, name, value]) => [
      name,
      value.trim(),
    ]),
  ))
}

/** The file that a `src` descriptor gives, under site/static. */
function sourceFile(src) {
  const url = /url\("([^"]+)"\)/.exec(src)?.[1]
  return url && resolve(SITE, 'static', url.replace(/^\//, ''))
}

describe('the font-face rules of Hack', () => {
  it('give each face a full file, and then its subset with a unicode-range', () => {
    const faces = fontFaces().filter(face => face['font-family'] === '"Hack"')
    expect(faces).toHaveLength(8)
    for (let index = 0; index < faces.length; index += 2) {
      const [full, subset] = [faces[index], faces[index + 1]]
      // A browser tries the face declared last first, so the subset must follow the full face.
      expect(full['unicode-range'], full.src).toBeUndefined()
      expect(subset['unicode-range'], subset.src).toMatch(/^U\+0020-007E, /)
      expect(sourceFile(subset.src)).toBe(sourceFile(full.src).replace(/\.woff2$/, '-subset.woff2'))
      for (const descriptor of ['font-weight', 'font-style', 'font-display'])
        expect(subset[descriptor], `${subset.src} ${descriptor}`).toBe(full[descriptor])
    }
  })

  it('point at files that the site serves', () => {
    for (const face of fontFaces())
      expect(existsSync(sourceFile(face.src)), face.src).toBe(true)
  })
})
