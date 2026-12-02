// Build-time Mermaid diagram preparation for the documentation site.
//
// Scans `site/content/**/*.md` for Mermaid fenced code blocks, validates and
// measures each unique diagram through `pele/lazy` + shared site sanitizer,
// renders static `--pele-*` theme CSS from `contracts/theme-default.json`,
// writes build-time aspect-ratio hints to `site/data/generated/mermaid_diagrams.json`,
// and bundles only the detected Pele diagram types into an unchunked
// `site/assets/js/generated/mermaid-card.js` ready for Hugo minify + fingerprint.

import { createHash, randomBytes } from 'node:crypto'
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, relative, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { stripMermaidSeriesOverrides } from '../frontend/src/lib/mermaidPreprocess.ts'
import { buildSitePeleRenderOptions } from '../frontend/src/lib/mermaidRenderOptions.ts'
import { sanitizePeleSvgForSite } from '../frontend/src/lib/mermaidSanitizeCore.ts'
import { renderSiteDiagramPaletteCss } from '../frontend/src/styles/diagramPaletteCore.ts'

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url))
export const DEFAULT_REPO_ROOT = resolve(SCRIPT_DIR, '..')

const MERMAID_INFO_RE = /^mermaid(?:$|[\s{])/i

/**
 * Normalize Mermaid diagram source identically to Hugo's render hook:
 * convert CRLF line endings to LF and trim all leading/trailing whitespace.
 */
export function normalizeMermaidSource(source) {
  return source.replace(/\r\n/g, '\n').trim()
}

/**
 * Return the lowercase 64-hex SHA-256 digest of the normalized Mermaid source,
 * matching Hugo's `sha256 (strings.TrimSpace (replace .Inner "\r\n" "\n"))`.
 */
export function hashMermaidSource(source) {
  return createHash('sha256').update(normalizeMermaidSource(source)).digest('hex')
}

/**
 * Extract top-level Mermaid fenced code blocks from Markdown using a
 * CommonMark-aware fence scanner. Tracks opening fence character (`` ` `` or
 * `~`), fence length (`>= 3`), and opening indentation (stripping up to that
 * leading space count from inner lines), matches `mermaid` info strings with
 * optional attributes, and ignores literal fences nested inside longer outer
 * fences.
 */
export function extractMermaidFences(markdown) {
  const lines = markdown.replace(/\r\n/g, '\n').split('\n')
  const fences = []
  let active = null

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    if (active === null) {
      let indent = 0
      while (indent < line.length && line[indent] === ' ')
        indent++
      const char = line[indent]
      if (char !== '`' && char !== '~')
        continue
      let endMarker = indent
      while (endMarker < line.length && line[endMarker] === char)
        endMarker++
      const markerLength = endMarker - indent
      if (markerLength < 3)
        continue
      const info = line.slice(endMarker)
      // CommonMark forbids backticks in the info string of a backtick fence.
      if (char === '`' && info.includes('`'))
        continue
      const trimmedInfo = info.trim()
      active = {
        char,
        length: markerLength,
        indent,
        isMermaid: MERMAID_INFO_RE.test(trimmedInfo),
        line: i + 1,
        content: [],
      }
      continue
    }

    let closeIndent = 0
    while (closeIndent < line.length && line[closeIndent] === ' ')
      closeIndent++
    if (line[closeIndent] === active.char) {
      let endClose = closeIndent
      while (endClose < line.length && line[endClose] === active.char)
        endClose++
      const closeLen = endClose - closeIndent
      if (closeLen >= active.length && line.slice(endClose).trim() === '') {
        if (active.isMermaid) {
          fences.push({
            source: active.content.join('\n'),
            line: active.line,
          })
        }
        active = null
        continue
      }
    }

    if (active.isMermaid) {
      let stripped = line
      if (active.indent > 0) {
        let remove = 0
        while (remove < active.indent && stripped[remove] === ' ')
          remove++
        stripped = stripped.slice(remove)
      }
      active.content.push(stripped)
    }
  }

  // CommonMark closes an unclosed fence at EOF.
  if (active?.isMermaid) {
    fences.push({
      source: active.content.join('\n'),
      line: active.line,
    })
  }

  return fences
}

function collectMarkdownFiles(dir, out = []) {
  if (!existsSync(dir))
    return out
  const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))
  for (const entry of entries) {
    const full = resolve(dir, entry.name)
    if (entry.isDirectory())
      collectMarkdownFiles(full, out)
    else if (entry.isFile() && entry.name.endsWith('.md'))
      out.push(full)
  }
  return out
}

async function loadPeleLazy(frontendDir) {
  const requireFromFrontend = createRequire(resolve(frontendDir, 'package.json'))
  const peleLazyPath = requireFromFrontend.resolve('pele/lazy')
  return import(pathToFileURL(peleLazyPath).href)
}

function writeFileIfChangedAtomic(targetPath, content) {
  if (existsSync(targetPath)) {
    const existing = readFileSync(targetPath, 'utf8')
    if (existing === content)
      return false
  }
  mkdirSync(dirname(targetPath), { recursive: true })
  const tmpPath = `${targetPath}.${process.pid}.${randomBytes(4).toString('hex')}.tmp`
  try {
    writeFileSync(tmpPath, content, 'utf8')
    renameSync(tmpPath, targetPath)
  }
  finally {
    rmSync(tmpPath, { force: true })
  }
  return true
}

function buildVirtualEntrySource(registeredTypes) {
  const lines = ['import { register } from \'pele/core\'']
  registeredTypes.forEach((type, index) => {
    lines.push(`import diagram${index} from 'pele/diagrams/${type}'`)
  })
  lines.push('import { bootSiteMermaidCards } from \'./mermaidCard.ts\'')
  lines.push('')
  registeredTypes.forEach((_type, index) => {
    lines.push(`register(diagram${index})`)
  })
  lines.push('bootSiteMermaidCards()')
  lines.push('')
  return lines.join('\n')
}

/**
 * Prepare generated Mermaid CSS, build-time dimension metadata, and an
 * unchunked browser JS bundle containing only the Pele diagram types used in
 * `site/content/`. Computes every artifact in memory before touching disk and
 * writes only changed files atomically so unchanged mtimes stay stable.
 */
export async function prepareSiteDiagrams(options = {}) {
  const repoRoot = options.repoRoot
    ? resolve(options.repoRoot)
    : DEFAULT_REPO_ROOT
  const frontendDir = options.frontendDir
    ? resolve(options.frontendDir)
    : resolve(repoRoot, 'frontend')

  const themeContract = JSON.parse(readFileSync(resolve(repoRoot, 'contracts/theme-default.json'), 'utf8'))
  const designTokens = JSON.parse(readFileSync(resolve(repoRoot, 'contracts/design-tokens.json'), 'utf8'))

  const paletteCss = renderSiteDiagramPaletteCss(
    themeContract,
    designTokens.derivedColors.dangerTextForegroundMixPercent,
  )

  const contentDir = resolve(repoRoot, 'site/content')
  const mdFiles = collectMarkdownFiles(contentDir)
  const renderOptions = buildSitePeleRenderOptions({
    fontFamily: designTokens.typography.sansStack,
    fontFamilyMono: designTokens.typography.monoFallbackStack,
  })

  const peleLazy = await loadPeleLazy(frontendDir)
  const detectedTypes = new Set()
  const rawDimensions = new Map()
  let diagramCount = 0

  for (const filePath of mdFiles) {
    const markdown = readFileSync(filePath, 'utf8')
    const fences = extractMermaidFences(markdown)
    if (fences.length === 0)
      continue
    const relPath = relative(repoRoot, filePath).replace(/\\/g, '/')
    for (const fence of fences) {
      diagramCount += 1
      const normalized = normalizeMermaidSource(fence.source)
      if (!normalized)
        throw new Error(`${relPath}:${fence.line}: Mermaid code block is empty`)
      const hash = hashMermaidSource(fence.source)
      if (rawDimensions.has(hash))
        continue
      try {
        const preprocessed = stripMermaidSeriesOverrides(fence.source)
        const rendered = await peleLazy.renderAsync(preprocessed, renderOptions)
        sanitizePeleSvgForSite(rendered.svg)
        if (typeof rendered.type === 'string' && rendered.type.length > 0)
          detectedTypes.add(rendered.type)
        rawDimensions.set(hash, {
          width: Math.max(1, Math.round(rendered.width)),
          height: Math.max(1, Math.round(rendered.height)),
        })
      }
      catch (err) {
        const reason = err instanceof Error
          ? err.message
          : String(err)
        throw new Error(`${relPath}:${fence.line}: Failed to prepare Mermaid diagram: ${reason}`)
      }
    }
  }

  const registeredTypes = [...detectedTypes].sort()
  const dimensions = {}
  for (const key of [
    ...rawDimensions.keys(),
  ].sort())
    dimensions[key] = rawDimensions.get(key)

  const metadataJson = `${JSON.stringify({ registeredTypes, dimensions }, null, 2)}\n`

  let bundleJs
  if (registeredTypes.length === 0) {
    bundleJs = '// No Mermaid diagrams present in site/content.\n'
  }
  else {
    const virtualEntryPath = resolve(frontendDir, 'src/site/__site-mermaid-entry__.ts')
    const entrySource = buildVirtualEntrySource(registeredTypes)
    const built = await Bun.build({
      entrypoints: [virtualEntryPath],
      files: { [virtualEntryPath]: entrySource },
      format: 'iife',
      target: 'browser',
      splitting: false,
      minify: false,
    })
    if (!built.success || built.outputs.length !== 1) {
      const details = built.logs.map(log => log.message ?? String(log)).join('\n')
      throw new Error(`Failed to bundle site Mermaid card script:\n${details}`)
    }
    bundleJs = await built.outputs[0].text()
  }

  const targets = [
    [
      resolve(repoRoot, 'site/assets/css/generated/diagram-palette.css'),
      paletteCss,
    ],
    [
      resolve(repoRoot, 'site/data/generated/mermaid_diagrams.json'),
      metadataJson,
    ],
    [
      resolve(repoRoot, 'site/assets/js/generated/mermaid-card.js'),
      bundleJs,
    ],
  ]

  const writtenFiles = []
  for (const [targetPath, content] of targets) {
    if (writeFileIfChangedAtomic(targetPath, content))
      writtenFiles.push(relative(repoRoot, targetPath).replace(/\\/g, '/'))
  }

  return {
    registeredTypes,
    dimensions,
    diagramCount,
    writtenFiles,
  }
}

if (import.meta.main) {
  const result = await prepareSiteDiagrams()
  console.log(
    `Prepared ${result.diagramCount} Mermaid diagram(s) across ${result.registeredTypes.length} Pele type(s): [${result.registeredTypes.join(', ')}]`,
  )
}
