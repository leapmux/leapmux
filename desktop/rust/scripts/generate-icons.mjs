#!/usr/bin/env node

// Render the icons of LeapMux Desktop and LeapMux Computer Use from their SVG
// sources. On macOS, inset the rounded artwork for the ICNS fallback.
// Windows and Linux display the rounded artwork directly.
// Run with NODE_PATH=frontend/node_modules to load @resvg/resvg-js.

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'

import { buildIco } from '../../../scripts/build-ico.mjs'
import { renderPng } from '../../../scripts/render-icon.mjs'
import {
  ALL_ICON_FILES,
  COMPUTER_ICO,
  COMPUTER_ICO_SIZES,
  ICO_FILE,
  ICO_SIZE,
  MACOS_ICONSET,
  pixelSize,
  TRAY_ICON_FILES,
} from './icon-set.mjs'

const [sources, outDir, platform] = process.argv.slice(2)
if (!sources || !outDir || !['darwin', 'linux', 'windows'].includes(platform)) {
  console.error('Usage: generate-icons.mjs <source-dir> <out-dir> <darwin|linux|windows>')
  process.exit(1)
}

const source = name => readFileSync(join(sources, `${name}.svg`), 'utf8')
const desktop = source('leapmux-icon')
const mono = source('leapmux-icon-mono')
const computer = source('leapmux-computer-use-icon')

// A full square gets a white plate in macOS permission dialogs. Match
// Apple's 824-pixel inset artwork at 1024 and render each size from SVG.
function inset(svg) {
  const drawing = svg.slice(svg.indexOf('>') + 1, svg.indexOf('</svg>'))
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024" width="1024" height="1024"><g transform="translate(100 100) scale(${824 / 64})">${drawing}</g></svg>`
}

// A 128 point Retina image and a 256 point standard image share the same pixels.
function renderSet(directory, files, svg) {
  mkdirSync(directory, { recursive: true })
  const rendered = new Map()
  for (const name of files) {
    const size = pixelSize(name.replace(/^icon_/, ''))
    if (!rendered.has(size))
      rendered.set(size, renderPng(svg, size, { opaqueCorners: false }))
    writeFileSync(join(directory, name), rendered.get(size))
  }
}

function renderWindows(file, sizes, svg) {
  const images = sizes.map(size => ({ png: renderPng(svg, size, { opaqueCorners: false }), size }))
  writeFileSync(join(outDir, file), buildIco(images))
}

const macDesktop = inset(desktop)
renderSet(outDir, ALL_ICON_FILES, platform === 'darwin' ? macDesktop : desktop)
renderSet(join(outDir, 'desktop.iconset'), MACOS_ICONSET, macDesktop)
renderSet(join(outDir, 'computer.iconset'), MACOS_ICONSET, inset(computer))
renderWindows(ICO_FILE, [ICO_SIZE], desktop)
renderWindows(COMPUTER_ICO, COMPUTER_ICO_SIZES, computer)

for (const { name, size, source: kind } of TRAY_ICON_FILES)
  writeFileSync(join(outDir, name), renderPng(kind === 'template' ? mono : desktop, size))

console.log(`Generated the icons of LeapMux Desktop and LeapMux Computer Use in ${outDir}`)
