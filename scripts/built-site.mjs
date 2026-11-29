// What every check of the built site reads: the parsed page, the text helpers, and the files of site/public.

import { readdirSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join, resolve } from 'node:path'

export const ROOT = resolve(import.meta.dirname, '..')

const require = createRequire(new URL('../frontend/package.json', import.meta.url))

const { JSDOM } = require('jsdom')

/**
 * Run `check` on the document of `html`, and return its result. The window closes when `check` returns or throws, so
 * no check keeps the timers and the memory of a parsed page.
 */
export function withDocument(html, check) {
  const { window } = new JSDOM(html)
  try {
    return check(window.document, window)
  }
  finally {
    window.close()
  }
}

/** Compare text the way a reader sees it: one space between words, plain quotes and dashes. */
export function normalizeText(value) {
  return value
    .replace(/[‘’]/g, '\'')
    .replace(/[“”]/g, '"')
    .replace(/[–—]/g, '-')
    .trim()
    .replace(/\s+/g, ' ')
}

export function sameText(actual, expected) {
  return normalizeText(actual) === normalizeText(expected)
}

export function renderedText(node) {
  if (node.nodeType === 3)
    return node.textContent ?? ''
  return Array.from(node.childNodes).map(renderedText).join(' ')
}

/** Walk a directory tree and return all files ending with the given extension. */
export function walkFilesByExtension(dir, extension) {
  const out = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory())
      out.push(...walkFilesByExtension(full, extension))
    else if (entry.name.endsWith(extension))
      out.push(full)
  }
  return out
}

/**
 * A pattern of an element whose `class` attribute holds `name`. Minified HTML writes a value with no space without
 * quotes, so the pattern takes both forms.
 */
export function elementWithClass(name) {
  return new RegExp(`<[^>]*\\sclass=(?:"(?:[^"]*\\s)?${name}(?:\\s[^"]*)?"|${name}(?=[\\s>]))`)
}
