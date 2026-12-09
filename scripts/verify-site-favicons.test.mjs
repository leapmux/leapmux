import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { paletteColorToHex } from '../frontend/src/styles/colorMath.ts'
import { buildIco } from './build-ico.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { FAVICON_COPIES, faviconLinkErrors, verifySiteFavicons } from './verify-site-favicons.mjs'

describe('verifySiteFavicons', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  const THEME = {
    light: { '--background': 'rgb(255 254 252)' },
  }
  const MANIFEST = {
    name: 'LeapMux',
    short_name: 'LeapMux',
    start_url: '/',
    display: 'standalone',
    background_color: '#fffefc',
    theme_color: '#fffefc',
    icons: [
      { src: 'android-chrome-192x192.png', sizes: '192x192', type: 'image/png' },
      { src: 'android-chrome-512x512.png', sizes: '512x512', type: 'image/png' },
    ],
  }

  // One fixture root holding every source and one published directory holding its copies.
  // A case replaces the bytes of one published file, deletes one source, or restates the manifest.
  function withFavicons({ published = {}, sources = {}, manifest } = {}) {
    const root = scratch.create('favicons-root')
    const publicDir = scratch.create('favicons-public')
    const bytes = Object.fromEntries(FAVICON_COPIES.map(([name, source]) => [source, `official:${name}`]))
    bytes['site/static/site.webmanifest'] = JSON.stringify(manifest ?? MANIFEST)
    writeFiles(root, {
      ...bytes,
      ...sources,
    })
    const copies = Object.fromEntries(FAVICON_COPIES.map(([name]) => [name, `official:${name}`]))
    copies['site.webmanifest'] = JSON.stringify(manifest ?? MANIFEST)
    writeFiles(publicDir, {
      ...copies,
      ...published,
    })
    return verifySiteFavicons(publicDir, THEME, root)
  }

  it('accepts a build where every file is the official icon', () => {
    expect(withFavicons()).toEqual([])
  })

  it('rejects a published file that holds other art', () => {
    expect(withFavicons({
      published: { 'favicon.ico': 'the art of the theme' },
    }))
      .toEqual(['favicon.ico: expected the official LeapMux icon (frontend/public/icons/leapmux-icon.ico)'])
    expect(withFavicons({
      published: { 'favicon.svg': 'the art of the theme' },
    }))
      .toEqual(['favicon.svg: expected the official LeapMux icon (icons/leapmux-icon.svg)'])
    expect(withFavicons({
      published: { 'apple-touch-icon.png': 'the art of the theme' },
    }))
      .toEqual(['apple-touch-icon.png: expected the official LeapMux icon (frontend/public/icons/leapmux-icon-square-apple-touch.png)'])
  })

  it('rejects a published file or a source file that is missing', () => {
    expect(withFavicons({
      published: { 'favicon-16x16.png': null },
    }))
      .toEqual(['favicon-16x16.png: missing from the built site'])
    expect(withFavicons({
      sources: { 'frontend/public/icons/leapmux-icon.ico': null },
    }))
      .toEqual(['frontend/public/icons/leapmux-icon.ico: missing source of favicon.ico'])
  })

  it('rejects a manifest that names another product or colors another surface', () => {
    expect(withFavicons({
      manifest: { ...MANIFEST, name: 'Hextra', short_name: 'Hextra' },
    })).toEqual([
      'site.webmanifest: name is "Hextra", expected "LeapMux"',
      'site.webmanifest: short_name is "Hextra", expected "LeapMux"',
    ])
    expect(withFavicons({
      manifest: { ...MANIFEST, theme_color: '#000000', background_color: '#000000' },
    })).toEqual([
      'site.webmanifest: theme_color is "#000000", expected #fffefc',
      'site.webmanifest: background_color is "#000000", expected #fffefc',
    ])
  })

  it('rejects a manifest that points at an unpublished icon', () => {
    expect(withFavicons({
      manifest: {
        ...MANIFEST,
        icons: [
          { src: 'android-chrome-48x48.png', sizes: '48x48', type: 'image/png' },
        ],
      },
    }))
      .toEqual(['site.webmanifest: icon android-chrome-48x48.png is missing from the built site'])
  })

  // The same rule pins frontend/public/manifest.webmanifest in
  // frontend/src/styles/themes/manifestColors.test.ts. This case reads only files that a checkout
  // holds without running the icon generator, so it is the link on every run of these tests.
  it('states the name and the light background of the theme contract in the manifest of the site', () => {
    const root = join(import.meta.dirname, '..')
    const theme = JSON.parse(readFileSync(join(root, 'contracts/theme-default.json'), 'utf8'))
    const manifest = JSON.parse(readFileSync(join(root, 'site/static/site.webmanifest'), 'utf8'))
    expect(manifest.name).toBe('LeapMux')
    expect(manifest.short_name).toBe('LeapMux')
    const expected = paletteColorToHex(theme.light['--background']).toLowerCase()
    expect(manifest.theme_color.toLowerCase()).toBe(expected)
    expect(manifest.background_color.toLowerCase()).toBe(expected)
    const published = FAVICON_COPIES.map(([name]) => name)
    for (const icon of manifest.icons)
      expect(published).toContain(icon.src)
  })
})

describe('faviconLinkErrors', () => {
  const ico = buildIco([
    {
      png: Buffer.from('a'),
      size: 16,
    },
    {
      png: Buffer.from('b'),
      size: 32,
    },
    {
      png: Buffer.from('c'),
      size: 48,
    },
  ])
  const page = sizes => `<html><head><link rel="icon shortcut" href="/favicon.ico" sizes="${sizes}" /></head></html>`

  it('accepts a link that states the sizes of the frames, in any order', () => {
    expect(faviconLinkErrors(page('16x16 32x32 48x48'), ico)).toEqual([])
    expect(faviconLinkErrors(page('48x48 32x32 16x16'), ico)).toEqual([])
  })

  it('rejects the sizes that the theme declares for its own icon', () => {
    expect(faviconLinkErrors(page('32x32'), ico))
      .toEqual(['favicon.ico: link declares sizes="32x32", expected "16x16 32x32 48x48"'])
    expect(faviconLinkErrors(page(''), ico))
      .toEqual(['favicon.ico: link declares sizes="", expected "16x16 32x32 48x48"'])
  })

  it('rejects a page with no icon link to favicon.ico and bytes that are no ICO', () => {
    expect(faviconLinkErrors('<html><head></head></html>', ico))
      .toEqual(['favicon.ico: no icon link in the page head'])
    expect(faviconLinkErrors(page('16x16 32x32 48x48'), Buffer.from('the art of the theme')))
      .toEqual(['favicon.ico: not an ICO container'])
  })
})
