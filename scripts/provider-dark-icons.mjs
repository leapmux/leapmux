#!/usr/bin/env bun
// Writes the dark version of each provider icon that a dark page would hide: `icons/agents/dark/<name>.svg`.
//
// The README and the documentation site show these files. A README on GitHub cannot recolor an image with CSS, so the
// dark version must exist as a file of its own. An icon in the colors of its brand is readable on both pages and has no
// dark version.
//
// Usage:
//   bun scripts/provider-dark-icons.mjs

import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'

const ROOT = resolve(import.meta.dirname, '..')
export const ICON_DIR = join(ROOT, 'icons/agents')
export const DARK_ICON_DIR = join(ICON_DIR, 'dark')

/** The color of a mark on a dark page. */
const DARK_PAGE_MARK = '#bebbb7'

/** The black and near-black colors of a mark in one color. An image resolves `currentColor` to black. */
const DARK_MARK = /\b(fill|stroke)="(?:currentColor|#000(?:000)?|#24292[ef]|#1a1a1a|#10151f)"/gi

/** The two tones of the OpenCode mark on a light page, and their counterparts on a dark one. */
const OPENCODE_TONES = { '#CFCECD': '#4B4646', '#656363': '#F1ECEC' }

/** Return the dark version of an icon, or undefined when the icon needs none. */
export function darkProviderIcon(svg) {
  const recolored = Object.keys(OPENCODE_TONES).every(tone => svg.includes(`fill="${tone}"`))
    ? svg.replace(/fill="(#CFCECD|#656363)"/g, (_, tone) => `fill="${OPENCODE_TONES[tone]}"`)
    : svg.replace(DARK_MARK, (_, attribute) => `${attribute}="${DARK_PAGE_MARK}"`)
  return recolored === svg
    ? undefined
    : recolored
}

/** The dark version of each icon that needs one, by the file name of the icon. */
export function darkProviderIcons() {
  return new Map(readdirSync(ICON_DIR)
    .filter(name => name.endsWith('.svg'))
    .sort()
    .flatMap((name) => {
      const dark = darkProviderIcon(readFileSync(join(ICON_DIR, name), 'utf8'))
      return dark === undefined
        ? []
        : [
            [name, dark],
          ]
    }))
}

if (import.meta.main) {
  const icons = darkProviderIcons()
  mkdirSync(DARK_ICON_DIR, { recursive: true })
  for (const name of readdirSync(DARK_ICON_DIR)) {
    if (!icons.has(name))
      rmSync(join(DARK_ICON_DIR, name))
  }
  for (const [name, svg] of icons)
    writeFileSync(join(DARK_ICON_DIR, name), svg)
  console.log(`Wrote ${icons.size} dark provider icons to icons/agents/dark/: ${[
    ...icons.keys(),
  ].join(', ')}`)
}
