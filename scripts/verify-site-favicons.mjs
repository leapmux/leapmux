// The checks of the favicon set of the built site against the official LeapMux icon.
//
// The Hextra theme publishes its own default art under the standard favicon names. site/hugo.yaml
// mounts every name that the favicons.html of the theme serves onto the official LeapMux icon,
// and this module is what fails a build that leaves any name on the art of the theme.

import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { paletteColorToHex } from '../frontend/src/styles/colorMath.ts'
import { icoFrameSizes } from './build-ico.mjs'
import { ROOT, withDocument } from './built-site.mjs'

// Each published file and the file it must copy. The icon generator writes the raster sources;
// favicon.svg is the master at the repository root; site.webmanifest is a static file of the site.
export const FAVICON_COPIES = [
  ['favicon.svg', 'icons/leapmux-icon.svg'],
  ['favicon.ico', 'frontend/public/icons/leapmux-icon.ico'],
  ['favicon-16x16.png', 'frontend/public/icons/leapmux-icon-16.png'],
  ['favicon-32x32.png', 'frontend/public/icons/leapmux-icon-32.png'],
  ['android-chrome-192x192.png', 'frontend/public/icons/leapmux-icon-192.png'],
  ['android-chrome-512x512.png', 'frontend/public/icons/leapmux-icon-512.png'],
  ['apple-touch-icon.png', 'frontend/public/icons/leapmux-icon-square-apple-touch.png'],
  ['site.webmanifest', 'site/static/site.webmanifest'],
]

export function verifySiteFavicons(publicDir, theme, root = ROOT) {
  const errors = []
  for (const [published, source] of FAVICON_COPIES) {
    const sourcePath = resolve(root, source)
    const publishedPath = resolve(publicDir, published)
    if (!existsSync(sourcePath)) {
      errors.push(`${source}: missing source of ${published}`)
      continue
    }
    if (!existsSync(publishedPath)) {
      errors.push(`${published}: missing from the built site`)
      continue
    }
    if (!readFileSync(publishedPath).equals(readFileSync(sourcePath)))
      errors.push(`${published}: expected the official LeapMux icon (${source})`)
  }
  errors.push(...manifestErrors(publicDir, theme))
  return errors
}

/**
 * The icon link of favicon.ico of a page must state the sizes of the frames its container
 * carries. The theme declares "32x32" for its own icon; this is what fails a build whose
 * favicons.html falls back to that copy.
 */
export function faviconLinkErrors(html, ico) {
  let expected
  try {
    expected = [
      ...new Set(icoFrameSizes(ico).map(size => `${size}x${size}`)),
    ].toSorted()
  }
  catch {
    return ['favicon.ico: not an ICO container']
  }
  return withDocument(html, (document) => {
    const links = Array.from(document.querySelectorAll('link[rel~="icon"]'))
      .filter(link => /favicon\.ico$/i.test(link.getAttribute('href') ?? ''))
    if (links.length === 0)
      return ['favicon.ico: no icon link in the page head']
    const errors = []
    for (const link of links) {
      const sizes = [
        ...new Set((link.getAttribute('sizes') ?? '').split(/\s+/).filter(Boolean)),
      ].toSorted()
      if (sizes.join(' ') !== expected.join(' '))
        errors.push(`favicon.ico: link declares sizes="${link.getAttribute('sizes') ?? ''}", expected "${expected.join(' ')}"`)
    }
    return errors
  })
}

function manifestErrors(publicDir, theme) {
  const manifestPath = resolve(publicDir, 'site.webmanifest')
  if (!existsSync(manifestPath))
    return []
  let manifest
  try {
    manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
  }
  catch {
    return ['site.webmanifest: not a JSON document']
  }
  const errors = []
  for (const key of ['name', 'short_name']) {
    if (manifest[key] !== 'LeapMux')
      errors.push(`site.webmanifest: ${key} is ${JSON.stringify(manifest[key])}, expected "LeapMux"`)
  }
  // The colors state the surface a reader sees before the page paints: the light --background of
  // the theme contract. The same rule pins frontend/public/manifest.webmanifest in
  // frontend/src/styles/themes/manifestColors.test.ts.
  const expected = paletteColorToHex(theme.light['--background']).toLowerCase()
  for (const key of ['theme_color', 'background_color']) {
    if (String(manifest[key]).toLowerCase() !== expected)
      errors.push(`site.webmanifest: ${key} is ${JSON.stringify(manifest[key])}, expected ${expected}`)
  }
  for (const icon of manifest.icons ?? []) {
    if (!existsSync(resolve(publicDir, icon.src)))
      errors.push(`site.webmanifest: icon ${icon.src} is missing from the built site`)
  }
  return errors
}
