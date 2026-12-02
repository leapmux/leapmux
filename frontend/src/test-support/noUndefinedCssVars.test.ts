import { readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { collectFiles, frontendRoot, posixRelative } from '~/test-support/sourceTree'
import { collectStyleFiles } from '~/test-support/styleFiles'

const srcRoot = join(frontendRoot, 'src')
const oatCssDir = join(frontendRoot, 'node_modules', '@knadh', 'oat', 'css')
const defaultThemeContractPath = resolve(frontendRoot, '..', 'contracts', 'theme-default.json')

/**
 * `@pierre/highlights` emits these ten CSS custom properties on dual-theme
 * token spans and code blocks.
 */
const HIGHLIGHTS_EXTERNAL_VARS: ReadonlySet<string> = new Set([
  '--hls-light',
  '--hls-dark',
  '--hls-light-bg',
  '--hls-dark-bg',
  '--hls-light-font-style',
  '--hls-dark-font-style',
  '--hls-light-font-weight',
  '--hls-dark-font-weight',
  '--hls-light-text-decoration',
  '--hls-dark-text-decoration',
])

/**
 * Background surface tokens that must never be assigned to text `color:`.
 * Painting text with a surface fill collapses contrast (e.g. `var(--muted)` on
 * `--background` is 1.18:1).
 */
const SURFACE_TOKENS_FORBIDDEN_AS_TEXT_COLOR: ReadonlySet<string> = new Set([
  '--muted',
  '--card',
  '--faint',
  '--secondary',
  '--background',
])

/** Match CSS custom-property declarations inside Oat CSS files (`--name:`). */
const CSS_DECL_RE = /(--[\w-]+)\s*:/g

/** Match TS/JS object-property custom-property declarations (`'--name':` or `"--name":`). */
const TS_OBJECT_VAR_DECL_RE = /['"](--[\w-]+)['"]\s*:/g

/** Match helper or DOM setter calls writing a root/element custom property. */
const RUNTIME_SETTER_VAR_RE = /\b(?:setProperty|writeRootVar)\([^)\n]*['"](--[\w-]+)['"]/g

/** Match named CSS variable constants (`const FOO_VAR = '--foo'`). */
const CONST_VAR_NAME_RE = /\b[A-Z0-9_]+_VAR\s*=\s*['"](--[\w-]+)['"]/g

/**
 * Match complete `var(--name)` reads followed by `)` or `,` so template
 * interpolations such as `var(--span-palette-${i})` are not truncated to
 * `--span-palette-`.
 */
const VAR_READ_RE = /var\(\s*(--[\w-]+)\s*(?=[),])/g

/** Match `color:` or `'color':` declarations set to a `var(--name)` token. */
const TEXT_COLOR_VAR_RE = /(?:^|[^\w-])(?:'color'|"color"|color)\s*:\s*['"]var\(\s*(--[\w-]+)\s*(?:,[^)]*)?\)['"]/gm

function collectDeclaredCssVars(): Set<string> {
  const declared = new Set<string>(HIGHLIGHTS_EXTERNAL_VARS)

  // 1. @knadh/oat CSS custom properties.
  for (const entry of readdirSync(oatCssDir)) {
    if (!entry.endsWith('.css'))
      continue
    const source = readFileSync(join(oatCssDir, entry), 'utf8')
    for (const match of source.matchAll(CSS_DECL_RE))
      declared.add(match[1]!)
  }

  // 2. Default theme contract palette tokens (light and dark).
  const themeContract = JSON.parse(readFileSync(defaultThemeContractPath, 'utf8')) as {
    light: Record<string, string>
    dark: Record<string, string>
  }
  for (const token of Object.keys(themeContract.light))
    declared.add(token)
  for (const token of Object.keys(themeContract.dark))
    declared.add(token)

  // 3. Declarations in global.css.ts and component .css.ts files.
  for (const file of collectStyleFiles(srcRoot)) {
    const source = readFileSync(file, 'utf8')
    for (const match of source.matchAll(TS_OBJECT_VAR_DECL_RE))
      declared.add(match[1]!)
  }

  // 4. Runtime writers in non-test TypeScript/TSX modules.
  const runtimeFiles = collectFiles(srcRoot, {
    matches: name => (name.endsWith('.ts') || name.endsWith('.tsx'))
      && !name.endsWith('.css.ts')
      && !name.includes('.test.'),
  })
  for (const file of runtimeFiles) {
    const source = readFileSync(file, 'utf8')
    for (const match of source.matchAll(TS_OBJECT_VAR_DECL_RE))
      declared.add(match[1]!)
    for (const match of source.matchAll(RUNTIME_SETTER_VAR_RE))
      declared.add(match[1]!)
    for (const match of source.matchAll(CONST_VAR_NAME_RE))
      declared.add(match[1]!)
  }

  return declared
}

describe('css custom properties in stylesheets', () => {
  it('never reads an undefined css custom property', () => {
    const styleFiles = collectStyleFiles(srcRoot)
    expect(styleFiles.length, 'no .css.ts files found -- has the layout moved?')
      .toBeGreaterThanOrEqual(20)

    const declared = collectDeclaredCssVars()
    const offenders: string[] = []
    for (const file of styleFiles) {
      const source = readFileSync(file, 'utf8')
      for (const match of source.matchAll(VAR_READ_RE)) {
        const name = match[1]!
        if (!declared.has(name))
          offenders.push(`${posixRelative(srcRoot, file)}: ${name}`)
      }
    }
    expect(offenders, `undefined CSS custom properties read in stylesheets:\n  ${offenders.join('\n  ')}`)
      .toEqual([])
  })

  it('never paints text color with a background surface token', () => {
    const styleFiles = collectStyleFiles(srcRoot)
    expect(styleFiles.length).toBeGreaterThanOrEqual(20)

    const offenders: string[] = []
    for (const file of styleFiles) {
      const source = readFileSync(file, 'utf8')
      for (const match of source.matchAll(TEXT_COLOR_VAR_RE)) {
        const name = match[1]!
        if (SURFACE_TOKENS_FORBIDDEN_AS_TEXT_COLOR.has(name))
          offenders.push(`${posixRelative(srcRoot, file)}: color: var(${name})`)
      }
    }
    expect(offenders, `background surface tokens used as text color:\n  ${offenders.join('\n  ')}`)
      .toEqual([])
  })
})
