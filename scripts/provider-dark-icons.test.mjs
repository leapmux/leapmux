import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'
import { DARK_ICON_DIR, darkProviderIcon, darkProviderIcons, ICON_DIR } from './provider-dark-icons.mjs'

const ROOT = resolve(import.meta.dirname, '..')

describe('darkProviderIcon', () => {
  it.each([
    ['currentColor', '<path fill="currentColor"/>', '<path fill="#bebbb7"/>'],
    ['short black', '<path fill="#000"/>', '<path fill="#bebbb7"/>'],
    ['long black', '<path fill="#000000"/>', '<path fill="#bebbb7"/>'],
    ['near-black, on a stroke too', '<g fill="#24292f" stroke="#24292e"/>', '<g fill="#bebbb7" stroke="#bebbb7"/>'],
  ])('recolors a mark in %s', (_name, svg, want) => {
    expect(darkProviderIcon(svg)).toBe(want)
  })

  it('swaps the tones of the two-tone mark', () => {
    expect(darkProviderIcon('<path fill="#CFCECD"/><path fill="#656363"/>')).toBe('<path fill="#4B4646"/><path fill="#F1ECEC"/>')
  })

  it.each([
    ['a brand color', '<path fill="#D97757"/>'],
    ['a color that starts with black', '<path fill="#000080"/>'],
    ['a gradient', '<path fill="url(#a)"/><stop stop-color="#000"/>'],
    ['no color', '<path fill="none"/>'],
  ])('leaves an icon with %s alone', (_name, svg) => {
    expect(darkProviderIcon(svg)).toBeUndefined()
  })
})

describe('icons/agents/dark', () => {
  it('holds the current dark version of each icon that needs one, and no other file', () => {
    const files = new Map(readdirSync(DARK_ICON_DIR).sort().map(name => [
      name,
      readFileSync(join(DARK_ICON_DIR, name), 'utf8'),
    ]))
    expect(files, 'run `task generate-provider-dark-icons`').toEqual(darkProviderIcons())
  })
})

describe('the README', () => {
  const readme = readFileSync(join(ROOT, 'README.md'), 'utf8')
  const DARK_SOURCE = /<picture>\s*<source media="\(prefers-color-scheme: dark\)" srcset="([^"]+)">\s*<img src="([^"]+)"[^>]*>\s*<\/picture>/g
  const darkOf = new Map([
    ...readme.matchAll(DARK_SOURCE),
  ].map(([, dark, light]) => [light, dark]))

  it('shows every provider icon, with its dark version where one exists', () => {
    const shown = [
      ...readme.matchAll(/<img src="icons\/agents\/([^"]+)"/g),
    ].map(match => match[1])
    expect(shown.toSorted()).toEqual(readdirSync(ICON_DIR).filter(name => name.endsWith('.svg')).sort())
    for (const name of shown) {
      const dark = `icons/agents/dark/${name}`
      expect(darkOf.get(`icons/agents/${name}`), name).toBe(existsSync(join(ROOT, dark))
        ? dark
        : undefined)
    }
  })

  it('shows only images that exist, in both themes', () => {
    expect(darkOf.get('site/static/images/docs/hero-workspace-light.png')).toBe('site/static/images/docs/hero-workspace-dark.png')
    for (const [, path] of readme.matchAll(/(?:src|srcset)="(?!https?:)([^"]+)"/g))
      expect(existsSync(join(ROOT, path)), path).toBe(true)
  })
})
